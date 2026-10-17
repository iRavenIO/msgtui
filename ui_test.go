package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"gitlab.com/koushamad/tuikit/ui"

	"gitlab.com/koushamad/msgtui/core"
	"gitlab.com/koushamad/msgtui/people"
	"gitlab.com/koushamad/tuikit/approve"
)

func TestMain(m *testing.M) {
	dir, _ := os.MkdirTemp("", "msgtui-test-")
	os.Setenv("HOME", dir)
	os.Setenv("XDG_DATA_HOME", dir+"/data")
	os.Setenv("XDG_CONFIG_HOME", dir+"/config")
	os.Setenv("XDG_RUNTIME_DIR", dir+"/run")
	// Claude Code runs the tests: as an agent the approvals would be read
	// from the real home; the tests keep them in their own folder
	approve.CallerIsAgent = func(int) bool { return false }
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// fake is a service for the tests.
type fake struct {
	svc       core.Service
	chats     []core.Chat
	msgs      map[string][]core.Message
	sent      []core.Outgoing
	read      []string
	reactedTo string
}

func (f *fake) Service() core.Service                                 { return f.svc }
func (f *fake) Start(ctx context.Context, ev chan<- core.Event) error { <-ctx.Done(); return nil }
func (f *fake) Chats() []core.Chat                                    { return f.chats }
func (f *fake) Messages(id string) []core.Message                     { return f.msgs[id] }
func (f *fake) Older(context.Context, string) error                   { return nil }
func (f *fake) Handles() []core.Handle                                { return nil }
func (f *fake) State() core.State                                     { return core.State{Connected: true} }
func (f *fake) Close() error                                          { return nil }
func (f *fake) MarkRead(_ context.Context, id string) error           { f.read = append(f.read, id); return nil }
func (f *fake) Send(_ context.Context, id string, out core.Outgoing) (core.Message, error) {
	f.sent = append(f.sent, out)
	m := core.Message{Service: f.svc, ChatID: id, ID: "s" + time.Now().String(), FromMe: true, Time: time.Now(), Kind: out.Kind, Text: out.Text, Status: core.Sent}
	f.msgs[id] = append(f.msgs[id], m)
	return m, nil
}
func (f *fake) Download(_ context.Context, m core.Message, dir string) (string, error) {
	os.MkdirAll(dir, 0o700)
	p := filepath.Join(dir, m.ID+".jpg")
	return p, os.WriteFile(p, []byte("jpeg"), 0o600)
}
func (f *fake) React(_ context.Context, chatID, msgID, emoji string) error {
	f.reactedTo = msgID + emoji
	return nil
}

var now = time.Date(2026, 10, 11, 12, 0, 0, 0, time.UTC)

func world(t *testing.T) (*model, *fake) {
	t.Helper()
	wa := &fake{svc: core.WhatsApp, msgs: map[string][]core.Message{}}
	sara := core.Handle{Service: core.WhatsApp, ID: "31612345678@s.whatsapp.net", Name: "Sara Ahmadi", Phone: "+31612345678"}
	wa.chats = []core.Chat{
		{Service: core.WhatsApp, ID: sara.ID, Name: "Sara Ahmadi", With: sara, Unread: 2, Last: now.Add(-time.Minute)},
		{Service: core.WhatsApp, ID: "fam@g.us", Name: "Family", Group: true, Last: now.Add(-time.Hour)},
	}
	wa.msgs[sara.ID] = []core.Message{
		{Service: core.WhatsApp, ChatID: sara.ID, ID: "m1", From: sara, Time: now.Add(-25 * time.Hour), Kind: core.Text, Text: "Hi! How are you?"},
		{Service: core.WhatsApp, ChatID: sara.ID, ID: "m2", FromMe: true, Time: now.Add(-24 * time.Hour), Kind: core.Text, Text: "Good, thanks", Status: core.Read},
		{Service: core.WhatsApp, ChatID: sara.ID, ID: "m3", From: sara, Time: now.Add(-2 * time.Minute), Kind: core.Photo, Text: "Look at this", Unread: true,
			Media: &core.Media{Mime: "image/jpeg", Size: 1300000}},
		{Service: core.WhatsApp, ChatID: sara.ID, ID: "m4", From: sara, Time: now.Add(-time.Minute), Kind: core.Voice, Unread: true,
			Media: &core.Media{Mime: "audio/ogg", Duration: 12 * time.Second}, Reactions: map[string]string{"me": "❤️"}},
	}
	wa.msgs["fam@g.us"] = []core.Message{
		{Service: core.WhatsApp, ChatID: "fam@g.us", ID: "g1", From: core.Handle{Name: "Mom"}, Time: now.Add(-time.Hour), Kind: core.Text, Text: "Dinner on Sunday?"},
	}
	h := &Hub{cfg: Config{Country: "31"}, conns: []core.Connector{wa}, events: make(chan core.Event, 8)}
	h.book = &people.Book{}
	*h.book = *people.Load("31")
	m := newModel(h.cfg, h, func() time.Time { return now }, ui.ColorsOff, true)
	m.Update(tea.WindowSizeMsg{Width: 130, Height: 34})
	return m, wa
}

func keys(m *model, ks ...string) {
	for _, k := range ks {
		var msg tea.KeyMsg
		switch k {
		case "enter":
			msg = tea.KeyMsg{Type: tea.KeyEnter}
		case "esc":
			msg = tea.KeyMsg{Type: tea.KeyEsc}
		case "tab":
			msg = tea.KeyMsg{Type: tea.KeyTab}
		case " ":
			msg = tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}
		default:
			msg = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
		}
		run(m, msg)
	}
}

