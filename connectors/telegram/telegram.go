// Package telegram is msgtui's Telegram: a user account (gotd), linked by
// scanning a code with the phone, the chats and messages seen kept in a
// file, media described and downloaded only when asked.
package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"mime"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gotd/td/session"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/downloader"
	"github.com/gotd/td/telegram/message"
	"github.com/gotd/td/telegram/message/styling"
	"github.com/gotd/td/telegram/updates"
	"github.com/gotd/td/telegram/uploader"
	"github.com/gotd/td/tg"

	"gitlab.com/koushamad/msgtui/core"
	"gitlab.com/koushamad/tuikit/fsx"
)

const keepPerChat = 400

// App is the Telegram application (my.telegram.org) msgtui signs in as.
type App struct {
	ID   int
	Hash string
}

// Connector is Telegram.
type Connector struct {
	app         App
	sessionPath string
	storePath   string

	mu       sync.Mutex
	client   *telegram.Client
	api      *tg.Client
	self     int64
	chats    map[string]*core.Chat
	peers    map[string]peerRef
	users    map[int64]person
	messages map[string][]stored
	state    core.State
	events   chan<- core.Event
	dirty    bool
}

type peerRef struct {
	Kind  string `json:"k"` // user, chat, channel
	ID    int64  `json:"id"`
	Hash  int64  `json:"h,omitempty"`
	Photo int64  `json:"p,omitempty"` // the profile picture
}

func (p peerRef) key() string {
	switch p.Kind {
	case "user":
		return "u" + strconv.FormatInt(p.ID, 10)
	case "chat":
		return "c" + strconv.FormatInt(p.ID, 10)
	}
	return "ch" + strconv.FormatInt(p.ID, 10)
}

func (p peerRef) input() tg.InputPeerClass {
	switch p.Kind {
	case "user":
		return &tg.InputPeerUser{UserID: p.ID, AccessHash: p.Hash}
	case "chat":
		return &tg.InputPeerChat{ChatID: p.ID}
	}
	return &tg.InputPeerChannel{ChannelID: p.ID, AccessHash: p.Hash}
}

type person struct {
	Name     string `json:"name"`
	Phone    string `json:"phone,omitempty"`
	Username string `json:"username,omitempty"`
	Contact  bool   `json:"contact,omitempty"`
}

// fileLoc is where a message's media can be downloaded from.
type fileLoc struct {
	Kind  string `json:"k"` // photo, document
	ID    int64  `json:"id"`
	Hash  int64  `json:"h"`
	Ref   []byte `json:"r"`
	Thumb string `json:"t,omitempty"` // the photo size to fetch
}

type stored struct {
	core.Message
	Loc  *fileLoc `json:"loc,omitempty"`
	TgID int      `json:"tgid"`
}

// New is a Telegram connector with its files in dir.
func New(dir string, app App) *Connector {
	return &Connector{app: app,
		sessionPath: filepath.Join(dir, "telegram.session"),
		storePath:   filepath.Join(dir, "telegram.json"),
		chats:       map[string]*core.Chat{}, peers: map[string]peerRef{}, users: map[int64]person{},
		messages: map[string][]stored{}}
}

func (c *Connector) Service() core.Service { return core.Telegram }

// Linked says whether an account was signed in here.
func (c *Connector) Linked() bool {
	st, err := os.Stat(c.sessionPath)
	return err == nil && st.Size() > 0
}

func (c *Connector) State() core.State {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state
}

func (c *Connector) setState(st core.State) {
	c.mu.Lock()
	c.state = st
	ev := c.events
	c.mu.Unlock()
	if ev != nil {
		ev <- core.Event{Type: core.EvStatus, Service: core.Telegram, State: st}
	}
}

func (c *Connector) emit(e core.Event) {
	c.mu.Lock()
	ev := c.events
	c.mu.Unlock()
	if ev != nil {
		e.Service = core.Telegram
		ev <- e
	}
}

// --- the saved store -------------------------------------------------------------

type storeFile struct {
	Version  int                  `json:"version"`
	Self     int64                `json:"self"`
	Chats    map[string]core.Chat `json:"chats"`
	Peers    map[string]peerRef   `json:"peers"`
	Users    map[int64]person     `json:"users"`
	Messages map[string][]stored  `json:"messages"`
}

