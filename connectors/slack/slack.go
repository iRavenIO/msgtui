// Package slack is msgtui's Slack: one workspace per connector, as the
// person (a user token), with new messages coming over Socket Mode (an
// app-level token). Both tokens come from a Slack app made from msgtui's
// manifest in that workspace ("msgtui login slack").
package slack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/slack-go/slack"
	"github.com/slack-go/slack/slackevents"
	"github.com/slack-go/slack/socketmode"

	"gitlab.com/koushamad/msgtui/core"
	"gitlab.com/koushamad/tuikit/fsx"
)

const keepPerChat = 300

// Connector is one Slack workspace.
type Connector struct {
	Team                string // the workspace's name, from login
	userToken, appToken string
	storePath           string

	mu       sync.Mutex
	api      *slack.Client
	self     string
	chats    map[string]*core.Chat
	messages map[string][]core.Message
	users    map[string]person
	fileURLs map[string]string // "chat/ts" -> the file's private download URL
	state    core.State
	events   chan<- core.Event
	dirty    bool
}

type person struct {
	Image string `json:"image,omitempty"`
	Name  string `json:"name"`
	Email string `json:"email,omitempty"`
	Phone string `json:"phone,omitempty"`
}

// New is a Slack connector for one workspace (team), its files in dir.
func New(dir, team, userToken, appToken string) *Connector {
	return &Connector{Team: team, userToken: userToken, appToken: appToken,
		storePath: filepath.Join(dir, "slack-"+safe(team)+".json"),
		chats:     map[string]*core.Chat{}, messages: map[string][]core.Message{}, users: map[string]person{},
		fileURLs: map[string]string{}}
}

func safe(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' {
			return r
		}
		return '_'
	}, s)
}

func (c *Connector) Service() core.Service { return core.Slack }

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
		ev <- core.Event{Type: core.EvStatus, Service: core.Slack, State: st}
	}
}

func (c *Connector) emit(e core.Event) {
	c.mu.Lock()
	ev := c.events
	c.mu.Unlock()
	if ev != nil {
		e.Service = core.Slack
		ev <- e
	}
}

// Check signs in with the tokens and says whose workspace it is.
func Check(ctx context.Context, userToken, appToken string) (team, user string, err error) {
	api := slack.New(userToken, slack.OptionAppLevelToken(appToken))
	r, err := api.AuthTestContext(ctx)
	if err != nil {
		return "", "", err
	}
	return r.Team, r.User, nil
}

// --- the saved store -------------------------------------------------------------

type storeFile struct {
	Self     string                    `json:"self"`
	Chats    map[string]core.Chat      `json:"chats"`
	Messages map[string][]core.Message `json:"messages"`
	Users    map[string]person         `json:"users"`
	Files    map[string]string         `json:"files"`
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
	for k, v := range f.Messages {
		c.messages[k] = v
	}
	for k, v := range f.Users {
		c.users[k] = v
	}
	for k, v := range f.Files {
		c.fileURLs[k] = v
	}
	return nil
}

