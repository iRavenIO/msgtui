// Package imessage is msgtui's iMessage (and SMS through the iPhone): a
// small bridge on the Mac (Bridge, "msgtui imessage-bridge") reads
// Messages and sends through it; this side asks it over HTTP with a
// token, keeps what it has seen, and follows new messages.
package imessage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"gitlab.com/koushamad/msgtui/core"
	"gitlab.com/koushamad/tuikit/fsx"
)

const keepPerChat = 400

// Connector is iMessage through a bridge.
type Connector struct {
	URL, Token string
	storePath  string
	http       *http.Client

	mu       sync.Mutex
	chats    map[string]*core.Chat
	messages map[string][]Wire
	since    int64 // the newest row seen
	state    core.State
	events   chan<- core.Event
	dirty    bool
}

// New is an iMessage connector with its files in dir; url and token are
// the bridge's (empty: not set up).
func New(dir, bridgeURL, token string) *Connector {
	return &Connector{URL: strings.TrimRight(bridgeURL, "/"), Token: token,
		storePath: filepath.Join(dir, "imessage.json"), http: &http.Client{Timeout: 60 * time.Second},
		chats: map[string]*core.Chat{}, messages: map[string][]Wire{}}
}

func (c *Connector) Service() core.Service { return core.IMessage }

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
		ev <- core.Event{Type: core.EvStatus, Service: core.IMessage, State: st}
	}
}

func (c *Connector) emit(e core.Event) {
	c.mu.Lock()
	ev := c.events
	c.mu.Unlock()
	if ev != nil {
		e.Service = core.IMessage
		ev <- e
	}
}