func (c *Connector) Load() error {
	data, err := os.ReadFile(c.storePath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var f storeFile
	if err := json.Unmarshal(data, &f); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.self = f.Self
	for k, v := range f.Chats {
		v := v
		c.chats[k] = &v
	}
	for k, v := range f.Peers {
		c.peers[k] = v
	}
	for k, v := range f.Users {
		c.users[k] = v
	}
	for k, v := range f.Messages {
		c.messages[k] = v
	}
	return nil
}

func (c *Connector) Save() error {
	c.mu.Lock()
	if !c.dirty {
		c.mu.Unlock()
		return nil
	}
	f := storeFile{Version: 1, Self: c.self, Chats: map[string]core.Chat{}, Peers: c.peers, Users: c.users, Messages: map[string][]stored{}}
	for k, v := range c.chats {
		f.Chats[k] = *v
	}
	for k, v := range c.messages {
		if len(v) > keepPerChat {
			v = v[len(v)-keepPerChat:]
		}
		f.Messages[k] = v
	}
	data, err := json.Marshal(f)
	c.dirty = false
	c.mu.Unlock()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(c.storePath), 0o700); err != nil {
		return err
	}
	return fsx.WriteFileAtomic(c.storePath, data, 0o600)
}

// --- connecting ------------------------------------------------------------------

func (c *Connector) newClient(handler telegram.UpdateHandler) *telegram.Client {
	return telegram.NewClient(c.app.ID, c.app.Hash, telegram.Options{
		SessionStorage: &session.FileStorage{Path: c.sessionPath},
		UpdateHandler:  handler,
		Device:         telegram.DeviceConfig{DeviceModel: "msgtui", SystemVersion: "terminal", AppVersion: "msgtui"},
	})
}

// Start connects and reports until ctx ends. Linking is "msgtui login
// telegram"; without it Start says so and waits.
func (c *Connector) Start(ctx context.Context, events chan<- core.Event) error {
	c.mu.Lock()
	c.events = events
	c.mu.Unlock()
	if err := c.Load(); err != nil {
		os.Rename(c.storePath, c.storePath+".bad")
	}
	if c.app.ID == 0 || c.app.Hash == "" {
		c.setState(core.State{Text: "not set up in this build"})
		<-ctx.Done()
		return nil
	}
	if !c.Linked() {
		c.setState(core.State{Text: "not linked: msgtui login telegram"})
		<-ctx.Done()
		return nil
	}
	d := tg.NewUpdateDispatcher()
	gaps := updates.New(updates.Config{Handler: d})
	c.handlers(&d)
	client := c.newClient(gaps)
	go c.saveLoop(ctx)
	err := client.Run(ctx, func(ctx context.Context) error {
		status, err := client.Auth().Status(ctx)
		if err != nil {
			return err
		}
		if !status.Authorized {
			c.setState(core.State{Text: "signed out: msgtui login telegram"})
			<-ctx.Done()
			return nil
		}
		me, err := client.Self(ctx)
		if err != nil {
			return err
		}
		c.mu.Lock()
		c.client, c.api, c.self = client, client.API(), me.ID
		c.dirty = true
		c.mu.Unlock()
		c.setState(core.State{Connected: true, Text: "connected"})
		go c.loadDialogs(ctx)
		return gaps.Run(ctx, client.API(), me.ID, updates.AuthOptions{})
	})
	c.mu.Lock()
	c.client, c.api = nil, nil
	c.mu.Unlock()
	_ = c.Save()
	if ctx.Err() != nil {
		return nil
	}
	if err != nil {
		c.setState(core.State{Text: "offline", Err: err.Error()})
	}
	return err
}

func (c *Connector) saveLoop(ctx context.Context) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			_ = c.Save()
		}
	}
}

func (c *Connector) Close() error { return c.Save() }

// loadDialogs reads the chat list and the newest messages of the recent
// chats.
func (c *Connector) loadDialogs(ctx context.Context) {
	c.mu.Lock()
	api := c.api
	c.mu.Unlock()
	if api == nil {
		return
	}
	res, err := api.MessagesGetDialogs(ctx, &tg.MessagesGetDialogsRequest{OffsetPeer: &tg.InputPeerEmpty{}, Limit: 100})
	if err != nil {
		c.setState(core.State{Connected: true, Text: "connected", Err: "the chat list: " + err.Error()})
		return
	}
	var dialogs []tg.DialogClass
	var msgs []tg.MessageClass
	var users []tg.UserClass
	var chats []tg.ChatClass
	switch r := res.(type) {
	case *tg.MessagesDialogs:
		dialogs, msgs, users, chats = r.Dialogs, r.Messages, r.Users, r.Chats
	case *tg.MessagesDialogsSlice:
		dialogs, msgs, users, chats = r.Dialogs, r.Messages, r.Users, r.Chats
	default:
		return
	}
	c.learn(users, chats)
	recent := 0
	for _, dc := range dialogs {
		dlg, ok := dc.(*tg.Dialog)
		if !ok {
			continue
		}
		key, ok := c.keyOfPeer(dlg.Peer)
		if !ok {
			continue
		}
		c.mu.Lock()
		ch := c.chat(key)
		ch.Unread = dlg.UnreadCount
		ch.Muted = dlg.NotifySettings.MuteUntil > int(time.Now().Unix())
		c.mu.Unlock()
		for _, mc := range msgs {
			if m, ok := mc.(*tg.Message); ok && m.ID == dlg.TopMessage {
				if k, _ := c.keyOfPeer(m.PeerID); k == key {
					c.add(c.convert(m, key, dlg.ReadInboxMaxID, dlg.ReadOutboxMaxID))
				}
			}
		}
		if recent < 40 {
			recent++
			c.history(ctx, key, 0, 30, dlg.ReadInboxMaxID, dlg.ReadOutboxMaxID)
			time.Sleep(150 * time.Millisecond) // do not flood Telegram
		}
	}
	c.emit(core.Event{Type: core.EvChats})
}