func (c *Connector) Save() error {
	c.mu.Lock()
	if !c.dirty {
		c.mu.Unlock()
		return nil
	}
	f := storeFile{Self: c.self, Chats: map[string]core.Chat{}, Messages: map[string][]core.Message{}, Users: c.users, Files: c.fileURLs}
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

func (c *Connector) Close() error { return c.Save() }

// --- following -------------------------------------------------------------------

func (c *Connector) Start(ctx context.Context, events chan<- core.Event) error {
	c.mu.Lock()
	c.events = events
	c.mu.Unlock()
	if err := c.Load(); err != nil {
		os.Rename(c.storePath, c.storePath+".bad")
	}
	if c.userToken == "" || c.appToken == "" {
		c.setState(core.State{Text: "not linked: msgtui login slack"})
		<-ctx.Done()
		return nil
	}
	api := slack.New(c.userToken, slack.OptionAppLevelToken(c.appToken))
	auth, err := api.AuthTestContext(ctx)
	if err != nil {
		c.setState(core.State{Text: "signed out: msgtui login slack", Err: err.Error()})
		<-ctx.Done()
		return nil
	}
	c.mu.Lock()
	c.api, c.self, c.dirty = api, auth.UserID, true
	c.mu.Unlock()
	go c.saveLoop(ctx)
	go c.loadAll(ctx)
	sm := socketmode.New(api)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-sm.Events:
				if !ok {
					return
				}
				c.socketEvent(sm, ev)
			}
		}
	}()
	err = sm.RunContext(ctx)
	_ = c.Save()
	if ctx.Err() != nil {
		return nil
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

func (c *Connector) socketEvent(sm *socketmode.Client, ev socketmode.Event) {
	switch ev.Type {
	case socketmode.EventTypeConnected:
		c.setState(core.State{Connected: true, Text: "connected"})
	case socketmode.EventTypeConnectionError:
		c.setState(core.State{Text: "offline"})
	case socketmode.EventTypeInvalidAuth:
		c.setState(core.State{Text: "the app token was refused: msgtui login slack"})
	case socketmode.EventTypeEventsAPI:
		api, ok := ev.Data.(slackevents.EventsAPIEvent)
		if ev.Request != nil {
			sm.Ack(*ev.Request)
		}
		if !ok || api.Type != slackevents.CallbackEvent {
			return
		}
		switch e := api.InnerEvent.Data.(type) {
		case *slackevents.MessageEvent:
			c.messageEvent(e)
		case *slackevents.ReactionAddedEvent:
			c.reaction(e.Item.Channel, e.Item.Timestamp, e.User, e.Reaction, true)
		case *slackevents.ReactionRemovedEvent:
			c.reaction(e.Item.Channel, e.Item.Timestamp, e.User, e.Reaction, false)
		}
	}
}

// loadAll reads the conversations, the people, and the recent history.
func (c *Connector) loadAll(ctx context.Context) {
	c.mu.Lock()
	api := c.api
	c.mu.Unlock()
	if users, err := api.GetUsersContext(ctx); err == nil {
		c.mu.Lock()
		for _, u := range users {
			name := firstOf(u.Profile.DisplayName, u.RealName, u.Name)
			if u.Profile.RealName != "" {
				name = u.Profile.RealName
			}
			c.users[u.ID] = person{Name: name, Email: strings.ToLower(u.Profile.Email), Phone: u.Profile.Phone, Image: u.Profile.Image72}
		}
		c.dirty = true
		c.mu.Unlock()
	}
	cursor := ""
	var all []slack.Channel
	for i := 0; i < 10; i++ {
		chans, next, err := api.GetConversationsContext(ctx, &slack.GetConversationsParameters{
			Types: []string{"im", "mpim", "private_channel", "public_channel"}, ExcludeArchived: true, Limit: 200, Cursor: cursor})
		if err != nil {
			c.setState(core.State{Connected: true, Text: "connected", Err: "the conversations: " + err.Error()})
			break
		}
		all = append(all, chans...)
		if next == "" {
			break
		}
		cursor = next
	}
	c.mu.Lock()
	for _, ch := range all {
		if !ch.IsIM && !ch.IsMpIM && !ch.IsMember {
			continue
		}
		x := c.chat(ch.ID)
		switch {
		case ch.IsIM:
			u := c.users[ch.User]
			x.Group, x.Name = false, firstOf(u.Name, ch.User)
			x.With = core.Handle{Service: core.Slack, ID: ch.User, Name: u.Name, Email: u.Email, Phone: u.Phone}
		case ch.IsMpIM:
			x.Group, x.Name = true, strings.TrimPrefix(ch.Purpose.Value, "Group messaging with: ")
		default:
			x.Group, x.Channel, x.Name = true, true, "#"+ch.Name
		}
		x.Account = c.Team
	}
	c.mu.Unlock()
	// the newest messages of each, a few at a time (Slack limits the rate)
	for _, ch := range all {
		if ctx.Err() != nil {
			return
		}
		c.mu.Lock()
		_, ok := c.chats[ch.ID]
		c.mu.Unlock()
		if !ok {
			continue
		}
		_ = c.history(ctx, ch.ID, "", 30)
		time.Sleep(1200 * time.Millisecond)
	}
	c.emit(core.Event{Type: core.EvChats})
}

func (c *Connector) history(ctx context.Context, chatID, before string, limit int) error {
	c.mu.Lock()
	api := c.api
	c.mu.Unlock()
	if api == nil {
		return errors.New("Slack is not connected")
	}
	r, err := api.GetConversationHistoryContext(ctx, &slack.GetConversationHistoryParameters{ChannelID: chatID, Latest: before, Limit: limit})
	if err != nil {
		return err
	}
	for i := len(r.Messages) - 1; i >= 0; i-- {
		c.add(c.convert(chatID, r.Messages[i].Msg), false)
	}
	c.emit(core.Event{Type: core.EvHistory, ChatID: chatID})
	c.emit(core.Event{Type: core.EvChats})
	return nil
}

// chat is the conversation with this id. mu held.
func (c *Connector) chat(id string) *core.Chat {
	ch := c.chats[id]
	if ch == nil {
		ch = &core.Chat{Service: core.Slack, ID: id, Name: id, Account: c.Team}
		c.chats[id] = ch
		c.dirty = true
	}
	return ch
}

func tsTime(ts string) time.Time {
	f, _ := strconv.ParseFloat(ts, 64)
	sec := int64(f)
	return time.Unix(sec, int64((f-float64(sec))*1e9))
}

func (c *Connector) convert(chatID string, m slack.Msg) core.Message {
	c.mu.Lock()
	u := c.users[m.User]
	self := c.self
	c.mu.Unlock()
	x := core.Message{Service: core.Slack, ChatID: chatID, ID: m.Timestamp, FromMe: m.User == self && self != "",
		Time: tsTime(m.Timestamp), Kind: core.Text, Text: slackText(m.Text, c.names()), Status: core.Sent,
		From: core.Handle{Service: core.Slack, ID: m.User, Name: firstOf(u.Name, m.Username, m.User), Email: u.Email}}
	if m.Edited != nil {
		x.Edited = true
	}
	if m.ThreadTimestamp != "" && m.ThreadTimestamp != m.Timestamp {
		x.Reply = &core.Quote{ID: m.ThreadTimestamp}
	}
	if len(m.Files) > 0 {
		f := m.Files[0]
		x.Media = &core.Media{Mime: f.Mimetype, Name: f.Name, Size: int64(f.Size), Local: ""}
		switch {
		case strings.HasPrefix(f.Mimetype, "image/"):
			x.Kind = core.Photo
		case strings.HasPrefix(f.Mimetype, "video/"):
			x.Kind = core.Video
		case strings.HasPrefix(f.Mimetype, "audio/"):
			x.Kind = core.Audio
			if f.Filetype == "m4a" && strings.HasPrefix(f.Name, "audio_message") {
				x.Kind = core.Voice
			}
		default:
			x.Kind = core.File
		}
		x.Media.Thumb = nil
		c.mu.Lock()
		c.fileURLs[x.ChatID+"/"+x.ID] = f.URLPrivateDownload
		c.mu.Unlock()
	}
	if len(m.Reactions) > 0 {
		x.Reactions = map[string]string{}
		for _, r := range m.Reactions {
			for _, who := range r.Users {
				if who == self {
					who = "me"
				}
				x.Reactions[who] = emoji(r.Name)
			}
		}
	}
	return x
}

func (c *Connector) names() map[string]string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := map[string]string{}
	for id, u := range c.users {
		out[id] = u.Name
	}
	return out
}

