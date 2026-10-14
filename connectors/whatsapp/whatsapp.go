// Package whatsapp is msgtui's WhatsApp: a linked device (whatsmeow), the
// chats and messages it has seen kept in a file, media described (size,
// length, a thumbnail) and downloaded only when asked.
package whatsapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
	"google.golang.org/protobuf/proto"
	_ "modernc.org/sqlite" // pure Go SQLite, no cgo

	"gitlab.com/koushamad/msgtui/core"
	"gitlab.com/koushamad/tuikit/fsx"
)

const keepPerChat = 400 // newest messages kept per chat

// Connector is WhatsApp.
type Connector struct {
	sessionPath string // whatsmeow's SQLite file
	storePath   string // chats and messages seen

	mu       sync.Mutex
	client   *whatsmeow.Client
	chats    map[string]*core.Chat
	messages map[string][]stored // by chat, oldest first
	byID     map[string]string   // message ID -> chat ID
	names    map[string]string   // JID -> name, as WhatsApp knows them
	state    core.State
	events   chan<- core.Event
	dirty    bool
}

type stored struct {
	core.Message
	Raw []byte `json:"raw,omitempty"` // the WhatsApp message, for media and replies
}

// New is a WhatsApp connector with its files in dir.
func New(dir string) *Connector {
	return &Connector{
		sessionPath: filepath.Join(dir, "whatsapp.db"),
		storePath:   filepath.Join(dir, "whatsapp.json"),
		chats:       map[string]*core.Chat{},
		messages:    map[string][]stored{},
		byID:        map[string]string{},
		names:       map[string]string{},
	}
}

func (c *Connector) Service() core.Service { return core.WhatsApp }

// Linked says whether a device has been linked (a session file exists).
func (c *Connector) Linked() bool {
	_, err := os.Stat(c.sessionPath)
	return err == nil
}

func (c *Connector) setState(st core.State) {
	c.mu.Lock()
	c.state = st
	ev := c.events
	c.mu.Unlock()
	if ev != nil {
		ev <- core.Event{Type: core.EvStatus, Service: core.WhatsApp, State: st}
	}
}

func (c *Connector) State() core.State {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state
}

// Load reads what was seen before (Start does too).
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
	for id, ch := range f.Chats {
		ch := ch
		c.chats[id] = &ch
	}
	for id, ms := range f.Messages {
		c.messages[id] = ms
		for _, m := range ms {
			c.byID[m.ID] = id
		}
	}
	for k, v := range f.Names {
		c.names[k] = v
	}
	return nil
}

type storeFile struct {
	Version  int                  `json:"version"`
	Chats    map[string]core.Chat `json:"chats"`
	Messages map[string][]stored  `json:"messages"`
	Names    map[string]string    `json:"names"`
}

// Save writes what was seen, when it changed.
func (c *Connector) Save() error {
	c.mu.Lock()
	if !c.dirty {
		c.mu.Unlock()
		return nil
	}
	f := storeFile{Version: 1, Chats: map[string]core.Chat{}, Messages: map[string][]stored{}, Names: map[string]string{}}
	for id, ch := range c.chats {
		f.Chats[id] = *ch
	}
	for id, ms := range c.messages {
		if len(ms) > keepPerChat {
			ms = ms[len(ms)-keepPerChat:]
		}
		f.Messages[id] = ms
	}
	for k, v := range c.names {
		f.Names[k] = v
	}
	c.dirty = false
	c.mu.Unlock()
	data, err := json.Marshal(f)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(c.storePath), 0o700); err != nil {
		return err
	}
	return fsx.WriteFileAtomic(c.storePath, data, 0o600)
}

// Start connects (or shows a code to link) and reports until ctx ends.
func (c *Connector) Start(ctx context.Context, events chan<- core.Event) error {
	c.mu.Lock()
	c.events = events
	c.mu.Unlock()
	if err := c.Load(); err != nil {
		os.Rename(c.storePath, c.storePath+".bad") // a broken file is set aside
	}
	if err := os.MkdirAll(filepath.Dir(c.sessionPath), 0o700); err != nil {
		return err
	}
	container, err := sqlstore.New(ctx, "sqlite", "file:"+c.sessionPath+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)", waLog.Noop)
	if err != nil {
		return fmt.Errorf("the WhatsApp session cannot be opened: %v", err)
	}
	device, err := container.GetFirstDevice(ctx)
	if err != nil {
		return err
	}
	client := whatsmeow.NewClient(device, waLog.Noop)
	client.AddEventHandler(c.handle)
	c.mu.Lock()
	c.client = client
	c.mu.Unlock()

	go c.saveLoop(ctx)
	if client.Store.ID == nil {
		if err := c.link(ctx, client); err != nil {
			c.setState(core.State{Text: "not linked", Err: err.Error()})
			return err
		}
	} else if err := client.Connect(); err != nil {
		c.setState(core.State{Text: "offline", Err: err.Error()})
		return err
	}
	<-ctx.Done()
	client.Disconnect()
	return c.Save()
}

