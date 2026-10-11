// Package signal is msgtui's Signal: signal-cli (linked as a device of the
// phone's Signal) runs here as a daemon that msgtui starts, asks over
// JSON-RPC and follows by its event stream. Signal keeps no history on a
// server: what msgtui has is what came since linking, kept in a file.
package signal

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"gitlab.com/koushamad/msgtui/core"
	"gitlab.com/koushamad/tuikit/fsx"
)

const keepPerChat = 500

type Connector struct {
	URL       string // the daemon: http://127.0.0.1:7644
	Account   string // the linked number
	storePath string
	http      *http.Client

	mu       sync.Mutex
	chats    map[string]*core.Chat
	messages map[string][]core.Message
	names    map[string]string // number or uuid -> name
	files    map[string]string // message id -> attachment id
	state    core.State
	events   chan<- core.Event
	dirty    bool
	rpcID    int
	self     string // our own number, from the Mac
}

// Daemon is where msgtui runs signal-cli's daemon.
const Daemon = "127.0.0.1:7644"

// New is Signal for the linked account (empty: not linked).
func New(dir, account string) *Connector {
	return &Connector{URL: "http://" + Daemon, Account: account, self: account, storePath: filepath.Join(dir, "signal.json"),
		http: &http.Client{Timeout: 2 * time.Minute}, chats: map[string]*core.Chat{}, messages: map[string][]core.Message{},
		names: map[string]string{}, files: map[string]string{}}
}

func (c *Connector) Service() core.Service { return core.Signal }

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
		ev <- core.Event{Type: core.EvStatus, Service: core.Signal, State: st}
	}
}

func (c *Connector) emit(e core.Event) {
	c.mu.Lock()
	ev := c.events
	c.mu.Unlock()
	if ev != nil {
		e.Service = core.Signal
		ev <- e
	}
}

// --- saved -----------------------------------------------------------------------

type storeFile struct {
	Chats    map[string]core.Chat      `json:"chats"`
	Messages map[string][]core.Message `json:"messages"`
	Names    map[string]string         `json:"names"`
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
	for k, v := range f.Chats {
		v := v
		c.chats[k] = &v
	}
	for k, v := range f.Messages {
		c.messages[k] = v
	}
	for k, v := range f.Names {
		c.names[k] = v
	}
	for k, v := range f.Files {
		c.files[k] = v
	}
	return nil
}

func (c *Connector) Save() error {
	c.mu.Lock()
	if !c.dirty {
		c.mu.Unlock()
		return nil
	}
	f := storeFile{Chats: map[string]core.Chat{}, Messages: map[string][]core.Message{}, Names: c.names, Files: c.files}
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

// --- the bridge ------------------------------------------------------------------

func (c *Connector) request(ctx context.Context, method, path string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.URL+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	return c.http.Do(req)
}

// rpc calls signal-cli.
func (c *Connector) rpc(ctx context.Context, method string, params any, out any) error {
	c.mu.Lock()
	c.rpcID++
	id := c.rpcID
	c.mu.Unlock()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method, "params": params, "id": id})
	resp, err := c.request(ctx, http.MethodPost, "/api/v1/rpc", bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 2000))
		return errors.New(strings.TrimSpace(string(b)))
	}
	var r struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return err
	}
	if r.Error != nil {
		return errors.New("Signal: " + r.Error.Message)
	}
	if out != nil && len(r.Result) > 0 {
		return json.Unmarshal(r.Result, out)
	}
	return nil
}

// --- following -------------------------------------------------------------------

func (c *Connector) Start(ctx context.Context, events chan<- core.Event) error {
	c.mu.Lock()
	c.events = events
	c.mu.Unlock()
	if err := c.Load(); err != nil {
		os.Rename(c.storePath, c.storePath+".bad")
	}
	if c.Account == "" {
		c.setState(core.State{Text: "not linked: msgtui login signal"})
		<-ctx.Done()
		return nil
	}
	go c.saveLoop(ctx)
	go c.runDaemon(ctx)
	backoff := time.Second
	for ctx.Err() == nil {
		resp, err := c.request(ctx, http.MethodGet, "/api/v1/check", nil)
		if err == nil {
			resp.Body.Close()
			c.loadNames(ctx)
			c.setState(core.State{Connected: true, Text: "connected"})
			backoff = time.Second
			err = c.follow(ctx)
		}
		if ctx.Err() != nil {
			break
		}
		if err != nil && backoff > 8*time.Second {
			c.setState(core.State{Text: "signal-cli is not running", Err: err.Error()})
		}
		select {
		case <-ctx.Done():
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, time.Minute)
	}
	return c.Save()
}