// get asks the bridge.
func (c *Connector) get(ctx context.Context, path string, q url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.URL+path+"?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 2000))
		if resp.StatusCode == http.StatusUnauthorized {
			return errors.New("the Mac's bridge refused the token: msgtui login imessage")
		}
		return fmt.Errorf("the Mac's bridge: %s", strings.TrimSpace(string(b)))
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// Ping checks the bridge (for login).
func (c *Connector) Ping(ctx context.Context) error { return c.get(ctx, "/v1/ping", nil, nil) }

// --- the saved store -------------------------------------------------------------

type storeFile struct {
	Since    int64                `json:"since"`
	Chats    map[string]core.Chat `json:"chats"`
	Messages map[string][]Wire    `json:"messages"`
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
	c.since = f.Since
	for k, v := range f.Chats {
		v := v
		c.chats[k] = &v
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
	f := storeFile{Since: c.since, Chats: map[string]core.Chat{}, Messages: map[string][]Wire{}}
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
	if c.URL == "" || c.Token == "" {
		c.setState(core.State{Text: "not linked: msgtui login imessage"})
		<-ctx.Done()
		return nil
	}
	go c.saveLoop(ctx)
	first := true
	backoff := time.Second
	for ctx.Err() == nil {
		if err := c.refreshChats(ctx, first); err != nil {
			c.setState(core.State{Text: "the Mac cannot be reached", Err: err.Error()})
			select {
			case <-ctx.Done():
			case <-time.After(backoff):
			}
			backoff = min(backoff*2, 2*time.Minute)
			continue
		}
		first = false
		backoff = time.Second
		c.setState(core.State{Connected: true, Text: "connected"})
		// follow until something fails; the chat list again every few minutes
		until := time.Now().Add(5 * time.Minute)
		for ctx.Err() == nil && time.Now().Before(until) {
			if err := c.poll(ctx); err != nil {
				if ctx.Err() == nil {
					c.setState(core.State{Text: "the Mac cannot be reached", Err: err.Error()})
				}
				break
			}
		}
	}
	return c.Save()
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

// refreshChats reads the chat list; the first time also the recent chats'
// newest messages.
func (c *Connector) refreshChats(ctx context.Context, first bool) error {
	var chats []core.Chat
	if err := c.get(ctx, "/v1/chats", nil, &chats); err != nil {
		return err
	}
	c.mu.Lock()
	for _, ch := range chats {
		ch := ch
		c.chats[ch.ID] = &ch
	}
	empty := c.since == 0
	c.dirty = true
	c.mu.Unlock()
	if first {
		sort.SliceStable(chats, func(i, j int) bool { return chats[i].Last.After(chats[j].Last) })
		for i, ch := range chats {
			if i == 40 {
				break
			}
			c.mu.Lock()
			have := len(c.messages[ch.ID])
			c.mu.Unlock()
			if have == 0 || empty {
				_ = c.history(ctx, ch.ID, 0, 40)
			}
		}
	}
	c.emit(core.Event{Type: core.EvChats})
	return nil
}

func (c *Connector) history(ctx context.Context, chatID string, before int64, limit int) error {
	var list []Wire
	q := url.Values{"chat": {chatID}, "limit": {fmt.Sprint(limit)}}
	if before > 0 {
		q.Set("before", fmt.Sprint(before))
	}
	if err := c.get(ctx, "/v1/messages", q, &list); err != nil {
		return err
	}
	for i := len(list) - 1; i >= 0; i-- {
		c.apply(list[i], false)
	}
	c.emit(core.Event{Type: core.EvHistory, ChatID: chatID})
	return nil
}

// poll waits for new messages and takes them in.
func (c *Connector) poll(ctx context.Context) error {
	c.mu.Lock()
	since := c.since
	c.mu.Unlock()
	if since == 0 {
		// start from the newest: what came before is history
		for _, list := range c.messages {
			for _, w := range list {
				since = max(since, w.Row)
			}
		}
	}
	var list []Wire
	if err := c.get(ctx, "/v1/updates", url.Values{"since": {fmt.Sprint(since)}, "wait": {"25"}}, &list); err != nil {
		return err
	}
	for _, w := range list {
		c.apply(w, true)
	}
	if len(list) > 0 {
		c.emit(core.Event{Type: core.EvChats})
	}
	return nil
}

// apply takes in a message (or a reaction to one).
func (c *Connector) apply(w Wire, live bool) {
	c.mu.Lock()
	if w.Row > c.since {
		c.since = w.Row
	}
	c.dirty = true
	if w.Target != "" {
		// a tapback: a reaction on another message
		var changed *core.Message
		for i := range c.messages[w.ChatID] {
			m := &c.messages[w.ChatID][i]
			if m.ID != w.Target {
				continue
			}
			who := w.From.ID
			if w.FromMe {
				who = "me"
			}
			if m.Reactions == nil {
				m.Reactions = map[string]string{}
			}
			if w.Remove {
				delete(m.Reactions, who)
			} else {
				m.Reactions[who] = w.Text
			}
			cp := m.Message
			changed = &cp
		}
		c.mu.Unlock()
		if changed != nil {
			c.emit(core.Event{Type: core.EvMessage, Message: changed})
		}
		return
	}
	ch := c.chats[w.ChatID]
	if ch == nil {
		ch = &core.Chat{Service: core.IMessage, ID: w.ChatID, Name: firstOf(w.From.Phone, w.From.Email, w.From.ID), With: w.From}
		c.chats[w.ChatID] = ch
	}
	if w.Time.After(ch.Last) {
		ch.Last = w.Time
	}
	// a reply's quote, from what is here
	if w.Reply != nil {
		for _, o := range c.messages[w.ChatID] {
			if o.ID == w.Reply.ID {
				w.Reply.Text = firstOf(o.Text, string(o.Kind))
				w.Reply.From = firstOf(o.From.Name, o.From.Phone, o.From.Email)
				if o.FromMe {
					w.Reply.From = "You"
				}
			}
		}
	}
	list := c.messages[w.ChatID]
	isNew := true
	for i := range list {
		if list[i].ID == w.ID {
			if list[i].Media != nil && w.Media != nil {
				w.Media.Local = list[i].Media.Local
			}
			if list[i].Reactions != nil {
				w.Reactions = list[i].Reactions
			}
			list[i] = w
			isNew = false
			break
		}
	}
	if isNew {
		i := sort.Search(len(list), func(i int) bool { return list[i].Row > w.Row })
		list = append(list, Wire{})
		copy(list[i+1:], list[i:])
		list[i] = w
		if live && w.Unread {
			ch.Unread++
		}
	}
	c.messages[w.ChatID] = list
	m := w.Message
	c.mu.Unlock()
	c.emit(core.Event{Type: core.EvMessage, Message: &m, New: live && isNew && time.Since(m.Time) < 5*time.Minute})
}

func firstOf(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return ""
}

// --- reading ---------------------------------------------------------------------

func (c *Connector) Chats() []core.Chat {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]core.Chat, 0, len(c.chats))
	for _, ch := range c.chats {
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
	for i, w := range list {
		out[i] = w.Message
	}
	return out
}

func (c *Connector) Handles() []core.Handle {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []core.Handle
	for _, ch := range c.chats {
		if !ch.Group {
			out = append(out, ch.With)
		}
	}
	return out
}

func (c *Connector) Older(ctx context.Context, chatID string) error {
	c.mu.Lock()
	var before int64
	if l := c.messages[chatID]; len(l) > 0 {
		before = l[0].Row
	}
	c.mu.Unlock()
	return c.history(ctx, chatID, before, 50)
}

// MarkRead marks it read here only: Messages cannot be told from outside.
func (c *Connector) MarkRead(ctx context.Context, chatID string) error {
	c.mu.Lock()
	for i := range c.messages[chatID] {
		c.messages[chatID][i].Unread = false
	}
	if ch := c.chats[chatID]; ch != nil {
		ch.Unread = 0
	}
	c.dirty = true
	c.mu.Unlock()
	c.emit(core.Event{Type: core.EvChats})
	return nil
}

func (c *Connector) Send(ctx context.Context, chatID string, out core.Outgoing) (core.Message, error) {
	if c.URL == "" {
		return core.Message{}, errors.New("iMessage is not linked: msgtui login imessage")
	}
	req := sendRequest{Chat: chatID, Text: out.Text}
	var body io.Reader
	if out.Kind != "" && out.Kind != core.Text {
		data, err := os.ReadFile(out.Path)
		if err != nil {
			return core.Message{}, err
		}
		req.Name = filepath.Base(out.Path)
		body = bytes.NewReader(data)
	}
	q, _ := json.Marshal(req)
	hr, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL+"/v1/send?"+url.Values{"q": {string(q)}}.Encode(), body)
	if err != nil {
		return core.Message{}, err
	}
	hr.Header.Set("Authorization", "Bearer "+c.Token)
	resp, err := c.http.Do(hr)
	if err != nil {
		return core.Message{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 2000))
		return core.Message{}, errors.New(strings.TrimSpace(string(b)))
	}
	if req.Name != "" && out.Text != "" {
		// the caption goes as its own message, as Messages does
		_, _ = c.Send(ctx, chatID, core.Outgoing{Text: out.Text})
	}
	// it comes back from the Mac as a new message, with its own id
	return core.Message{Service: core.IMessage, ChatID: chatID, FromMe: true, Time: time.Now(), Kind: out.Kind, Text: out.Text, Status: core.Pending}, nil
}