// link shows the codes to scan on the phone until it is linked.
func (c *Connector) link(ctx context.Context, client *whatsmeow.Client) error {
	qr, err := client.GetQRChannel(ctx)
	if err != nil {
		return err
	}
	if err := client.Connect(); err != nil {
		return err
	}
	for item := range qr {
		switch item.Event {
		case "code":
			c.setState(core.State{Text: "scan the code: WhatsApp > Settings > Linked devices > Link a device", QR: item.Code})
		case "success":
			c.setState(core.State{Connected: true, Text: "linked"})
			return nil
		case "timeout":
			return errors.New("the code was not scanned in time")
		}
	}
	return errors.New("linking stopped")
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

func (c *Connector) Close() error {
	c.mu.Lock()
	cl := c.client
	c.mu.Unlock()
	if cl != nil {
		cl.Disconnect()
	}
	return c.Save()
}

// --- reading -----------------------------------------------------------------

func (c *Connector) Chats() []core.Chat {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]core.Chat, 0, len(c.chats))
	for _, ch := range c.chats {
		x := *ch
		x.Channel = strings.HasSuffix(x.ID, "@"+types.NewsletterServer)
		out = append(out, x)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Last.After(out[j].Last) })
	return out
}

func (c *Connector) Messages(chatID string) []core.Message {
	c.mu.Lock()
	defer c.mu.Unlock()
	ms := c.messages[chatID]
	out := make([]core.Message, len(ms))
	for i, m := range ms {
		out[i] = m.Message
	}
	return out
}

func (c *Connector) Handles() []core.Handle {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []core.Handle
	for jid, name := range c.names {
		h := core.Handle{Service: core.WhatsApp, ID: jid, Name: name}
		if j, err := types.ParseJID(jid); err == nil && j.Server == types.DefaultUserServer {
			h.Phone = "+" + j.User
		}
		out = append(out, h)
	}
	return out
}

// --- events from WhatsApp ----------------------------------------------------

func (c *Connector) emit(e core.Event) {
	c.mu.Lock()
	ev := c.events
	c.mu.Unlock()
	if ev != nil {
		e.Service = core.WhatsApp
		ev <- e
	}
}

func (c *Connector) handle(evt any) {
	switch v := evt.(type) {
	case *events.Message:
		c.live(v)
	case *events.HistorySync:
		c.history(v)
	case *events.Receipt:
		c.receipt(v)
	case *events.MarkChatAsRead:
		c.mu.Lock()
		if ch := c.chats[c.canonical(v.JID).String()]; ch != nil {
			if v.Action.GetRead() {
				ch.Unread = 0
			} else if ch.Unread == 0 {
				ch.Unread = 1
			}
			c.dirty = true
		}
		c.mu.Unlock()
		c.emit(core.Event{Type: core.EvChats})
	case *events.Connected:
		c.setState(core.State{Connected: true, Text: "connected"})
		go c.loadNames()
	case *events.Disconnected:
		c.setState(core.State{Text: "offline"})
	case *events.LoggedOut:
		c.setState(core.State{Text: "logged out: link again", Err: fmt.Sprint(v.Reason)})
	case *events.PushName:
		c.mu.Lock()
		if c.names[v.JID.String()] == "" {
			c.names[v.JID.String()] = v.NewPushName
			c.dirty = true
		}
		c.mu.Unlock()
	}
}

// loadNames reads the phone's contacts and the groups.
func (c *Connector) loadNames() {
	c.mu.Lock()
	cl := c.client
	c.mu.Unlock()
	if cl == nil || cl.Store == nil || cl.Store.Contacts == nil {
		return
	}
	ctx := context.Background()
	if all, err := cl.Store.Contacts.GetAllContacts(ctx); err == nil {
		c.mu.Lock()
		for jid, ct := range all {
			if name := firstOf(ct.FullName, ct.PushName); name != "" {
				c.names[jid.String()] = name
			}
		}
		c.dirty = true
		c.mu.Unlock()
	}
	if groups, err := cl.GetJoinedGroups(ctx); err == nil {
		c.mu.Lock()
		for _, g := range groups {
			id := g.JID.String()
			ch := c.chat(id)
			ch.Group = true
			if g.Name != "" {
				ch.Name = g.Name
			}
		}
		c.dirty = true
		c.mu.Unlock()
	}
	c.mu.Lock()
	for id, ch := range c.chats {
		if !ch.Group && (ch.Name == "" || ch.Name == ch.With.Phone) {
			if n := c.names[id]; n != "" {
				ch.Name = n
				ch.With.Name = n
			}
		}
	}
	c.mu.Unlock()
	c.emit(core.Event{Type: core.EvChats})
}