// CLI finds signal-cli.
func CLI() string {
	if p, err := exec.LookPath("signal-cli"); err == nil {
		return p
	}
	for _, p := range []string{"/usr/bin/signal-cli", "/opt/homebrew/bin/signal-cli", "/usr/local/bin/signal-cli"} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

// runDaemon keeps signal-cli's daemon running while ctx lasts (unless one
// answers already).
func (c *Connector) runDaemon(ctx context.Context) {
	bin := CLI()
	if bin == "" {
		c.setState(core.State{Text: "signal-cli is not installed", Err: "install it (Arch: yay -S signal-cli; macOS: brew install signal-cli)"})
		return
	}
	for ctx.Err() == nil {
		if resp, err := c.request(ctx, http.MethodGet, "/api/v1/check", nil); err == nil {
			resp.Body.Close()
			select { // another daemon answers: look again later
			case <-ctx.Done():
				return
			case <-time.After(time.Minute):
			}
			continue
		}
		cmd := exec.CommandContext(ctx, bin, "-a", c.Account, "daemon", "--http", Daemon, "--send-read-receipts")
		out, _ := cmd.CombinedOutput()
		if ctx.Err() != nil {
			return
		}
		c.setState(core.State{Text: "signal-cli stopped", Err: lastLine(string(out))})
		select {
		case <-ctx.Done():
			return
		case <-time.After(10 * time.Second):
		}
	}
}

func lastLine(s string) string {
	l := strings.Split(strings.TrimSpace(s), "\n")
	return l[len(l)-1]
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

func (c *Connector) loadNames(ctx context.Context) {
	var contacts []struct {
		Number, UUID, Name string
		Profile            struct{ GivenName, FamilyName string }
	}
	if c.rpc(ctx, "listContacts", map[string]any{}, &contacts) == nil {
		c.mu.Lock()
		for _, ct := range contacts {
			name := firstOf(ct.Name, strings.TrimSpace(ct.Profile.GivenName+" "+ct.Profile.FamilyName))
			if name == "" {
				continue
			}
			if ct.Number != "" {
				c.names[ct.Number] = name
			}
			if ct.UUID != "" {
				c.names[ct.UUID] = name
			}
			// a linked device gets no history: the contacts make the
			// chats, so a person shows they are on Signal too
			if ct.Number != "" {
				ch := c.chat(ct.Number)
				ch.Name, ch.With.Name = name, name
			}
		}
		c.dirty = true
		c.mu.Unlock()
	}
	var groups []struct{ ID, Name string }
	if c.rpc(ctx, "listGroups", map[string]any{}, &groups) == nil {
		c.mu.Lock()
		for _, g := range groups {
			ch := c.chat("group:" + g.ID)
			ch.Group, ch.Name = true, firstOf(g.Name, "Signal group")
		}
		c.mu.Unlock()
	}
	c.emit(core.Event{Type: core.EvChats})
}

// follow reads the event stream until it ends.
func (c *Connector) follow(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.URL+"/api/v1/events", nil)
	if err != nil {
		return err
	}
	resp, err := (&http.Client{}).Do(req) // no timeout: a stream
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 2000))
		return errors.New(strings.TrimSpace(string(b)))
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 8<<20)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		c.event([]byte(strings.TrimSpace(strings.TrimPrefix(line, "data:"))))
	}
	return sc.Err()
}

type attachment struct {
	ContentType string `json:"contentType"`
	Filename    string `json:"filename"`
	ID          string `json:"id"`
	Size        int64  `json:"size"`
}

type dataMessage struct {
	Timestamp   int64        `json:"timestamp"`
	Message     string       `json:"message"`
	Attachments []attachment `json:"attachments"`
	GroupInfo   *struct {
		GroupID string `json:"groupId"`
	} `json:"groupInfo"`
	Quote *struct {
		ID           int64  `json:"id"`
		Author       string `json:"author"`
		AuthorNumber string `json:"authorNumber"`
		Text         string `json:"text"`
	} `json:"quote"`
	Reaction *struct {
		Emoji               string `json:"emoji"`
		TargetAuthor        string `json:"targetAuthor"`
		TargetAuthorNumber  string `json:"targetAuthorNumber"`
		TargetSentTimestamp int64  `json:"targetSentTimestamp"`
		IsRemove            bool   `json:"isRemove"`
	} `json:"reaction"`
	RemoteDelete *struct {
		Timestamp int64 `json:"timestamp"`
	} `json:"remoteDelete"`
}