// history fetches messages of a chat before offsetID (0: the newest).
func (c *Connector) history(ctx context.Context, key string, offsetID, limit, readIn, readOut int) error {
	c.mu.Lock()
	api := c.api
	p, ok := c.peers[key]
	c.mu.Unlock()
	if api == nil || !ok {
		return errors.New("Telegram is not connected")
	}
	res, err := api.MessagesGetHistory(ctx, &tg.MessagesGetHistoryRequest{Peer: p.input(), OffsetID: offsetID, Limit: limit})
	if err != nil {
		return err
	}
	var msgs []tg.MessageClass
	var users []tg.UserClass
	var chats []tg.ChatClass
	switch r := res.(type) {
	case *tg.MessagesMessages:
		msgs, users, chats = r.Messages, r.Users, r.Chats
	case *tg.MessagesMessagesSlice:
		msgs, users, chats = r.Messages, r.Users, r.Chats
	case *tg.MessagesChannelMessages:
		msgs, users, chats = r.Messages, r.Users, r.Chats
	}
	c.learn(users, chats)
	for _, mc := range msgs {
		if m, ok := mc.(*tg.Message); ok {
			c.add(c.convert(m, key, readIn, readOut))
		}
	}
	c.emit(core.Event{Type: core.EvHistory, ChatID: key})
	return nil
}

// learn keeps names and access hashes.
func (c *Connector) learn(users []tg.UserClass, chats []tg.ChatClass) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, uc := range users {
		u, ok := uc.(*tg.User)
		if !ok {
			continue
		}
		name := strings.TrimSpace(u.FirstName + " " + u.LastName)
		if name == "" {
			name = u.Username
		}
		p := person{Name: name, Username: u.Username, Contact: u.Contact}
		if u.Phone != "" {
			p.Phone = "+" + u.Phone
		}
		c.users[u.ID] = p
		ref := peerRef{Kind: "user", ID: u.ID, Hash: u.AccessHash}
		if ph, ok := u.Photo.(*tg.UserProfilePhoto); ok {
			ref.Photo = ph.PhotoID
		}
		if old, ok := c.peers[ref.key()]; !ok || u.AccessHash != 0 || old.Hash == 0 {
			c.peers[ref.key()] = ref
		}
		if ch := c.chats[ref.key()]; ch != nil && name != "" {
			ch.Name, ch.With.Name, ch.With.Phone = name, name, p.Phone
		}
	}
	for _, cc := range chats {
		switch x := cc.(type) {
		case *tg.Chat:
			ref := peerRef{Kind: "chat", ID: x.ID}
			if ph, ok := x.Photo.(*tg.ChatPhoto); ok {
				ref.Photo = ph.PhotoID
			}
			c.peers[ref.key()] = ref
			c.chat(ref.key()).Name = x.Title
		case *tg.Channel:
			ref := peerRef{Kind: "channel", ID: x.ID, Hash: x.AccessHash}
			if ph, ok := x.Photo.(*tg.ChatPhoto); ok {
				ref.Photo = ph.PhotoID
			}
			if old, ok := c.peers[ref.key()]; !ok || x.AccessHash != 0 || old.Hash == 0 {
				c.peers[ref.key()] = ref
			}
			ch := c.chat(ref.key())
			ch.Name, ch.Channel = x.Title, x.Broadcast
		}
	}
	c.dirty = true
}

func (c *Connector) keyOfPeer(p tg.PeerClass) (string, bool) {
	switch x := p.(type) {
	case *tg.PeerUser:
		return "u" + strconv.FormatInt(x.UserID, 10), true
	case *tg.PeerChat:
		return "c" + strconv.FormatInt(x.ChatID, 10), true
	case *tg.PeerChannel:
		return "ch" + strconv.FormatInt(x.ChannelID, 10), true
	}
	return "", false
}