// slackText makes Slack's markup readable: <@U123> as @Name, <url|text>
// as text (url), &amp; and the rest.
func slackText(s string, names map[string]string) string {
	var b strings.Builder
	for {
		i := strings.Index(s, "<")
		if i < 0 {
			b.WriteString(s)
			break
		}
		j := strings.Index(s[i:], ">")
		if j < 0 {
			b.WriteString(s)
			break
		}
		b.WriteString(s[:i])
		inner := s[i+1 : i+j]
		label := ""
		if k := strings.Index(inner, "|"); k >= 0 {
			inner, label = inner[:k], inner[k+1:]
		}
		switch {
		case strings.HasPrefix(inner, "@"):
			b.WriteString("@" + firstOf(names[inner[1:]], label, inner[1:]))
		case strings.HasPrefix(inner, "#"):
			b.WriteString("#" + firstOf(label, inner[1:]))
		case strings.HasPrefix(inner, "!"):
			b.WriteString("@" + strings.TrimPrefix(firstOf(label, inner[1:]), "!"))
		default:
			if label != "" && label != inner {
				b.WriteString(label + " (" + inner + ")")
			} else {
				b.WriteString(inner)
			}
		}
		s = s[i+j+1:]
	}
	return strings.NewReplacer("&amp;", "&", "&lt;", "<", "&gt;", ">").Replace(b.String())
}

// emoji turns Slack's reaction names into the emoji.
func emoji(name string) string {
	if e, ok := map[string]string{"+1": "👍", "thumbsup": "👍", "-1": "👎", "heart": "❤️", "joy": "😂", "laughing": "😆",
		"open_mouth": "😮", "cry": "😢", "pray": "🙏", "fire": "🔥", "tada": "🎉", "eyes": "👀", "white_check_mark": "✅",
		"raised_hands": "🙌", "clap": "👏", "100": "💯", "smile": "😄", "rocket": "🚀", "ok_hand": "👌"}[strings.SplitN(name, "::", 2)[0]]; ok {
		return e
	}
	return ":" + name + ":"
}