func firstOf(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return ""
}

// canonical turns a hidden id (@lid) into the phone number id when known,
// so one person stays one chat. Called with mu held or not: it does not
// touch the maps.
func (c *Connector) canonical(jid types.JID) types.JID {
	cl := c.client
	if jid.Server != types.HiddenUserServer || cl == nil || cl.Store == nil || cl.Store.LIDs == nil {
		return jid.ToNonAD()
	}
	pn, err := cl.Store.LIDs.GetPNForLID(context.Background(), jid.ToNonAD())
	if err != nil || pn.IsEmpty() {
		return jid.ToNonAD()
	}
	return pn.ToNonAD()
}

// chat is the chat with this id, made when new. mu held.
func (c *Connector) chat(id string) *core.Chat {
	ch := c.chats[id]
	if ch == nil {
		ch = &core.Chat{Service: core.WhatsApp, ID: id}
		if j, err := types.ParseJID(id); err == nil {
			ch.Group = j.Server == types.GroupServer
			ch.Channel = j.Server == types.NewsletterServer
			if !ch.Group {
				ch.With = core.Handle{Service: core.WhatsApp, ID: id}
				if j.Server == types.DefaultUserServer {
					ch.With.Phone = "+" + j.User
				}
				ch.Name = firstOf(c.names[id], ch.With.Phone, j.User)
				ch.With.Name = c.names[id]
			}
		}
		c.chats[id] = ch
	}
	return ch
}

// add stores a message (or replaces one with the same ID); whether it was new.
func (c *Connector) add(m stored) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch := c.chat(m.ChatID)
	if m.Time.After(ch.Last) {
		ch.Last = m.Time
	}
	c.dirty = true
	list := c.messages[m.ChatID]
	if _, seen := c.byID[m.ID]; seen {
		for i := range list {
			if list[i].ID == m.ID {
				keepLocal := list[i].Media
				list[i] = m
				if keepLocal != nil && m.Media != nil && m.Media.Local == "" {
					list[i].Media.Local = keepLocal.Local
				}
				return false
			}
		}
	}
	c.byID[m.ID] = m.ChatID
	i := sort.Search(len(list), func(i int) bool { return list[i].Time.After(m.Time) })
	list = append(list, stored{})
	copy(list[i+1:], list[i:])
	list[i] = m
	c.messages[m.ChatID] = list
	if m.Unread {
		ch.Unread++
	}
	return true
}

// find is a stored message by ID. mu held.
func (c *Connector) find(id string) (*stored, bool) {
	chatID, ok := c.byID[id]
	if !ok {
		return nil, false
	}
	list := c.messages[chatID]
	for i := range list {
		if list[i].ID == id {
			return &list[i], true
		}
	}
	return nil, false
}

func (c *Connector) live(v *events.Message) {
	if v == nil || v.Message == nil {
		return
	}
	info := v.Info
	info.Chat = c.canonical(info.Chat)
	info.Sender = c.canonical(info.Sender)
	if v.Info.PushName != "" && !info.IsFromMe {
		c.mu.Lock()
		if c.names[info.Sender.String()] == "" {
			c.names[info.Sender.String()] = v.Info.PushName
		}
		c.mu.Unlock()
	}
	raw := v.Message
	// changes to earlier messages: deleted, edited, a reaction
	if p := raw.GetProtocolMessage(); p != nil {
		target := p.GetKey().GetID()
		c.mu.Lock()
		m, ok := c.find(target)
		if ok {
			switch p.GetType() {
			case waE2E.ProtocolMessage_REVOKE:
				m.Deleted, m.Text, m.Media = true, "", nil
			case waE2E.ProtocolMessage_MESSAGE_EDIT:
				if t := textOf(p.GetEditedMessage()); t != "" {
					m.Text, m.Edited = t, true
				}
			default:
				ok = false
			}
			c.dirty = c.dirty || ok
		}
		var changed core.Message
		if ok {
			changed = m.Message
		}
		c.mu.Unlock()
		if ok {
			c.emit(core.Event{Type: core.EvMessage, Message: &changed})
		}
		return
	}
	if r := raw.GetReactionMessage(); r != nil {
		c.mu.Lock()
		m, ok := c.find(r.GetKey().GetID())
		if ok {
			who := info.Sender.String()
			if info.IsFromMe {
				who = "me"
			}
			if m.Reactions == nil {
				m.Reactions = map[string]string{}
			}
			if r.GetText() == "" {
				delete(m.Reactions, who)
			} else {
				m.Reactions[who] = r.GetText()
			}
			c.dirty = true
		}
		var changed core.Message
		if ok {
			changed = m.Message
		}
		c.mu.Unlock()
		if ok {
			c.emit(core.Event{Type: core.EvMessage, Message: &changed})
		}
		return
	}
	m, ok := c.convert(info, raw)
	if !ok {
		return
	}
	m.Unread = !m.FromMe
	if c.add(m) {
		mm := m.Message
		c.emit(core.Event{Type: core.EvMessage, Message: &mm, New: time.Since(m.Time) < 5*time.Minute})
	}
	c.emit(core.Event{Type: core.EvChats})
}