// chat is the chat with this key, made when new. mu held.
func (c *Connector) chat(key string) *core.Chat {
	ch := c.chats[key]
	if ch == nil {
		ch = &core.Chat{Service: core.Telegram, ID: key, Group: !strings.HasPrefix(key, "u")}
		if !ch.Group {
			id, _ := strconv.ParseInt(key[1:], 10, 64)
			u := c.users[id]
			ch.Name = u.Name
			ch.With = core.Handle{Service: core.Telegram, ID: key, Name: u.Name, Phone: u.Phone}
		}
		c.chats[key] = ch
		c.dirty = true
	}
	return ch
}

// --- messages --------------------------------------------------------------------

func msgID(key string, id int) string { return key + ":" + strconv.Itoa(id) }

func (c *Connector) convert(m *tg.Message, key string, readIn, readOut int) stored {
	s := stored{TgID: m.ID}
	x := core.Message{Service: core.Telegram, ChatID: key, ID: msgID(key, m.ID), FromMe: m.Out,
		Time: time.Unix(int64(m.Date), 0), Kind: core.Text, Text: m.Message, Status: core.Sent}
	var from int64
	if fp, ok := m.FromID.(*tg.PeerUser); ok {
		from = fp.UserID
	} else if pu, ok := m.PeerID.(*tg.PeerUser); ok && !m.Out {
		from = pu.UserID
	}
	if m.Out {
		from = c.self
	}
	c.mu.Lock()
	u := c.users[from]
	c.mu.Unlock()
	x.From = core.Handle{Service: core.Telegram, ID: "u" + strconv.FormatInt(from, 10), Name: u.Name, Phone: u.Phone}
	if m.Out {
		if m.ID <= readOut {
			x.Status = core.Read
		}
	} else {
		x.Unread = m.ID > readIn && readIn > 0
	}
	x.Edited = m.EditDate > 0 && !m.EditHide
	_, x.Forwarded = m.GetFwdFrom()
	if r, ok := m.ReplyTo.(*tg.MessageReplyHeader); ok && r.ReplyToMsgID != 0 {
		q := &core.Quote{ID: msgID(key, r.ReplyToMsgID)}
		c.mu.Lock()
		for _, o := range c.messages[key] {
			if o.TgID == r.ReplyToMsgID {
				q.Text, q.From = o.Text, o.From.Name
				if q.Text == "" {
					q.Text = string(o.Kind)
				}
				if o.FromMe {
					q.From = "You"
				}
			}
		}
		c.mu.Unlock()
		x.Reply = q
	}
	switch md := m.Media.(type) {
	case *tg.MessageMediaPhoto:
		if p, ok := md.Photo.(*tg.Photo); ok {
			x.Kind = core.Photo
			x.Media = &core.Media{Mime: "image/jpeg"}
			best, bestSize := "", 0
			for _, sz := range p.Sizes {
				switch ps := sz.(type) {
				case *tg.PhotoSize:
					if ps.Size > bestSize {
						best, bestSize = ps.Type, ps.Size
						x.Media.Width, x.Media.Height = ps.W, ps.H
					}
				case *tg.PhotoSizeProgressive:
					if n := ps.Sizes[len(ps.Sizes)-1]; n > bestSize {
						best, bestSize = ps.Type, n
						x.Media.Width, x.Media.Height = ps.W, ps.H
					}
				case *tg.PhotoStrippedSize:
					x.Media.Thumb = core.StrippedJPEG(ps.Bytes)
				}
			}
			x.Media.Size = int64(bestSize)
			s.Loc = &fileLoc{Kind: "photo", ID: p.ID, Hash: p.AccessHash, Ref: p.FileReference, Thumb: best}
		}
	case *tg.MessageMediaDocument:
		if d, ok := md.Document.(*tg.Document); ok {
			x.Kind = core.File
			x.Media = &core.Media{Mime: d.MimeType, Size: d.Size}
			for _, a := range d.Attributes {
				switch at := a.(type) {
				case *tg.DocumentAttributeAudio:
					x.Kind = core.Audio
					if at.Voice {
						x.Kind = core.Voice
					}
					x.Media.Duration = time.Duration(at.Duration) * time.Second
				case *tg.DocumentAttributeVideo:
					x.Kind = core.Video
					x.Media.Duration = time.Duration(at.Duration * float64(time.Second))
					x.Media.Width, x.Media.Height = at.W, at.H
				case *tg.DocumentAttributeFilename:
					x.Media.Name = at.FileName
				case *tg.DocumentAttributeSticker:
					x.Kind = core.Sticker
					if x.Text == "" {
						x.Text = at.Alt
					}
				case *tg.DocumentAttributeAnimated:
					if x.Kind == core.File {
						x.Kind = core.Video
					}
				}
			}
			s.Loc = &fileLoc{Kind: "document", ID: d.ID, Hash: d.AccessHash, Ref: d.FileReference}
		}
	case *tg.MessageMediaWebPage:
		if wp, ok := md.Webpage.(*tg.WebPage); ok && (wp.Title != "" || wp.Description != "" || wp.Photo != nil) {
			x.Link = &core.Link{URL: wp.URL, Title: wp.Title, Description: wp.Description, Site: wp.SiteName}
			if p, ok := wp.Photo.(*tg.Photo); ok {
				for _, sz := range p.Sizes {
					if ps, ok := sz.(*tg.PhotoStrippedSize); ok {
						x.Link.Thumb = core.StrippedJPEG(ps.Bytes)
					}
				}
			}
		}
	case *tg.MessageMediaGeo:
		if g, ok := md.Geo.(*tg.GeoPoint); ok {
			x.Kind, x.Text = core.Location, fmt.Sprintf("https://maps.apple.com/?ll=%f,%f", g.Lat, g.Long)
		}
	case *tg.MessageMediaContact:
		x.Kind, x.Text = core.Contact, strings.TrimSpace(md.FirstName+" "+md.LastName+" "+md.PhoneNumber)
	case *tg.MessageMediaPoll:
		x.Text = "Poll: " + md.Poll.Question.Text
	}
	if rs, ok := m.GetReactions(); ok {
		x.Reactions = map[string]string{}
		for _, r := range rs.RecentReactions {
			if e, ok := r.Reaction.(*tg.ReactionEmoji); ok {
				who := ""
				if pu, ok := r.PeerID.(*tg.PeerUser); ok {
					who = "u" + strconv.FormatInt(pu.UserID, 10)
					if pu.UserID == c.self {
						who = "me"
					}
				}
				x.Reactions[who] = e.Emoticon
			}
		}
		if len(x.Reactions) == 0 {
			for i, r := range rs.Results {
				if e, ok := r.Reaction.(*tg.ReactionEmoji); ok {
					for n := 0; n < r.Count; n++ {
						x.Reactions[fmt.Sprintf("%d.%d", i, n)] = e.Emoticon
					}
				}
			}
		}
	}
	s.Message = x
	return s
}