// add stores a message (or replaces one); whether it was new.
func (c *Connector) add(m core.Message, live bool) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch := c.chat(m.ChatID)
	if m.Time.After(ch.Last) {
		ch.Last = m.Time
	}
	c.dirty = true
	list := c.messages[m.ChatID]
	for i := range list {
		if list[i].ID == m.ID {
			if list[i].Media != nil && m.Media != nil {
				m.Media.Local = list[i].Media.Local
			}
			m.Unread = list[i].Unread && m.Unread
			list[i] = m
			return false
		}
	}
	if m.Reply != nil {
		for _, o := range list {
			if o.ID == m.Reply.ID {
				m.Reply.Text, m.Reply.From = o.Text, o.From.Name
			}
		}
	}
	i := sort.Search(len(list), func(i int) bool { return list[i].Time.After(m.Time) })
	list = append(list, core.Message{})
	copy(list[i+1:], list[i:])
	list[i] = m
	c.messages[m.ChatID] = list
	if live && m.Unread {
		ch.Unread++
	}
	return true
}

func (c *Connector) messageEvent(e *slackevents.MessageEvent) {
	switch e.SubType {
	case "message_deleted":
		c.mu.Lock()
		for i := range c.messages[e.Channel] {
			if m := &c.messages[e.Channel][i]; m.ID == e.DeletedTimeStamp {
				m.Deleted, m.Text, m.Media = true, "", nil
			}
		}
		c.dirty = true
		c.mu.Unlock()
		c.emit(core.Event{Type: core.EvChats})
		return
	case "message_changed":
		if e.Message == nil {
			return
		}
		m := c.convert(e.Channel, *e.Message)
		c.add(m, false)
		c.emit(core.Event{Type: core.EvMessage, Message: &m})
		return
	case "", "file_share", "thread_broadcast", "me_message":
	default:
		return // joins, topics, bots' changes ...
	}
	msg := slack.Msg{User: e.User, Text: e.Text, Timestamp: e.TimeStamp, ThreadTimestamp: e.ThreadTimeStamp}
	if e.Message != nil {
		msg = *e.Message
	}
	m := c.convert(e.Channel, msg)
	m.Unread = !m.FromMe
	if c.add(m, true) {
		c.emit(core.Event{Type: core.EvMessage, Message: &m, New: time.Since(m.Time) < 5*time.Minute})
	}
	c.emit(core.Event{Type: core.EvChats})
}

func (c *Connector) reaction(chatID, ts, who, name string, on bool) {
	c.mu.Lock()
	if who == c.self {
		who = "me"
	}
	var changed *core.Message
	for i := range c.messages[chatID] {
		m := &c.messages[chatID][i]
		if m.ID != ts {
			continue
		}
		if m.Reactions == nil {
			m.Reactions = map[string]string{}
		}
		if on {
			m.Reactions[who] = emoji(name)
		} else {
			delete(m.Reactions, who)
		}
		cp := *m
		changed = &cp
		c.dirty = true
	}
	c.mu.Unlock()
	if changed != nil {
		c.emit(core.Event{Type: core.EvMessage, Message: changed})
	}
}

// --- reading and acting ------------------------------------------------------------

func (c *Connector) Chats() []core.Chat {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]core.Chat, 0, len(c.chats))
	for _, ch := range c.chats {
		if !ch.Last.IsZero() {
			out = append(out, *ch)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Last.After(out[j].Last) })
	return out
}

func (c *Connector) Messages(chatID string) []core.Message {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]core.Message{}, c.messages[chatID]...)
}

func (c *Connector) Handles() []core.Handle {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []core.Handle
	for id, u := range c.users {
		out = append(out, core.Handle{Service: core.Slack, ID: id, Name: u.Name, Email: u.Email, Phone: u.Phone})
	}
	return out
}

func (c *Connector) Older(ctx context.Context, chatID string) error {
	c.mu.Lock()
	before := ""
	if l := c.messages[chatID]; len(l) > 0 {
		before = l[0].ID
	}
	c.mu.Unlock()
	return c.history(ctx, chatID, before, 50)
}

func (c *Connector) connected() (*slack.Client, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.api == nil {
		return nil, errors.New("Slack is not connected")
	}
	return c.api, nil
}

