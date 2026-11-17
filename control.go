package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gitlab.com/koushamad/msgtui/core"
	"gitlab.com/koushamad/msgtui/people"
	"gitlab.com/koushamad/tuikit/approve"
)

// The commands for scripts and assistants (susu): unread, chats, read,
// send, people. They ask the running msgtui (the window or msgtui serve)
// through a socket only you can open; reading works without it too, from
// what was saved. Reading never marks anything read.

type request struct {
	Cmd   string `json:"cmd"`
	Chat  string `json:"chat,omitempty"`
	Text  string `json:"text,omitempty"`
	Path  string `json:"path,omitempty"`
	Kind  string `json:"kind,omitempty"`
	Via   string `json:"via,omitempty"`
	Query string `json:"query,omitempty"`
	N     int    `json:"n,omitempty"`
	All   bool   `json:"all,omitempty"` // hidden and ignored too (for the person, never for assistants)
	Ref   string `json:"ref,omitempty"` // one message: "service:id", as its notify event names it
}

type response struct {
	Threads []threadOut    `json:"threads,omitempty"`
	Message *messageDetail `json:"message,omitempty"` // message
	Path    string         `json:"path,omitempty"`    // media: the downloaded file
	Error   string         `json:"error,omitempty"`
}

// messageDetail is one message with what it carries (message REF): its
// media, described, and the small picture the service sent along. The
// media itself is downloaded only by media REF.
type messageDetail struct {
	messageOut
	Chat    string     `json:"chat"`
	Where   string     `json:"where,omitempty"` // the conversation's name
	Mime    string     `json:"mime,omitempty"`
	Name    string     `json:"name,omitempty"`
	Size    int64      `json:"size,omitempty"`
	Seconds float64    `json:"seconds,omitempty"`
	Width   int        `json:"width,omitempty"`
	Height  int        `json:"height,omitempty"`
	Thumb   []byte     `json:"thumb,omitempty"` // a small JPEG
	Local   string     `json:"local,omitempty"` // the file, when it is downloaded already
	Link    *core.Link `json:"link,omitempty"`  // the preview the service sent with a link
}

type threadOut struct {
	Key       string       `json:"key"`
	Name      string       `json:"name"`
	Group     bool         `json:"group,omitempty"`
	Kind      string       `json:"kind,omitempty"`      // person, group or channel
	Muted     bool         `json:"muted,omitempty"`     // muted on its service
	Favourite bool         `json:"favourite,omitempty"` // in the Favourites tab
	Avatar    string       `json:"avatar,omitempty"`    // the picture file, when it is on disk already
	Services  []string     `json:"services"`
	Unread    int          `json:"unread"`
	Last      time.Time    `json:"last"`
	Messages  []messageOut `json:"messages,omitempty"`
}

type messageOut struct {
	ID      string    `json:"id"`
	Service string    `json:"service"`
	From    string    `json:"from"`
	FromMe  bool      `json:"from_me,omitempty"`
	Time    time.Time `json:"time"`
	Kind    string    `json:"kind"`
	Text    string    `json:"text,omitempty"`
	Media   string    `json:"media,omitempty"`
	Unread  bool      `json:"unread,omitempty"`
	// What the core knows about the message besides its text, so a list
	// can show it without asking for the message again. No bytes.
	FileName string `json:"file_name,omitempty"` // the file's name, when it has one
	FileSize int64  `json:"file_size,omitempty"` // in bytes
	ReplyTo  string `json:"reply_to,omitempty"`  // the id of the message it answers
	Edited   bool   `json:"edited,omitempty"`
	Deleted  bool   `json:"deleted,omitempty"`
}

func controlSocket() string {
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if dir == "" {
		dir = os.TempDir()
	}
	return filepath.Join(dir, "msgtui", "control.sock")
}

func startControl(h *Hub) {
	path := controlSocket()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	_ = os.Chmod(filepath.Dir(path), 0o700)
	if c, err := net.DialTimeout("unix", path, 300*time.Millisecond); err == nil {
		c.Close()
		return
	}
	os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return
	}
	_ = os.Chmod(path, 0o600)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go serveConn(h, conn)
		}
	}()
}