// add stores a message (or replaces one); whether it was new.
func (c *Connector) add(s stored) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch := c.chat(s.ChatID)
	if s.Time.After(ch.Last) {
		ch.Last = s.Time
	}
	c.dirty = true
	list := c.messages[s.ChatID]
	for i := range list {
		if list[i].TgID == s.TgID {
			if list[i].Media != nil && s.Media != nil && s.Media.Local == "" {
				s.Media.Local = list[i].Media.Local
			}
			if !s.Unread {
				s.Unread = false
			}
			list[i] = s
			return false
		}
	}
	i := sort.Search(len(list), func(i int) bool { return list[i].TgID > s.TgID })
	list = append(list, stored{})
	copy(list[i+1:], list[i:])
	list[i] = s
	c.messages[s.ChatID] = list
	return true
}

func (c *Connector) handlers(d *tg.UpdateDispatcher) {
	onMessage := func(ctx context.Context, e tg.Entities, mc tg.MessageClass, edited bool) error {
		m, ok := mc.(*tg.Message)
		if !ok {
			return nil
		}
		c.learnEntities(e)
		key, ok := c.keyOfPeer(m.PeerID)
		if !ok {
			return nil
		}
		s := c.convert(m, key, 0, 0)
		s.Unread = !m.Out && !edited
		isNew := c.add(s)
		if isNew && !m.Out {
			c.mu.Lock()
			c.chat(key).Unread++
			c.mu.Unlock()
		}
		mm := s.Message
		c.emit(core.Event{Type: core.EvMessage, Message: &mm, New: isNew && !edited && time.Since(mm.Time) < 5*time.Minute})
		c.emit(core.Event{Type: core.EvChats})
		return nil
	}
	d.OnNewMessage(func(ctx context.Context, e tg.Entities, u *tg.UpdateNewMessage) error {
		return onMessage(ctx, e, u.Message, false)
	})
	d.OnNewChannelMessage(func(ctx context.Context, e tg.Entities, u *tg.UpdateNewChannelMessage) error {
		return onMessage(ctx, e, u.Message, false)
	})
	d.OnEditMessage(func(ctx context.Context, e tg.Entities, u *tg.UpdateEditMessage) error {
		return onMessage(ctx, e, u.Message, true)
	})
	d.OnEditChannelMessage(func(ctx context.Context, e tg.Entities, u *tg.UpdateEditChannelMessage) error {
		return onMessage(ctx, e, u.Message, true)
	})
	d.OnReadHistoryOutbox(func(ctx context.Context, e tg.Entities, u *tg.UpdateReadHistoryOutbox) error {
		if key, ok := c.keyOfPeer(u.Peer); ok {
			c.readOut(key, u.MaxID)
		}
		return nil
	})
	d.OnReadChannelOutbox(func(ctx context.Context, e tg.Entities, u *tg.UpdateReadChannelOutbox) error {
		c.readOut("ch"+strconv.FormatInt(u.ChannelID, 10), u.MaxID)
		return nil
	})
	d.OnReadHistoryInbox(func(ctx context.Context, e tg.Entities, u *tg.UpdateReadHistoryInbox) error {
		if key, ok := c.keyOfPeer(u.Peer); ok {
			c.readIn(key, u.MaxID, u.StillUnreadCount)
		}
		return nil
	})
	d.OnReadChannelInbox(func(ctx context.Context, e tg.Entities, u *tg.UpdateReadChannelInbox) error {
		c.readIn("ch"+strconv.FormatInt(u.ChannelID, 10), u.MaxID, u.StillUnreadCount)
		return nil
	})
	d.OnDeleteMessages(func(ctx context.Context, e tg.Entities, u *tg.UpdateDeleteMessages) error {
		c.deleted("", u.Messages)
		return nil
	})
	d.OnDeleteChannelMessages(func(ctx context.Context, e tg.Entities, u *tg.UpdateDeleteChannelMessages) error {
		c.deleted("ch"+strconv.FormatInt(u.ChannelID, 10), u.Messages)
		return nil
	})
}