type envelope struct {
	Source       string       `json:"source"`
	SourceNumber string       `json:"sourceNumber"`
	SourceUUID   string       `json:"sourceUuid"`
	SourceName   string       `json:"sourceName"`
	Timestamp    int64        `json:"timestamp"`
	DataMessage  *dataMessage `json:"dataMessage"`
	SyncMessage  *struct {
		SentMessage *struct {
			dataMessage
			Destination       string `json:"destination"`
			DestinationNumber string `json:"destinationNumber"`
		} `json:"sentMessage"`
	} `json:"syncMessage"`
	ReceiptMessage *struct {
		IsDelivery bool    `json:"isDelivery"`
		IsRead     bool    `json:"isRead"`
		Timestamps []int64 `json:"timestamps"`
	} `json:"receiptMessage"`
}

// event takes in one event from signal-cli.
func (c *Connector) event(raw []byte) {
	var wrap struct {
		Envelope *envelope `json:"envelope"`
		Params   *struct {
			Envelope *envelope `json:"envelope"`
		} `json:"params"`
	}
	if json.Unmarshal(raw, &wrap) != nil {
		return
	}
	env := wrap.Envelope
	if env == nil && wrap.Params != nil {
		env = wrap.Params.Envelope
	}
	if env == nil {
		return
	}
	from := firstOf(env.SourceNumber, env.Source, env.SourceUUID)
	if env.SourceName != "" {
		c.mu.Lock()
		if c.names[from] == "" {
			c.names[from] = env.SourceName
			c.dirty = true
		}
		c.mu.Unlock()
	}
	switch {
	case env.DataMessage != nil:
		chat := from
		if env.DataMessage.GroupInfo != nil {
			chat = "group:" + env.DataMessage.GroupInfo.GroupID
		}
		c.data(chat, from, false, *env.DataMessage, true)
	case env.SyncMessage != nil && env.SyncMessage.SentMessage != nil:
		s := env.SyncMessage.SentMessage
		chat := firstOf(s.DestinationNumber, s.Destination)
		if s.GroupInfo != nil {
			chat = "group:" + s.GroupInfo.GroupID
		}
		if chat != "" {
			c.data(chat, "me", true, s.dataMessage, true)
		}
	case env.ReceiptMessage != nil:
		st := core.Delivered
		if env.ReceiptMessage.IsRead {
			st = core.Read
		}
		c.receipt(env.ReceiptMessage.Timestamps, st)
	}
}

func msgID(author string, ts int64) string { return author + ":" + strconv.FormatInt(ts, 10) }