func serveConn(h *Hub, conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Minute))
	var req request
	if err := json.NewDecoder(bufio.NewReader(conn)).Decode(&req); err != nil {
		return
	}
	if req.All {
		// hidden and ignored chats are the person's: never for an assistant
		if pid := peerPID(conn); pid <= 0 || approve.FromAgent(pid) {
			_ = json.NewEncoder(conn).Encode(response{Error: "hidden and ignored chats are not shown to an assistant"})
			return
		}
	}
	if req.Cmd == "media" {
		// media is downloaded only when the person asks (a click in susu's
		// window or here), never by an assistant
		if pid := peerPID(conn); pid <= 0 || approve.FromAgent(pid) {
			_ = json.NewEncoder(conn).Encode(response{Error: errAgentMedia.Error()})
			return
		}
	}
	if req.Cmd == "send" || req.Cmd == "reply" {
		// a send for a Claude Code agent (susu's, or any) needs Kousha's
		// yes for that recipient and that exact text, given in susu's
		// window; the window and Kousha's own shell send freely
		if pid := peerPID(conn); pid <= 0 || approve.FromAgent(pid) {
			text := req.Text
			if text == "" {
				text = req.Path
			}
			// A reply names one message, and the conversation and the
			// service come from that message rather than from the
			// caller. So the yes is sought for the reference: there is
			// no name for the caller to get wrong, and no service for
			// it to have to supply.
			if req.Cmd == "reply" {
				if !approve.TakeOn(req.Ref, "reply", text) {
					_ = json.NewEncoder(conn).Encode(response{Error: "not sent: Kousha has not said yes to this reply to " + req.Ref +
						` (susu askme --yesno "Reply to REF: TEXT?")`})
					return
				}
			} else {
				if strings.TrimSpace(req.Via) == "" {
					// a yes is for one service: an assistant names it
					_ = json.NewEncoder(conn).Encode(response{Error: "not sent: an assistant names the service (--via whatsapp|telegram|signal|slack)"})
					return
				}
				if !approve.TakeOn(req.Chat, req.Via, text) {
					_ = json.NewEncoder(conn).Encode(response{Error: "not sent: Kousha has not said yes to this text for " + req.Chat + " on " + req.Via +
						` (susu askme --yesno "Send to NAME on SERVICE: TEXT?")`})
					return
				}
			}
		}
	}
	if (req.Cmd == "ignore" || req.Cmd == "unignore") && req.Chat != "" {
		// what is ignored is never given to susu: an agent changes that
		// list only with Kousha's yes to that chat
		if pid := peerPID(conn); pid <= 0 || approve.FromAgent(pid) {
			act := ignoreAction(req)
			if !approve.TakeAction(act) {
				_ = json.NewEncoder(conn).Encode(response{Error: fmt.Sprintf("not done: Kousha has not said yes to this (susu askme --yesno %q)", act.Question())})
				return
			}
		}
	}
	resp := answer(h, req)
	_ = json.NewEncoder(conn).Encode(resp)
}

// ignoreAction is the change Kousha is asked to say yes to.
func ignoreAction(req request) approve.Action {
	return approve.IgnoreAction(req.Cmd, req.Chat, req.Via)
}

// peerPID is the process on the other end of the socket (0 when unknown).
func peerPID(conn net.Conn) int {
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return 0
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return 0
	}
	pid := 0
	_ = raw.Control(func(fd uintptr) {
		pid = peerPIDOf(int(fd))
	})
	return pid
}