func (c *Connector) learnEntities(e tg.Entities) {
	var users []tg.UserClass
	for _, u := range e.Users {
		users = append(users, u)
	}
	var chats []tg.ChatClass
	for _, ch := range e.Chats {
		chats = append(chats, ch)
	}
	for _, ch := range e.Channels {
		chats = append(chats, ch)
	}
	c.learn(users, chats)
}

func (c *Connector) readOut(key string, maxID int) {
	c.mu.Lock()
	var changed []core.Message
	for i := range c.messages[key] {
		m := &c.messages[key][i]
		if m.FromMe && m.TgID <= maxID && m.Status != core.Read {
			m.Status = core.Read
			changed = append(changed, m.Message)
		}
	}
	c.dirty = true
	c.mu.Unlock()
	for i := range changed {
		c.emit(core.Event{Type: core.EvMessage, Message: &changed[i]})
	}
}

func (c *Connector) readIn(key string, maxID, still int) {
	c.mu.Lock()
	for i := range c.messages[key] {
		m := &c.messages[key][i]
		if !m.FromMe && m.TgID <= maxID {
			m.Unread = false
		}
	}
	if ch := c.chats[key]; ch != nil {
		ch.Unread = still
	}
	c.dirty = true
	c.mu.Unlock()
	c.emit(core.Event{Type: core.EvChats})
}

// deleted marks messages deleted (key "": any chat but channels).
func (c *Connector) deleted(key string, ids []int) {
	set := map[int]bool{}
	for _, id := range ids {
		set[id] = true
	}
	c.mu.Lock()
	for k, list := range c.messages {
		if key != "" && k != key || key == "" && strings.HasPrefix(k, "ch") {
			continue
		}
		for i := range list {
			if set[list[i].TgID] {
				list[i].Deleted, list[i].Text, list[i].Media, list[i].Loc = true, "", nil, nil
			}
		}
	}
	c.dirty = true
	c.mu.Unlock()
	c.emit(core.Event{Type: core.EvChats})
}

// --- reading ---------------------------------------------------------------------

func (c *Connector) Chats() []core.Chat {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]core.Chat, 0, len(c.chats))
	for _, ch := range c.chats {
		if ch.Last.IsZero() {
			continue
		}
		out = append(out, *ch)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Last.After(out[j].Last) })
	return out
}

func (c *Connector) Messages(chatID string) []core.Message {
	c.mu.Lock()
	defer c.mu.Unlock()
	list := c.messages[chatID]
	out := make([]core.Message, len(list))
	for i, m := range list {
		out[i] = m.Message
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Time.Before(out[j].Time) })
	return out
}

func (c *Connector) Handles() []core.Handle {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []core.Handle
	for id, u := range c.users {
		out = append(out, core.Handle{Service: core.Telegram, ID: "u" + strconv.FormatInt(id, 10), Name: u.Name, Phone: u.Phone})
	}
	return out
}