func typeIn(m *model, s string) {
	for _, r := range s {
		if r == ' ' {
			keys(m, " ")
		} else {
			keys(m, string(r))
		}
	}
}

func run(m *model, msg tea.Msg) {
	_, cmd := m.Update(msg)
	runCmd(m, cmd)
}

func runCmd(m *model, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		for _, c := range msg {
			runCmd(m, c)
		}
	case tickMsg, recTickMsg, nil:
	default:
		run(m, msg)
	}
}

func TestWindowListAndConversation(t *testing.T) {
	m, wa := world(t)
	s := m.View()
	for _, want := range []string{"Messages", "Favs", "People", "Groups", "Channels", "Sara Ahmadi", "🎤 Voice message 0:12", " 2 ", "Choose a conversation"} {
		if !strings.Contains(s, want) {
			t.Errorf("the list lacks %q\n%s", want, s)
		}
	}
	keys(m, "3") // Groups
	if s := m.View(); !strings.Contains(s, "Family") || !strings.Contains(s, "Mom: Dinner on Sunday?") || strings.Contains(s, "Sara Ahmadi") {
		t.Fatalf("the Groups tab:\n%s", s)
	}
	keys(m, "f") // a favourite
	keys(m, "1")
	if s := m.View(); !strings.Contains(s, "Family") {
		t.Fatalf("Favourites:\n%s", s)
	}
	keys(m, "g", "t") // vim's next tab: People
	if m.tab != 1 {
		t.Fatalf("gt: tab %d", m.tab)
	}
	keys(m, "enter")
	if len(wa.read) != 1 {
		t.Fatal("opening should mark it read")
	}
	s = m.View()
	for _, want := range []string{"Yesterday 11:00", "Today 11:58", "Hi! How are you?", "Good, thanks", "📷 Photo · 1.2 MB · d download", "Look at this", "🎤 Voice message 0:12 · p play", "❤", "SA", "WhatsApp"} {
		if !strings.Contains(s, want) {
			t.Errorf("the conversation lacks %q\n%s", want, s)
		}
	}
	// select the photo, download it, then it says so
	keys(m, "k", "k")
	if x, _ := m.selectedMsg(); x.ID != "m3" {
		t.Fatalf("selected %q", x.ID)
	}
	keys(m, "d")
	if !strings.Contains(m.status, "Downloaded") {
		t.Fatalf("status %q", m.status)
	}
	// reply to it
	keys(m, "r")
	typeIn(m, "Beautiful!")
	keys(m, "enter")
	if len(wa.sent) != 1 || wa.sent[0].Text != "Beautiful!" || wa.sent[0].ReplyTo != "m3" {
		t.Fatalf("sent %+v", wa.sent)
	}
	// react
	keys(m, "esc", "k", "+", "1")
	if !strings.HasSuffix(wa.reactedTo, "👍") {
		t.Fatalf("reacted %q", wa.reactedTo)
	}
}

func TestCommandLineAndFiles(t *testing.T) {
	m, wa := world(t)
	keys(m, ":")
	typeIn(m, "open fa")
	if len(m.cmd.Menu) != 1 || m.cmd.Menu[0].Label != "Family" {
		t.Fatalf("menu %+v", m.cmd.Menu)
	}
	keys(m, "tab", "enter")
	if c, _ := m.current(); c.Title != "Family" {
		t.Fatalf("open: %q", c.Title)
	}
	photo := filepath.Join(t.TempDir(), "beach.jpg")
	os.WriteFile(photo, []byte("x"), 0o600)
	keys(m, ":")
	typeIn(m, "photo "+photo)
	keys(m, "enter")
	if len(wa.sent) != 1 || wa.sent[0].Kind != core.Photo || wa.sent[0].Path != photo {
		t.Fatalf("sent %+v (status %q)", wa.sent, m.status)
	}
	if got := fileSuggestions(filepath.Dir(photo) + "/be"); len(got) != 1 || got[0].Label != "beach.jpg" {
		t.Fatalf("files %+v", got)
	}
}