func (c *Connector) Download(ctx context.Context, m core.Message, dir string) (string, error) {
	c.mu.Lock()
	var w *Wire
	for i := range c.messages[m.ChatID] {
		if c.messages[m.ChatID][i].ID == m.ID {
			w = &c.messages[m.ChatID][i]
		}
	}
	var att int64
	var local, name, mt string
	if w != nil && w.Media != nil {
		att, local, name, mt = w.Attach, w.Media.Local, w.Media.Name, w.Media.Mime
	}
	c.mu.Unlock()
	if local != "" {
		if _, err := os.Stat(local); err == nil {
			return local, nil
		}
	}
	if att == 0 {
		return "", errors.New("this message has nothing to download")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.URL+"/v1/attachment?id="+fmt.Sprint(att), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	resp, err := (&http.Client{Timeout: 10 * time.Minute}).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("the Mac could not give the file (%s)", resp.Status)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if name == "" {
		ext := ".bin"
		if exts, _ := mime.ExtensionsByType(mt); len(exts) > 0 {
			ext = exts[0]
		}
		name = "iMessage " + m.Time.Local().Format("2006-01-02 15.04.05") + ext
	}
	path := filepath.Join(dir, filepath.Base(name))
	f, err := os.Create(path)
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(f, resp.Body); err != nil {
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