// --- acting ----------------------------------------------------------------------

func (c *Connector) connected() (*tg.Client, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.api == nil {
		return nil, errors.New("Telegram is not connected")
	}
	return c.api, nil
}

func (c *Connector) Older(ctx context.Context, chatID string) error {
	c.mu.Lock()
	oldest := 0
	if l := c.messages[chatID]; len(l) > 0 {
		oldest = l[0].TgID
	}
	c.mu.Unlock()
	return c.history(ctx, chatID, oldest, 50, 0, 0)
}

func (c *Connector) Send(ctx context.Context, chatID string, out core.Outgoing) (core.Message, error) {
	api, err := c.connected()
	if err != nil {
		return core.Message{}, err
	}
	c.mu.Lock()
	p, ok := c.peers[chatID]
	c.mu.Unlock()
	if !ok {
		return core.Message{}, errors.New("this chat cannot be written to yet (open it in Telegram once)")
	}
	b := message.NewSender(api).To(p.input()).CloneBuilder()
	if out.ReplyTo != "" {
		if i := strings.LastIndex(out.ReplyTo, ":"); i > 0 {
			if id, err := strconv.Atoi(out.ReplyTo[i+1:]); err == nil {
				b = b.Reply(id)
			}
		}
	}
	var upd tg.UpdatesClass
	if out.Kind == "" || out.Kind == core.Text {
		upd, err = b.Text(ctx, out.Text)
	} else {
		f, uerr := uploader.NewUploader(api).FromPath(ctx, out.Path)
		if uerr != nil {
			return core.Message{}, fmt.Errorf("the upload failed: %v", uerr)
		}
		caption := []message.StyledTextOption{styling.Plain(out.Text)}
		name := filepath.Base(out.Path)
		mt := mime.TypeByExtension(strings.ToLower(filepath.Ext(name)))
		switch out.Kind {
		case core.Photo:
			upd, err = b.Media(ctx, message.UploadedPhoto(f, caption...))
		case core.Voice:
			v := message.UploadedDocument(f).MIME("audio/ogg").Filename(name).Voice()
			if out.Duration > 0 {
				v = v.Duration(out.Duration)
			}
			upd, err = b.Media(ctx, v)
		case core.Audio:
			upd, err = b.Media(ctx, message.UploadedDocument(f, caption...).MIME(mt).Filename(name).Audio())
		case core.Video:
			upd, err = b.Media(ctx, message.UploadedDocument(f, caption...).MIME(firstOf(mt, "video/mp4")).Filename(name).
				Attributes(&tg.DocumentAttributeVideo{SupportsStreaming: true}))
		default:
			upd, err = b.Media(ctx, message.UploadedDocument(f, caption...).MIME(firstOf(mt, "application/octet-stream")).Filename(name).ForceFile(true))
		}
	}
	if err != nil {
		return core.Message{}, err
	}
	// the message as Telegram made it, when the answer carries it
	if m := sentMessage(upd); m != nil {
		s := c.convert(m, chatID, 0, 0)
		if s.Media != nil && out.Path != "" {
			s.Media.Local = out.Path
		}
		c.add(s)
		return s.Message, nil
	}
	x := core.Message{Service: core.Telegram, ChatID: chatID, ID: msgID(chatID, rand.IntN(1<<30)), FromMe: true, Time: time.Now(),
		Kind: out.Kind, Text: out.Text, Status: core.Sent}
	if id := sentID(upd); id != 0 {
		x.ID = msgID(chatID, id)
		c.add(stored{Message: x, TgID: id})
	}
	return x, nil
}

func sentMessage(u tg.UpdatesClass) *tg.Message {
	var list []tg.UpdateClass
	switch x := u.(type) {
	case *tg.Updates:
		list = x.Updates
	case *tg.UpdatesCombined:
		list = x.Updates
	}
	for _, up := range list {
		switch y := up.(type) {
		case *tg.UpdateNewMessage:
			if m, ok := y.Message.(*tg.Message); ok {
				return m
			}
		case *tg.UpdateNewChannelMessage:
			if m, ok := y.Message.(*tg.Message); ok {
				return m
			}
		}
	}
	return nil
}

func sentID(u tg.UpdatesClass) int {
	if s, ok := u.(*tg.UpdateShortSentMessage); ok {
		return s.ID
	}
	return 0
}

func firstOf(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return ""
}