func (c *Connector) Send(ctx context.Context, chatID string, out core.Outgoing) (core.Message, error) {
	api, err := c.connected()
	if err != nil {
		return core.Message{}, err
	}
	if out.Kind != "" && out.Kind != core.Text {
		st, err := os.Stat(out.Path)
		if err != nil {
			return core.Message{}, err
		}
		_, err = api.UploadFileContext(ctx, slack.UploadFileParameters{File: out.Path, FileSize: int(st.Size()),
			Filename: filepath.Base(out.Path), Channel: chatID, InitialComment: out.Text, ThreadTimestamp: out.ReplyTo})
		if err != nil {
			return core.Message{}, err
		}
		return core.Message{Service: core.Slack, ChatID: chatID, FromMe: true, Time: time.Now(), Kind: out.Kind, Status: core.Sent}, nil
	}
	opts := []slack.MsgOption{slack.MsgOptionText(out.Text, false), slack.MsgOptionAsUser(true)}
	if out.ReplyTo != "" {
		opts = append(opts, slack.MsgOptionTS(out.ReplyTo))
	}
	_, ts, err := api.PostMessageContext(ctx, chatID, opts...)
	if err != nil {
		return core.Message{}, err
	}
	c.mu.Lock()
	self := c.self
	c.mu.Unlock()
	m := core.Message{Service: core.Slack, ChatID: chatID, ID: ts, FromMe: true, Time: tsTime(ts), Kind: core.Text, Text: out.Text,
		Status: core.Sent, From: core.Handle{Service: core.Slack, ID: self, Name: "You"}}
	if out.ReplyTo != "" {
		m.Reply = &core.Quote{ID: out.ReplyTo}
	}
	c.add(m, false)
	return m, nil
}

func (c *Connector) Download(ctx context.Context, m core.Message, dir string) (string, error) {
	api, err := c.connected()
	if err != nil {
		return "", err
	}
	c.mu.Lock()
	u := c.fileURLs[m.ChatID+"/"+m.ID]
	c.mu.Unlock()
	if m.Media != nil && m.Media.Local != "" {
		if _, err := os.Stat(m.Media.Local); err == nil {
			return m.Media.Local, nil
		}
	}
	if u == "" || m.Media == nil {
		return "", errors.New("this message has nothing to download")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, filepath.Base(firstOf(m.Media.Name, "slack-file")))
	f, err := os.Create(path)
	if err != nil {
		return "", err
	}
	if err := api.GetFileContext(ctx, u, f); err != nil {
		f.Close()
		return "", err
	}
	f.Close()
	c.mu.Lock()
	for i := range c.messages[m.ChatID] {
		if x := &c.messages[m.ChatID][i]; x.ID == m.ID && x.Media != nil {
			x.Media.Local = path
			c.dirty = true
		}
	}
	c.mu.Unlock()
	return path, nil
}

func (c *Connector) MarkRead(ctx context.Context, chatID string) error {
	c.mu.Lock()
	last := ""
	for i := range c.messages[chatID] {
		c.messages[chatID][i].Unread = false
		last = c.messages[chatID][i].ID
	}
	if ch := c.chats[chatID]; ch != nil {
		ch.Unread = 0
	}
	api := c.api
	c.dirty = true
	c.mu.Unlock()
	c.emit(core.Event{Type: core.EvChats})
	if api == nil || last == "" {
		return nil
	}
	return api.MarkConversationContext(ctx, chatID, last)
}

// React adds (or with "" removes) our reaction; Slack names emoji.
func (c *Connector) React(ctx context.Context, chatID, msgID, e string) error {
	api, err := c.connected()
	if err != nil {
		return err
	}
	name := map[string]string{"👍": "+1", "❤️": "heart", "😂": "joy", "😮": "open_mouth", "😢": "cry", "🙏": "pray"}[e]
	if name == "" {
		return fmt.Errorf("Slack has no %s here", e)
	}
	return api.AddReactionContext(ctx, name, slack.NewRefToMessage(chatID, msgID))
}

func firstOf(s ...string) string {
	for _, x := range s {
		if strings.TrimSpace(x) != "" {
			return x
		}
	}
	return ""
}

// Avatar is a person's picture (channels have none).
func (c *Connector) Avatar(ctx context.Context, chatID, dir string) (string, error) {
	c.mu.Lock()
	ch := c.chats[chatID]
	var url string
	if ch != nil && !ch.Group {
		url = c.users[ch.With.ID].Image
	}
	c.mu.Unlock()
	if url == "" {
		return "", nil
	}
	return core.FetchAvatar(ctx, url, core.AvatarPath(dir, core.Slack, chatID))
}