func (c *Connector) history(v *events.HistorySync) {
	if v == nil || v.Data == nil {
		return
	}
	c.mu.Lock()
	cl := c.client
	c.mu.Unlock()
	if cl == nil {
		return
	}
	touched := map[string]bool{}
	for _, conv := range v.Data.GetConversations() {
		id := firstOf(conv.GetID(), conv.GetNewJID())
		jid, err := types.ParseJID(id)
		if err != nil {
			continue
		}
		jid = c.canonical(jid)
		id = jid.String()
		c.mu.Lock()
		ch := c.chat(id)
		if n := firstOf(conv.GetName(), conv.GetDisplayName()); n != "" {
			ch.Name = n
		}
		if ts := int64(firstNonZero(conv.GetLastMsgTimestamp(), conv.GetConversationTimestamp())); ts > 0 {
			if t := time.Unix(ts, 0); t.After(ch.Last) {
				ch.Last = t
			}
		}
		ch.Unread = int(conv.GetUnreadCount())
		c.dirty = true
		c.mu.Unlock()
		for _, hm := range conv.GetMessages() {
			wm := hm.GetMessage()
			if wm == nil {
				continue
			}
			parsed, err := cl.ParseWebMessage(jid, wm)
			if err != nil || parsed.Message == nil || parsed.Message.GetProtocolMessage() != nil || parsed.Message.GetReactionMessage() != nil {
				continue
			}
			info := parsed.Info
			info.Chat, info.Sender = c.canonical(info.Chat), c.canonical(info.Sender)
			if m, ok := c.convert(info, parsed.Message); ok {
				c.add(m)
				touched[id] = true
			}
		}
	}
	for id := range touched {
		c.emit(core.Event{Type: core.EvHistory, ChatID: id})
	}
	c.emit(core.Event{Type: core.EvChats})
}

func firstNonZero(a, b uint64) uint64 {
	if a != 0 {
		return a
	}
	return b
}

func (c *Connector) receipt(v *events.Receipt) {
	chatID := c.canonical(v.Chat).String()
	c.mu.Lock()
	changed := []core.Message{}
	if v.IsFromMe {
		// read on another device
		if v.Type == types.ReceiptTypeRead || v.Type == types.ReceiptTypeReadSelf {
			for _, id := range v.MessageIDs {
				if m, ok := c.find(string(id)); ok && m.Unread {
					m.Unread = false
					if ch := c.chats[chatID]; ch != nil && ch.Unread > 0 {
						ch.Unread--
					}
				}
			}
			c.dirty = true
		}
	} else {
		st := core.Status(-1)
		switch v.Type {
		case types.ReceiptTypeDelivered:
			st = core.Delivered
		case types.ReceiptTypeRead, types.ReceiptTypePlayed:
			st = core.Read
		}
		if st >= 0 {
			for _, id := range v.MessageIDs {
				if m, ok := c.find(string(id)); ok && m.FromMe && m.Status < st {
					m.Status = st
					changed = append(changed, m.Message)
				}
			}
			c.dirty = c.dirty || len(changed) > 0
		}
	}
	c.mu.Unlock()
	for i := range changed {
		c.emit(core.Event{Type: core.EvMessage, Message: &changed[i]})
	}
	c.emit(core.Event{Type: core.EvChats})
}