func (c *Connector) Download(ctx context.Context, m core.Message, dir string) (string, error) {
	api, err := c.connected()
	if err != nil {
		return "", err
	}
	c.mu.Lock()
	var loc *fileLoc
	var local string
	for _, s := range c.messages[m.ChatID] {
		if s.ID == m.ID {
			loc = s.Loc
			if s.Media != nil {
				local = s.Media.Local
			}
		}
	}
	c.mu.Unlock()
	if local != "" {
		if _, err := os.Stat(local); err == nil {
			return local, nil
		}
	}
	if loc == nil {
		return "", errors.New("this message has nothing to download")
	}
	var input tg.InputFileLocationClass
	switch loc.Kind {
	case "photo":
		input = &tg.InputPhotoFileLocation{ID: loc.ID, AccessHash: loc.Hash, FileReference: loc.Ref, ThumbSize: loc.Thumb}
	default:
		input = &tg.InputDocumentFileLocation{ID: loc.ID, AccessHash: loc.Hash, FileReference: loc.Ref}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, fileName(m))
	if _, err := downloader.NewDownloader().Download(api, input).ToPath(ctx, path); err != nil {
		return "", fmt.Errorf("the download failed: %v", err)
	}
	c.mu.Lock()
	for i := range c.messages[m.ChatID] {
		s := &c.messages[m.ChatID][i]
		if s.ID == m.ID && s.Media != nil {
			s.Media.Local = path
			c.dirty = true
		}
	}
	c.mu.Unlock()
	return path, nil
}

func fileName(m core.Message) string {
	if m.Media != nil && m.Media.Name != "" {
		n := filepath.Base(strings.ReplaceAll(m.Media.Name, "\\", "/"))
		if n != "." && n != "/" && n != ".." {
			return n
		}
	}
	ext := ".bin"
	if m.Media != nil {
		switch strings.SplitN(m.Media.Mime, ";", 2)[0] {
		case "image/jpeg":
			ext = ".jpg"
		case "audio/ogg":
			ext = ".ogg"
		case "video/mp4":
			ext = ".mp4"
		default:
			if exts, _ := mime.ExtensionsByType(m.Media.Mime); len(exts) > 0 {
				ext = exts[0]
			}
		}
	}
	return fmt.Sprintf("Telegram %s %s%s", m.Kind, m.Time.Local().Format("2006-01-02 15.04.05"), ext)
}

func (c *Connector) MarkRead(ctx context.Context, chatID string) error {
	c.mu.Lock()
	maxID := 0
	for i := range c.messages[chatID] {
		s := &c.messages[chatID][i]
		if s.TgID > maxID {
			maxID = s.TgID
		}
		s.Unread = false
	}
	if ch := c.chats[chatID]; ch != nil {
		ch.Unread = 0
	}
	p, ok := c.peers[chatID]
	api := c.api
	c.dirty = true
	c.mu.Unlock()
	c.emit(core.Event{Type: core.EvChats})
	if api == nil || !ok || maxID == 0 {
		return nil
	}
	if p.Kind == "channel" {
		_, err := api.ChannelsReadHistory(ctx, &tg.ChannelsReadHistoryRequest{
			Channel: &tg.InputChannel{ChannelID: p.ID, AccessHash: p.Hash}, MaxID: maxID})
		return err
	}
	_, err := api.MessagesReadHistory(ctx, &tg.MessagesReadHistoryRequest{Peer: p.input(), MaxID: maxID})
	return err
}

// React sets (or with "" removes) our reaction.
func (c *Connector) React(ctx context.Context, chatID, id, emoji string) error {
	api, err := c.connected()
	if err != nil {
		return err
	}
	c.mu.Lock()
	p, ok := c.peers[chatID]
	c.mu.Unlock()
	i := strings.LastIndex(id, ":")
	n, perr := strconv.Atoi(id[i+1:])
	if !ok || perr != nil {
		return errors.New("this message cannot be reacted to")
	}
	req := &tg.MessagesSendReactionRequest{Peer: p.input(), MsgID: n}
	if emoji != "" {
		req.SetReaction([]tg.ReactionClass{&tg.ReactionEmoji{Emoticon: emoji}})
	}
	_, err = api.MessagesSendReaction(ctx, req)
	return err
}

// Avatar is a chat's profile picture, small.
func (c *Connector) Avatar(ctx context.Context, chatID, dir string) (string, error) {
	api, err := c.connected()
	if err != nil {
		return "", err
	}
	c.mu.Lock()
	p, ok := c.peers[chatID]
	c.mu.Unlock()
	if !ok || p.Photo == 0 {
		return "", nil
	}
	path := core.AvatarPath(dir, core.Telegram, chatID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	loc := &tg.InputPeerPhotoFileLocation{Peer: p.input(), PhotoID: p.Photo}
	if _, err := downloader.NewDownloader().Download(api, loc).ToPath(ctx, path); err != nil {
		os.Remove(path)
		return "", err // asked again later
	}
	return path, nil
}