func TestControlAnswers(t *testing.T) {
	m, wa := world(t)
	r := answer(m.hub, request{Cmd: "unread"})
	if len(r.Threads) != 1 || r.Threads[0].Name != "Sara Ahmadi" || len(r.Threads[0].Messages) != 2 || r.Threads[0].Messages[1].Media != "🎤 Voice message 0:12" {
		t.Fatalf("unread %+v", r)
	}
	r = answer(m.hub, request{Cmd: "send", Chat: "sara", Text: "On my way"})
	if r.Error != "" || len(wa.sent) != 1 || wa.sent[0].Text != "On my way" {
		t.Fatalf("send %+v %+v", r, wa.sent)
	}
	if r := answer(m.hub, request{Cmd: "read", Chat: "nobody"}); r.Error == "" {
		t.Fatal("an unknown name should say so")
	}
}

func TestSessionHandover(t *testing.T) {
	stateDirOverride = t.TempDir()
	defer func() { stateDirOverride = "" }()
	bg, err := takeSession(false)
	if err != nil {
		t.Fatal(err)
	}
	handover := handoverPath() // read here: the goroutine may outlive the override
	go func() {
		for i := 0; i < 100; i++ {
			if _, err := os.Stat(handover); err == nil {
				bg.Close()
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	}()
	win, err := sessionForWindow()
	if err != nil {
		t.Fatal(err)
	}
	win.Close()
}

func TestHiddenAndIgnored(t *testing.T) {
	os.Remove(favsPath()) // another test left a favourite
	m, _ := world(t)
	os.Remove(listsPath())
	defer os.Remove(listsPath())
	keys(m, "H") // hide Sara
	for _, x := range m.shown {
		if x.Title == "Sara Ahmadi" {
			t.Fatal("hidden, she should leave the People tab")
		}
	}
	keys(m, "g", "h")
	if m.tab != tabHidden || !strings.Contains(m.View(), "Sara Ahmadi") {
		t.Fatalf("gh: tab %d shown %d\n%s", m.tab, len(m.shown), m.View())
	}
	if r := answer(m.hub, request{Cmd: "unread"}); len(r.Threads) != 0 {
		t.Fatalf("an assistant sees a hidden conversation: %+v", r.Threads)
	}
	if r := answer(m.hub, request{Cmd: "chats", All: true}); len(r.Threads) != 2 {
		t.Fatalf("--all: %+v", r.Threads)
	}
	keys(m, "H")      // back
	keys(m, "3", "I") // ignore Family
	keys(m, "g", "i")
	if m.tab != tabIgnored || !strings.Contains(m.View(), "Family") {
		t.Fatalf("gi:\n%s", m.View())
	}
	keys(m, "1", "2")
	if !strings.Contains(m.View(), "Sara Ahmadi") {
		t.Fatal("Sara should be back")
	}
}

func TestOneMessageAndItsMedia(t *testing.T) {
	m, _ := world(t)
	r := answer(m.hub, request{Cmd: "message", Ref: "whatsapp:m4"})
	d := r.Message
	if r.Error != "" || d == nil || d.Kind != "voice" || d.Mime != "audio/ogg" || d.Seconds != 12 || d.Where != "Sara Ahmadi" || d.From != "Sara Ahmadi" {
		t.Fatalf("message %+v %+v", r, d)
	}
	if r := answer(m.hub, request{Cmd: "media", Ref: "whatsapp:m4"}); r.Error != "" || r.Path == "" {
		t.Fatalf("media %+v", r)
	}
	if r := answer(m.hub, request{Cmd: "media", Ref: "whatsapp:m1"}); r.Error == "" {
		t.Error("a text message has no media")
	}
	for _, ref := range []string{"whatsapp:nope", "m4", "telegram:m4"} {
		if r := answer(m.hub, request{Cmd: "message", Ref: ref}); r.Error == "" {
			t.Errorf("%q is no message", ref)
		}
	}
	// a hidden conversation's message is not there for an assistant
	os.Remove(listsPath())
	defer os.Remove(listsPath())
	keys(m, "H")
	threads := []people.Thread{}
	for _, th := range m.hub.Threads() {
		if !private(th.Key) {
			threads = append(threads, th)
		}
	}
	if _, _, err := findMessage(m.hub, threads, "whatsapp:m4"); err == nil {
		t.Error("hidden: not found")
	}
	keys(m, "H")
}

func TestAMessagesLinkPreviewGoesOut(t *testing.T) {
	l := &core.Link{URL: "https://go.dev/blog", Title: "The Go Blog", Thumb: []byte{1, 20, 30, 7}}
	d := detailOf(people.Thread{Title: "Sara"}, core.Message{Service: core.Telegram, ChatID: "u7", ID: "t1", Kind: core.Text, Link: l})
	if d.Link == nil || d.Link.Title != "The Go Blog" || d.Link.Thumb[0] != 0xff {
		t.Fatalf("the preview with a JPEG picture: %+v", d.Link)
	}
	if l.Thumb[0] != 1 {
		t.Error("the stored message is left as it is")
	}
}