// convert turns a WhatsApp message into msgtui's.
func (c *Connector) convert(info types.MessageInfo, raw *waE2E.Message) (stored, bool) {
	if raw == nil || info.Chat.IsEmpty() {
		return stored{}, false
	}
	if raw.GetEphemeralMessage() != nil {
		raw = raw.GetEphemeralMessage().GetMessage()
	}
	if raw.GetViewOnceMessage() != nil {
		raw = raw.GetViewOnceMessage().GetMessage()
	}
	if raw == nil {
		return stored{}, false
	}
	m := core.Message{Service: core.WhatsApp, ChatID: info.Chat.String(), ID: string(info.ID), FromMe: info.IsFromMe,
		Time: info.Timestamp, Status: core.Sent}
	sender := info.Sender
	if !info.IsGroup && !info.IsFromMe {
		sender = info.Chat
	}
	c.mu.Lock()
	m.From = core.Handle{Service: core.WhatsApp, ID: sender.String(), Name: firstOf(c.names[sender.String()], info.PushName)}
	c.mu.Unlock()
	if sender.Server == types.DefaultUserServer {
		m.From.Phone = "+" + sender.User
	}
	var ctxInfo *waE2E.ContextInfo
	switch {
	case raw.GetConversation() != "":
		m.Kind, m.Text = core.Text, raw.GetConversation()
	case raw.GetExtendedTextMessage() != nil:
		e := raw.GetExtendedTextMessage()
		m.Kind, m.Text, ctxInfo = core.Text, e.GetText(), e.GetContextInfo()
		if e.GetMatchedText() != "" && (e.GetTitle() != "" || e.GetDescription() != "" || len(e.GetJPEGThumbnail()) > 0) {
			m.Link = &core.Link{URL: e.GetMatchedText(), Title: e.GetTitle(), Description: e.GetDescription(), Thumb: e.GetJPEGThumbnail()}
		}
	case raw.GetImageMessage() != nil:
		e := raw.GetImageMessage()
		m.Kind, m.Text, ctxInfo = core.Photo, e.GetCaption(), e.GetContextInfo()
		m.Media = &core.Media{Mime: e.GetMimetype(), Size: int64(e.GetFileLength()), Width: int(e.GetWidth()), Height: int(e.GetHeight()), Thumb: e.GetJPEGThumbnail()}
	case raw.GetVideoMessage() != nil:
		e := raw.GetVideoMessage()
		m.Kind, m.Text, ctxInfo = core.Video, e.GetCaption(), e.GetContextInfo()
		m.Media = &core.Media{Mime: e.GetMimetype(), Size: int64(e.GetFileLength()), Duration: time.Duration(e.GetSeconds()) * time.Second,
			Width: int(e.GetWidth()), Height: int(e.GetHeight()), Thumb: e.GetJPEGThumbnail()}
	case raw.GetAudioMessage() != nil:
		e := raw.GetAudioMessage()
		m.Kind, ctxInfo = core.Audio, e.GetContextInfo()
		if e.GetPTT() {
			m.Kind = core.Voice
		}
		m.Media = &core.Media{Mime: e.GetMimetype(), Size: int64(e.GetFileLength()), Duration: time.Duration(e.GetSeconds()) * time.Second}
	case raw.GetDocumentMessage() != nil:
		e := raw.GetDocumentMessage()
		m.Kind, m.Text, ctxInfo = core.File, e.GetCaption(), e.GetContextInfo()
		m.Media = &core.Media{Mime: e.GetMimetype(), Name: firstOf(e.GetFileName(), e.GetTitle()), Size: int64(e.GetFileLength()), Thumb: e.GetJPEGThumbnail()}
	case raw.GetDocumentWithCaptionMessage() != nil:
		return c.convert(info, raw.GetDocumentWithCaptionMessage().GetMessage())
	case raw.GetStickerMessage() != nil:
		e := raw.GetStickerMessage()
		m.Kind, ctxInfo = core.Sticker, e.GetContextInfo()
		m.Media = &core.Media{Mime: e.GetMimetype(), Size: int64(e.GetFileLength())}
	case raw.GetLocationMessage() != nil:
		e := raw.GetLocationMessage()
		m.Kind, ctxInfo = core.Location, e.GetContextInfo()
		m.Text = strings.TrimSpace(firstOf(e.GetName(), e.GetAddress()) + fmt.Sprintf(" https://maps.apple.com/?ll=%f,%f", e.GetDegreesLatitude(), e.GetDegreesLongitude()))
	case raw.GetLiveLocationMessage() != nil:
		e := raw.GetLiveLocationMessage()
		m.Kind, ctxInfo = core.Location, e.GetContextInfo()
		m.Text = fmt.Sprintf("Live location https://maps.apple.com/?ll=%f,%f", e.GetDegreesLatitude(), e.GetDegreesLongitude())
	case raw.GetContactMessage() != nil:
		e := raw.GetContactMessage()
		m.Kind, m.Text, ctxInfo = core.Contact, e.GetDisplayName(), e.GetContextInfo()
	case raw.GetPollCreationMessage() != nil || raw.GetPollCreationMessageV3() != nil:
		p := raw.GetPollCreationMessage()
		if p == nil {
			p = raw.GetPollCreationMessageV3()
		}
		var opts []string
		for _, o := range p.GetOptions() {
			opts = append(opts, o.GetOptionName())
		}
		m.Kind, m.Text = core.Text, "Poll: "+p.GetName()+" ("+strings.Join(opts, " / ")+")"
	default:
		return stored{}, false
	}
	if ctxInfo != nil {
		m.Forwarded = ctxInfo.GetIsForwarded()
		if q := ctxInfo.GetQuotedMessage(); q != nil {
			quote := &core.Quote{ID: ctxInfo.GetStanzaID(), Text: textOf(q)}
			if quote.Text == "" {
				quote.Text = mediaWord(q)
			}
			if p := ctxInfo.GetParticipant(); p != "" {
				c.mu.Lock()
				quote.From = c.names[p]
				c.mu.Unlock()
				if c.client != nil && c.client.Store != nil && c.client.Store.ID != nil && strings.HasPrefix(p, c.client.Store.ID.User+"@") {
					quote.From = "You"
				}
			}
			m.Reply = quote
		}
	}
	b, _ := proto.Marshal(raw)
	return stored{Message: m, Raw: b}, true
}