// answer does a request with the hub.
func answer(h *Hub, req request) response {
	describe := newDescriber().of
	var threads []people.Thread
	for _, t := range h.Threads() {
		if req.All || !private(t.Key) {
			threads = append(threads, t)
		}
	}
	switch req.Cmd {
	case "ignore", "unignore":
		return setIgnored(h, req.Chat, req.Via, req.Cmd == "ignore")
	case "ignorelist":
		return ignoredList(h)
	case "unread":
		var out []threadOut
		for _, t := range threads {
			if t.Unread == 0 || t.Muted {
				continue
			}
			to := describe(t)
			msgs := h.Messages(t)
			for _, m := range msgs {
				if m.Unread {
					to.Messages = append(to.Messages, messageOf(m))
				}
			}
			if len(to.Messages) > 10 {
				to.Messages = to.Messages[len(to.Messages)-10:]
			}
			out = append(out, to)
		}
		return response{Threads: out}
	case "chats":
		var out []threadOut
		q := strings.ToLower(req.Query)
		for _, t := range threads {
			if q != "" && !strings.Contains(strings.ToLower(t.Title), q) {
				continue
			}
			out = append(out, describe(t))
			if req.N > 0 && len(out) >= req.N {
				break
			}
		}
		return response{Threads: out}
	case "read":
		t, err := findThread(threads, req.Chat)
		if err != nil {
			return response{Error: err.Error()}
		}
		to := describe(t)
		msgs := h.Messages(t)
		n := req.N
		if n <= 0 {
			n = 20
		}
		if len(msgs) > n {
			msgs = msgs[len(msgs)-n:]
		}
		for _, m := range msgs {
			to.Messages = append(to.Messages, messageOf(m))
		}
		return response{Threads: []threadOut{to}}
	case "send":
		t, err := findThread(threads, req.Chat)
		if err != nil {
			return response{Error: err.Error()}
		}
		if len(t.Chats) == 0 {
			return response{Error: "no way to reach " + t.Title}
		}
		chat := t.Chats[0]
		if req.Via != "" {
			found := false
			for _, c := range t.Chats {
				if strings.EqualFold(string(c.Service), req.Via) {
					chat, found = c, true
				}
			}
			if !found {
				return response{Error: t.Title + " is not on " + req.Via}
			}
		}
		out := core.Outgoing{Text: req.Text, Kind: core.Text}
		if req.Path != "" {
			out = core.Outgoing{Text: req.Text, Kind: core.Kind(req.Kind), Path: req.Path}
			if out.Kind == "" {
				out.Kind = kindOfFile(req.Path)
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		m, err := h.Send(ctx, chat, out)
		if err != nil {
			return response{Error: err.Error()}
		}
		to := describe(t)
		to.Messages = []messageOut{messageOf(m)}
		return response{Threads: []threadOut{to}}
	case "reply":
		// Answering one message, named as its notify event named it
		// ("service:id"). The conversation and the service come from
		// the message itself, so there is no name to match and nothing
		// to guess: the reply can only go where the message came from.
		//
		// `send` takes a name, and a name is a looser thing — it can
		// match more than one conversation, and it cannot be derived
		// from a notification at all. An assistant answering something
		// it was told about must not have to turn a message into a
		// name and hope.
		t, m, err := findMessage(h, threads, req.Ref)
		if err != nil {
			return response{Error: err.Error()}
		}
		if strings.TrimSpace(req.Text) == "" && req.Path == "" {
			return response{Error: "nothing to say: msgtui reply REF TEXT"}
		}
		chat := core.Chat{Service: m.Service, ID: m.ChatID}
		out := core.Outgoing{Text: req.Text, Kind: core.Text}
		if req.Path != "" {
			out = core.Outgoing{Text: req.Text, Kind: core.Kind(req.Kind), Path: req.Path}
			if out.Kind == "" {
				out.Kind = kindOfFile(req.Path)
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		sent, err := h.Send(ctx, chat, out)
		if err != nil {
			return response{Error: err.Error()}
		}
		to := describe(t)
		to.Messages = []messageOut{messageOf(sent)}
		return response{Threads: []threadOut{to}}
	case "message", "media":
		t, m, err := findMessage(h, threads, req.Ref)
		if err != nil {
			return response{Error: err.Error()}
		}
		if req.Cmd == "message" {
			return response{Message: detailOf(t, m)}
		}
		if m.Media == nil {
			return response{Error: "that message carries no media"}
		}
		if m.Media.Local != "" {
			if _, err := os.Stat(m.Media.Local); err == nil {
				return response{Path: m.Media.Local}
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		path, err := h.Download(ctx, m)
		if err != nil {
			return response{Error: err.Error()}
		}
		return response{Path: path}
	}
	return response{Error: "unknown request " + req.Cmd}
}

var errAgentMedia = errors.New("media is downloaded only when Kousha asks, never by an assistant")

// findMessage finds a message by "service:id" in the conversations given
// (hidden and ignored ones are not among them for an assistant).
func findMessage(h *Hub, threads []people.Thread, ref string) (people.Thread, core.Message, error) {
	svc, id, ok := strings.Cut(ref, ":")
	if !ok || svc == "" || id == "" {
		return people.Thread{}, core.Message{}, fmt.Errorf("a message is service:id, not %q", ref)
	}
	for _, t := range threads {
		for _, ch := range t.Chats {
			if !strings.EqualFold(string(ch.Service), svc) {
				continue
			}
			c := h.connFor(ch.Service, ch.ID)
			if c == nil {
				continue
			}
			for _, m := range c.Messages(ch.ID) {
				if m.ID == id {
					return t, m, nil
				}
			}
		}
	}
	return people.Thread{}, core.Message{}, fmt.Errorf("no message %s", ref)
}

func detailOf(t people.Thread, m core.Message) *messageDetail {
	d := &messageDetail{messageOut: messageOf(m), Chat: string(m.Service) + ":" + m.ChatID, Where: t.Title}
	if md := m.Media; md != nil {
		d.Mime, d.Name, d.Size, d.Seconds = md.Mime, md.Name, md.Size, md.Duration.Seconds()
		d.Width, d.Height, d.Thumb, d.Local = md.Width, md.Height, core.StrippedJPEG(md.Thumb), md.Local
	}
	if l := m.Link; l != nil {
		c := *l
		c.Thumb = core.StrippedJPEG(l.Thumb)
		d.Link = &c
	}
	return d
}

// describer makes the answer's view of a thread. It reads the Favourites
// list once, so a list of many threads reads the file once.
type describer struct{ favs favourites }

func newDescriber() describer {
	f, _ := loadFavs() // a list that cannot be read stars nothing
	return describer{favs: f}
}

// threadKind is person, group or channel, as chat_kind says it for an event.
func threadKind(t people.Thread) string {
	switch {
	case t.Person != nil:
		return chatPerson
	case t.Channel:
		return chatChannel
	}
	return chatGroup
}

// avatarOnDisk is the picture file of a thread when it is there already.
// It never asks a service for one: a caller that is an assistant must not
// start downloads, and the window and msgtui serve fetch pictures for the
// person on their own.
func avatarOnDisk(t people.Thread) string {
	for _, ch := range t.Chats {
		path := core.AvatarPath(avatarDir(), ch.Service, ch.ID)
		if st, err := os.Stat(path); err == nil && st.Size() > 0 {
			return path
		}
	}
	return ""
}

func (d describer) of(t people.Thread) threadOut {
	var svc []string
	for _, s := range t.Services() {
		svc = append(svc, string(s))
	}
	return threadOut{Key: t.Key, Name: t.Title, Group: t.Group(), Kind: threadKind(t), Muted: t.Muted,
		Favourite: d.favs.has(t.Key), Avatar: avatarOnDisk(t), Services: svc, Unread: t.Unread, Last: t.Last}
}

func describe(t people.Thread) threadOut { return newDescriber().of(t) }

func messageOf(m core.Message) messageOut {
	from := firstOf(m.From.Name, m.From.Phone, m.From.ID)
	if m.FromMe {
		from = "me"
	}
	out := messageOut{ID: m.ID, Service: string(m.Service), From: from, FromMe: m.FromMe, Time: m.Time,
		Kind: string(m.Kind), Text: m.Text, Media: mediaLabel(m), Unread: m.Unread,
		Edited: m.Edited, Deleted: m.Deleted}
	if m.Media != nil {
		out.FileName, out.FileSize = m.Media.Name, m.Media.Size
	}
	if m.Reply != nil {
		out.ReplyTo = m.Reply.ID
	}
	return out
}

// setIgnored puts a conversation on the ignore list, or takes it off
// (the list the window's key edits; the file is shared with it).
// service, when given, narrows the choice to conversations on that service.
func setIgnored(h *Hub, ref, service string, on bool) response {
	threads := h.Threads()
	if service != "" {
		var onSvc []people.Thread
		for _, t := range threads {
			for _, s := range t.Services() {
				if strings.EqualFold(string(s), service) {
					onSvc = append(onSvc, t)
					break
				}
			}
		}
		if len(onSvc) == 0 {
			return response{Error: "no conversation on " + service}
		}
		threads = onSvc
	}
	t, err := findThread(threads, ref)
	if err != nil {
		return response{Error: err.Error()}
	}
	hidden, ignored := loadLists()
	i := copySet(ignored)
	if on {
		i[t.Key] = true
	} else {
		delete(i, t.Key)
	}
	if err := saveLists(copySet(hidden), i); err != nil {
		return response{Error: err.Error()}
	}
	return response{Threads: []threadOut{describe(t)}}
}

// ignoredList is the ignore list by name, as the window's ignored tab
// shows it; a key whose conversation is not loaded shows as its key.
func ignoredList(h *Hub) response {
	_, ignored := loadLists()
	byKey := map[string]people.Thread{}
	for _, t := range h.Threads() {
		byKey[t.Key] = t
	}
	out := []threadOut{}
	for k := range ignored {
		if t, ok := byKey[k]; ok {
			out = append(out, describe(t))
		} else {
			out = append(out, threadOut{Key: k, Name: k, Services: []string{}})
		}
	}
	sort.Slice(out, func(a, b int) bool { return strings.ToLower(out[a].Name) < strings.ToLower(out[b].Name) })
	return response{Threads: out}
}

// findThread: by key, exact name, or the one name that contains it.
func findThread(threads []people.Thread, ref string) (people.Thread, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return people.Thread{}, errors.New("which conversation? a name (msgtui chats lists them)")
	}
	// a key is unique, a name is not: the key wins, then a chat's id
	for _, t := range threads {
		if t.Key == ref {
			return t, nil
		}
	}
	for _, t := range threads {
		for _, c := range t.Chats {
			if c.ID == ref {
				return t, nil
			}
		}
	}
	var exact, partial []people.Thread
	for _, t := range threads {
		if strings.EqualFold(t.Title, ref) {
			exact = append(exact, t)
		} else if strings.Contains(strings.ToLower(t.Title), strings.ToLower(ref)) {
			partial = append(partial, t)
		}
	}
	if len(exact) == 0 {
		exact = partial
	}
	switch len(exact) {
	case 1:
		return exact[0], nil
	case 0:
		return people.Thread{}, fmt.Errorf("no conversation %q", ref)
	}
	var names []string
	for i, t := range exact {
		if i == 5 {
			names = append(names, "...")
			break
		}
		var svc []string
		for _, s := range t.Services() {
			svc = append(svc, string(s))
		}
		names = append(names, t.Title+" ("+strings.Join(svc, ",")+")")
	}
	return people.Thread{}, fmt.Errorf("%q could be %s; say which (--service SERVICE, or the exact name)", ref, strings.Join(names, ", "))
}

// ask sends a request to the running msgtui; without one, reading uses
// what was saved.
func ask(req request) (response, error) {
	conn, err := net.DialTimeout("unix", controlSocket(), time.Second)
	if err != nil {
		if req.Cmd == "send" {
			return response{}, errors.New("msgtui is not running: open it, or run msgtui serve")
		}
		cfg, err := loadConfig()
		if err != nil {
			return response{}, err
		}
		h := newHub(cfg)
		h.Load()
		return answer(h, req), nil
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Minute))
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return response{}, err
	}
	var resp response
	data, err := io.ReadAll(conn)
	if err != nil {
		return response{}, err
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return response{}, err
	}
	return resp, nil
}