// data takes in a message (or a reaction, or a deletion).
func (c *Connector) data(chatID, from string, mine bool, d dataMessage, live bool) {
	if d.Reaction != nil {
		target := msgID(firstOf(d.Reaction.TargetAuthorNumber, d.Reaction.TargetAuthor), d.Reaction.TargetSentTimestamp)
		c.change(chatID, func(m *core.Message) bool {
			if m.ID != target && !(m.FromMe && strings.HasSuffix(m.ID, ":"+strconv.FormatInt(d.Reaction.TargetSentTimestamp, 10))) {
				return false
			}
			if m.Reactions == nil {
				m.Reactions = map[string]string{}
			}
			if d.Reaction.IsRemove {
				delete(m.Reactions, from)
			} else {
				m.Reactions[from] = d.Reaction.Emoji
			}
			return true
		})
		return
	}
	if d.RemoteDelete != nil {
		c.change(chatID, func(m *core.Message) bool {
			if !strings.HasSuffix(m.ID, ":"+strconv.FormatInt(d.RemoteDelete.Timestamp, 10)) {
				return false
			}
			m.Deleted, m.Text, m.Media = true, "", nil
			return true
		})
		return
	}
	if d.Message == "" && len(d.Attachments) == 0 {
		return
	}
	c.mu.Lock()
	name := c.names[from]
	c.mu.Unlock()
	author := from
	if mine {
		author = "me"
	}
	m := core.Message{Service: core.Signal, ChatID: chatID, ID: msgID(author, d.Timestamp), FromMe: mine,
		Time: time.UnixMilli(d.Timestamp), Kind: core.Text, Text: d.Message, Unread: !mine && live, Status: core.Sent}
	if !mine {
		m.From = core.Handle{Service: core.Signal, ID: from, Name: name}
		if strings.HasPrefix(from, "+") {
			m.From.Phone = from
		}
	}
	if q := d.Quote; q != nil {
		m.Reply = &core.Quote{ID: msgID(firstOf(q.AuthorNumber, q.Author), q.ID), Text: q.Text}
		c.mu.Lock()
		m.Reply.From = c.names[firstOf(q.AuthorNumber, q.Author)]
		c.mu.Unlock()
	}
	if len(d.Attachments) > 0 {
		a := d.Attachments[0]
		m.Media = &core.Media{Mime: a.ContentType, Name: a.Filename, Size: a.Size}
		switch {
		case strings.HasPrefix(a.ContentType, "image/"):
			m.Kind = core.Photo
		case strings.HasPrefix(a.ContentType, "video/"):
			m.Kind = core.Video
		case strings.HasPrefix(a.ContentType, "audio/"):
			m.Kind = core.Voice
			if a.Filename != "" {
				m.Kind = core.Audio
			}
		default:
			m.Kind = core.File
		}
		c.mu.Lock()
		c.files[m.ID] = a.ID
		c.mu.Unlock()
	}
	isNew := c.add(m)
	if isNew {
		c.emit(core.Event{Type: core.EvMessage, Message: &m, New: live && time.Since(m.Time) < 5*time.Minute})
	}
	c.emit(core.Event{Type: core.EvChats})
}

func (c *Connector) change(chatID string, f func(*core.Message) bool) {
	c.mu.Lock()
	var changed *core.Message
	for i := range c.messages[chatID] {
		if f(&c.messages[chatID][i]) {
			cp := c.messages[chatID][i]
			changed = &cp
			c.dirty = true
		}
	}
	c.mu.Unlock()
	if changed != nil {
		c.emit(core.Event{Type: core.EvMessage, Message: changed})
	}
}

func (c *Connector) receipt(stamps []int64, st core.Status) {
	set := map[string]bool{}
	for _, t := range stamps {
		set[msgID("me", t)] = true
	}
	c.mu.Lock()
	for _, list := range c.messages {
		for i := range list {
			if set[list[i].ID] && list[i].Status < st {
				list[i].Status = st
				c.dirty = true
			}
		}
	}
	c.mu.Unlock()
	c.emit(core.Event{Type: core.EvChats})
}

// chat is the chat with this id. mu held.
func (c *Connector) chat(id string) *core.Chat {
	ch := c.chats[id]
	if ch == nil {
		ch = &core.Chat{Service: core.Signal, ID: id, Group: strings.HasPrefix(id, "group:")}
		if !ch.Group {
			ch.Name = firstOf(c.names[id], id)
			ch.With = core.Handle{Service: core.Signal, ID: id, Name: c.names[id]}
			if strings.HasPrefix(id, "+") {
				ch.With.Phone = id
			}
		}
		c.chats[id] = ch
		c.dirty = true
	}
	return ch
}

func (c *Connector) add(m core.Message) bool {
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
			return false
		}
	}
	i := sort.Search(len(list), func(i int) bool { return list[i].Time.After(m.Time) })
	list = append(list, core.Message{})
	copy(list[i+1:], list[i:])
	list[i] = m
	c.messages[m.ChatID] = list
	if m.Unread {
		ch.Unread++
	}
	return true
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
	for id, n := range c.names {
		h := core.Handle{Service: core.Signal, ID: id, Name: n}
		if strings.HasPrefix(id, "+") {
			h.Phone = id
		}
		out = append(out, h)
	}
	return out
}

// Older: Signal keeps no history to ask for.
func (c *Connector) Older(context.Context, string) error {
	return errors.New("Signal keeps no history: msgtui has what came since linking")
}

func target(chatID string) map[string]any {
	if strings.HasPrefix(chatID, "group:") {
		return map[string]any{"groupId": strings.TrimPrefix(chatID, "group:")}
	}
	return map[string]any{"recipient": []string{chatID}}
}