func textOf(m *waE2E.Message) string {
	if m == nil {
		return ""
	}
	return firstOf(m.GetConversation(), m.GetExtendedTextMessage().GetText(), m.GetImageMessage().GetCaption(),
		m.GetVideoMessage().GetCaption(), m.GetDocumentMessage().GetCaption())
}

func mediaWord(m *waE2E.Message) string {
	switch {
	case m.GetImageMessage() != nil:
		return "Photo"
	case m.GetVideoMessage() != nil:
		return "Video"
	case m.GetAudioMessage() != nil:
		if m.GetAudioMessage().GetPTT() {
			return "Voice message"
		}
		return "Audio"
	case m.GetDocumentMessage() != nil:
		return "File"
	case m.GetStickerMessage() != nil:
		return "Sticker"
	}
	return "Message"
}

// --- acting ------------------------------------------------------------------

var errOffline = errors.New("WhatsApp is not connected")

func (c *Connector) connected() (*whatsmeow.Client, error) {
	c.mu.Lock()
	cl := c.client
	c.mu.Unlock()
	if cl == nil || !cl.IsConnected() {
		return nil, errOffline
	}
	return cl, nil
}

func (c *Connector) Send(ctx context.Context, chatID string, out core.Outgoing) (core.Message, error) {
	cl, err := c.connected()
	if err != nil {
		return core.Message{}, err
	}
	to, err := types.ParseJID(chatID)
	if err != nil {
		return core.Message{}, err
	}
	var ctxInfo *waE2E.ContextInfo
	var quote *core.Quote
	if out.ReplyTo != "" {
		c.mu.Lock()
		if q, ok := c.find(out.ReplyTo); ok && len(q.Raw) > 0 {
			qm := &waE2E.Message{}
			if proto.Unmarshal(q.Raw, qm) == nil {
				ctxInfo = &waE2E.ContextInfo{StanzaID: proto.String(q.ID), QuotedMessage: qm}
				if q.From.ID != "" && to.Server == types.GroupServer {
					ctxInfo.Participant = proto.String(q.From.ID)
				}
				quote = &core.Quote{ID: q.ID, From: q.From.Name, Text: firstOf(q.Text, string(q.Kind))}
				if q.FromMe {
					quote.From = "You"
				}
			}
		}
		c.mu.Unlock()
	}
	raw := &waE2E.Message{}
	m := core.Message{Service: core.WhatsApp, ChatID: chatID, FromMe: true, Kind: out.Kind, Text: out.Text, Reply: quote, Status: core.Sent}
	if out.Kind == "" || out.Kind == core.Text {
		m.Kind = core.Text
		if ctxInfo != nil {
			raw.ExtendedTextMessage = &waE2E.ExtendedTextMessage{Text: proto.String(out.Text), ContextInfo: ctxInfo}
		} else {
			raw.Conversation = proto.String(out.Text)
		}
	} else {
		data, err := os.ReadFile(out.Path)
		if err != nil {
			return core.Message{}, err
		}
		mimeType := mimeOf(out.Path, data)
		mt := whatsmeow.MediaDocument
		switch out.Kind {
		case core.Photo:
			mt = whatsmeow.MediaImage
		case core.Video:
			mt = whatsmeow.MediaVideo
		case core.Voice, core.Audio:
			mt = whatsmeow.MediaAudio
		}
		up, err := cl.Upload(ctx, data, mt)
		if err != nil {
			return core.Message{}, fmt.Errorf("the upload failed: %v", err)
		}
		n := uint64(len(data))
		m.Media = &core.Media{Mime: mimeType, Name: filepath.Base(out.Path), Size: int64(n), Local: out.Path}
		switch out.Kind {
		case core.Photo:
			raw.ImageMessage = &waE2E.ImageMessage{Mimetype: proto.String(mimeType), Caption: proto.String(out.Text), URL: &up.URL,
				DirectPath: &up.DirectPath, MediaKey: up.MediaKey, FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256, FileLength: &n, ContextInfo: ctxInfo}
		case core.Video:
			raw.VideoMessage = &waE2E.VideoMessage{Mimetype: proto.String(mimeType), Caption: proto.String(out.Text), URL: &up.URL,
				DirectPath: &up.DirectPath, MediaKey: up.MediaKey, FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256, FileLength: &n, ContextInfo: ctxInfo}
		case core.Voice, core.Audio:
			if out.Kind == core.Voice {
				mimeType = "audio/ogg; codecs=opus"
			}
			raw.AudioMessage = &waE2E.AudioMessage{Mimetype: proto.String(mimeType), URL: &up.URL, DirectPath: &up.DirectPath,
				MediaKey: up.MediaKey, FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256, FileLength: &n,
				PTT: proto.Bool(out.Kind == core.Voice), ContextInfo: ctxInfo}
			if d := out.Duration; d > 0 {
				raw.AudioMessage.Seconds = proto.Uint32(uint32(d.Seconds()))
				m.Media.Duration = d
			}
		default:
			m.Kind = core.File
			name := filepath.Base(out.Path)
			raw.DocumentMessage = &waE2E.DocumentMessage{Mimetype: proto.String(mimeType), FileName: proto.String(name), Title: proto.String(name),
				Caption: proto.String(out.Text), URL: &up.URL, DirectPath: &up.DirectPath, MediaKey: up.MediaKey,
				FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256, FileLength: &n, ContextInfo: ctxInfo}
		}
	}
	resp, err := cl.SendMessage(ctx, to, raw)
	if err != nil {
		return core.Message{}, err
	}
	m.ID, m.Time = string(resp.ID), resp.Timestamp
	if cl.Store != nil && cl.Store.ID != nil {
		m.From = core.Handle{Service: core.WhatsApp, ID: cl.Store.ID.ToNonAD().String(), Name: "You"}
	}
	b, _ := proto.Marshal(raw)
	c.add(stored{Message: m, Raw: b})
	return m, nil
}

func mimeOf(path string, data []byte) string {
	if t := mime.TypeByExtension(strings.ToLower(filepath.Ext(path))); t != "" {
		if i := strings.Index(t, ";"); i > 0 {
			t = t[:i]
		}
		return t
	}
	n := min(512, len(data))
	return strings.SplitN(http.DetectContentType(data[:n]), ";", 2)[0]
}

func (c *Connector) Download(ctx context.Context, m core.Message, dir string) (string, error) {
	c.mu.Lock()
	s, ok := c.find(m.ID)
	var raw []byte
	var local string
	if ok {
		raw = s.Raw
		if s.Media != nil {
			local = s.Media.Local
		}
	}
	c.mu.Unlock()
	if local != "" {
		if _, err := os.Stat(local); err == nil {
			return local, nil
		}
	}
	if !ok || len(raw) == 0 {
		return "", errors.New("this message has nothing to download")
	}
	wm := &waE2E.Message{}
	if err := proto.Unmarshal(raw, wm); err != nil {
		return "", err
	}
	cl, err := c.connected()
	if err != nil {
		return "", err
	}
	var d whatsmeow.DownloadableMessage
	switch {
	case wm.GetImageMessage() != nil:
		d = wm.GetImageMessage()
	case wm.GetVideoMessage() != nil:
		d = wm.GetVideoMessage()
	case wm.GetAudioMessage() != nil:
		d = wm.GetAudioMessage()
	case wm.GetDocumentMessage() != nil:
		d = wm.GetDocumentMessage()
	case wm.GetStickerMessage() != nil:
		d = wm.GetStickerMessage()
	default:
		return "", errors.New("this message has nothing to download")
	}
	data, err := cl.Download(ctx, d)
	if err != nil {
		return "", fmt.Errorf("the download failed (old media may be gone from WhatsApp): %v", err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, fileName(m))
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return "", err
	}
	c.mu.Lock()
	if s, ok := c.find(m.ID); ok && s.Media != nil {
		s.Media.Local = path
		c.dirty = true
	}
	c.mu.Unlock()
	return path, nil
}