func (c *Connector) Send(ctx context.Context, chatID string, out core.Outgoing) (core.Message, error) {
	p := target(chatID)
	p["message"] = out.Text
	if out.Kind != "" && out.Kind != core.Text {
		abs, err := filepath.Abs(out.Path)
		if err != nil {
			return core.Message{}, err
		}
		p["attachments"] = []string{abs}
	}
	if out.ReplyTo != "" {
		if i := strings.LastIndex(out.ReplyTo, ":"); i > 0 {
			if ts, err := strconv.ParseInt(out.ReplyTo[i+1:], 10, 64); err == nil {
				p["quoteTimestamp"] = ts
				author := out.ReplyTo[:i]
				if author == "me" {
					c.mu.Lock()
					author = c.self
					c.mu.Unlock()
				}
				p["quoteAuthor"] = author
			}
		}
	}
	var r struct {
		Timestamp int64 `json:"timestamp"`
	}
	if err := c.rpc(ctx, "send", p, &r); err != nil {
		return core.Message{}, err
	}
	m := core.Message{Service: core.Signal, ChatID: chatID, ID: msgID("me", r.Timestamp), FromMe: true,
		Time: time.UnixMilli(r.Timestamp), Kind: core.Text, Text: out.Text, Status: core.Sent}
	if out.Kind != "" && out.Kind != core.Text {
		m.Kind = out.Kind
		m.Media = &core.Media{Name: filepath.Base(out.Path), Local: out.Path}
	}
	c.add(m)
	return m, nil
}

func (c *Connector) Download(ctx context.Context, m core.Message, dir string) (string, error) {
	c.mu.Lock()
	id := c.files[m.ID]
	c.mu.Unlock()
	if m.Media != nil && m.Media.Local != "" {
		if _, err := os.Stat(m.Media.Local); err == nil {
			return m.Media.Local, nil
		}
	}
	if id == "" {
		return "", errors.New("this message has nothing to download")
	}
	home, _ := os.UserHomeDir()
	src := filepath.Join(home, ".local", "share", "signal-cli", "attachments", filepath.Base(id))
	if d := os.Getenv("SIGNAL_CLI_ATTACHMENTS"); d != "" {
		src = filepath.Join(d, filepath.Base(id))
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return "", fmt.Errorf("the attachment is not here (yet): %v", err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	name := id
	if m.Media != nil && m.Media.Name != "" {
		name = m.Media.Name
	}
	path := filepath.Join(dir, filepath.Base(name))
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return "", err
	}
	c.change(m.ChatID, func(x *core.Message) bool {
		if x.ID == m.ID && x.Media != nil {
			x.Media.Local = path
			return true
		}
		return false
	})
	return path, nil
}

func (c *Connector) MarkRead(ctx context.Context, chatID string) error {
	c.mu.Lock()
	byAuthor := map[string][]int64{}
	for i := range c.messages[chatID] {
		m := &c.messages[chatID][i]
		if m.Unread {
			m.Unread = false
			if j := strings.LastIndex(m.ID, ":"); j > 0 {
				ts, _ := strconv.ParseInt(m.ID[j+1:], 10, 64)
				byAuthor[m.ID[:j]] = append(byAuthor[m.ID[:j]], ts)
			}
		}
	}
	if ch := c.chats[chatID]; ch != nil {
		ch.Unread = 0
	}
	c.dirty = true
	c.mu.Unlock()
	c.emit(core.Event{Type: core.EvChats})
	for author, stamps := range byAuthor {
		_ = c.rpc(ctx, "sendReceipt", map[string]any{"recipient": author, "targetTimestamp": stamps, "type": "read"}, nil)
	}
	return nil
}

// React sets (or with "" removes) our reaction.
func (c *Connector) React(ctx context.Context, chatID, msgID, emoji string) error {
	i := strings.LastIndex(msgID, ":")
	if i < 0 {
		return errors.New("this message cannot be reacted to")
	}
	ts, err := strconv.ParseInt(msgID[i+1:], 10, 64)
	if err != nil {
		return err
	}
	author := msgID[:i]
	if author == "me" {
		c.mu.Lock()
		author = c.self
		c.mu.Unlock()
	}
	p := target(chatID)
	p["emoji"], p["targetAuthor"], p["targetTimestamp"] = emoji, author, ts
	if emoji == "" {
		p["remove"] = true
	}
	return c.rpc(ctx, "sendReaction", p, nil)
}

func firstOf(s ...string) string {
	for _, x := range s {
		if strings.TrimSpace(x) != "" {
			return x
		}
	}
	return ""
}