// fileName for a download: the sender's file name, else the kind, the
// time and the type's extension.
func fileName(m core.Message) string {
	if m.Media != nil && m.Media.Name != "" {
		n := filepath.Base(strings.ReplaceAll(m.Media.Name, "\\", "/"))
		if n != "." && n != "/" {
			return n
		}
	}
	ext := ".bin"
	if m.Media != nil {
		mt := strings.SplitN(m.Media.Mime, ";", 2)[0]
		switch mt {
		case "image/jpeg":
			ext = ".jpg"
		case "audio/ogg":
			ext = ".ogg"
		case "video/mp4":
			ext = ".mp4"
		default:
			if exts, _ := mime.ExtensionsByType(mt); len(exts) > 0 {
				ext = exts[0]
			}
		}
	}
	return fmt.Sprintf("WhatsApp %s %s%s", strings.Title(string(m.Kind)), m.Time.Local().Format("2006-01-02 15.04.05"), ext)
}

func (c *Connector) MarkRead(ctx context.Context, chatID string) error {
	chat, err := types.ParseJID(chatID)
	if err != nil {
		return err
	}
	c.mu.Lock()
	type batch struct {
		ids []types.MessageID
		at  time.Time
	}
	bySender := map[string]*batch{}
	for i := range c.messages[chatID] {
		m := &c.messages[chatID][i]
		if !m.Unread {
			continue
		}
		m.Unread = false
		sender := chatID
		if chat.Server == types.GroupServer {
			sender = m.From.ID
		}
		b := bySender[sender]
		if b == nil {
			b = &batch{}
			bySender[sender] = b
		}
		b.ids = append(b.ids, types.MessageID(m.ID))
		if m.Time.After(b.at) {
			b.at = m.Time
		}
	}
	if ch := c.chats[chatID]; ch != nil {
		ch.Unread = 0
	}
	c.dirty = true
	c.mu.Unlock()
	c.emit(core.Event{Type: core.EvChats})
	cl, err := c.connected()
	if err != nil || len(bySender) == 0 {
		return nil // read here; WhatsApp hears with the next read
	}
	for sender, b := range bySender {
		s, err := types.ParseJID(sender)
		if err != nil {
			continue
		}
		_ = cl.MarkRead(ctx, b.ids, b.at, chat, s)
	}
	return nil
}

func (c *Connector) Older(ctx context.Context, chatID string) error {
	cl, err := c.connected()
	if err != nil {
		return err
	}
	jid, err := types.ParseJID(chatID)
	if err != nil {
		return err
	}
	c.mu.Lock()
	list := c.messages[chatID]
	if len(list) == 0 {
		c.mu.Unlock()
		return errors.New("WhatsApp sends older messages only for a chat with at least one message here")
	}
	oldest := list[0]
	c.mu.Unlock()
	sender := types.EmptyJID
	if s, err := types.ParseJID(oldest.From.ID); err == nil {
		sender = s
	}
	req := cl.BuildHistorySyncRequest(&types.MessageInfo{
		MessageSource: types.MessageSource{Chat: jid, Sender: sender, IsFromMe: oldest.FromMe, IsGroup: jid.Server == types.GroupServer},
		ID:            types.MessageID(oldest.ID), Timestamp: oldest.Time,
	}, 50)
	_, err = cl.SendPeerMessage(ctx, req)
	return err
}

// React sets (or with "" removes) our reaction to a message.
func (c *Connector) React(ctx context.Context, chatID, msgID, emoji string) error {
	cl, err := c.connected()
	if err != nil {
		return err
	}
	chat, err := types.ParseJID(chatID)
	if err != nil {
		return err
	}
	c.mu.Lock()
	m, ok := c.find(msgID)
	sender := types.EmptyJID
	if ok && !m.FromMe {
		sender, _ = types.ParseJID(m.From.ID)
	} else if cl.Store != nil && cl.Store.ID != nil {
		sender = cl.Store.ID.ToNonAD()
	}
	c.mu.Unlock()
	_, err = cl.SendMessage(ctx, chat, cl.BuildReaction(chat, sender, types.MessageID(msgID), emoji))
	return err
}

func sortStored(list []stored) {
	sort.SliceStable(list, func(i, j int) bool { return list[i].Time.Before(list[j].Time) })
}

// Avatar is a chat's profile picture (a person's, a group's), small.
func (c *Connector) Avatar(ctx context.Context, chatID, dir string) (string, error) {
	cl, err := c.connected()
	if err != nil {
		return "", err
	}
	jid, err := types.ParseJID(chatID)
	if err != nil {
		return "", err
	}
	info, err := cl.GetProfilePictureInfo(ctx, jid, &whatsmeow.GetProfilePictureParams{Preview: true})
	switch {
	case errors.Is(err, whatsmeow.ErrProfilePictureNotSet), errors.Is(err, whatsmeow.ErrProfilePictureUnauthorized):
		return "", nil // none, or not shown to us
	case err != nil:
		return "", err // asked again later
	case info == nil || info.URL == "":
		return "", nil
	}
	return core.FetchAvatar(ctx, info.URL, core.AvatarPath(dir, core.WhatsApp, chatID))
}
