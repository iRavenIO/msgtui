package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gitlab.com/koushamad/tuikit/notify"

	"gitlab.com/koushamad/msgtui/core"
	"gitlab.com/koushamad/msgtui/people"
)

func eventWorld() []people.Thread {
	sara := core.Handle{Service: core.Telegram, ID: "u1", Name: "Sara"}
	chats := []core.Chat{
		{Service: core.Telegram, ID: "u1", Name: "Sara", With: sara, Last: now},
		{Service: core.Telegram, ID: "c2", Name: "Family", Group: true, Last: now},
		{Service: core.Telegram, ID: "ch3", Name: "Football", Group: true, Last: now},
		{Service: core.Telegram, ID: "ch4", Name: "News", Group: true, Channel: true, Last: now},
		{Service: core.WhatsApp, ID: "120@newsletter", Name: "Updates", Channel: true, With: core.Handle{Service: core.WhatsApp, ID: "120@newsletter"}, Last: now},
		{Service: core.Telegram, ID: "c5", Name: "Secret", Group: true, Last: now},
		{Service: core.Telegram, ID: "c6", Name: "Noise", Group: true, Last: now},
		{Service: core.WhatsApp, ID: "31600@s.whatsapp.net", Name: "Reza", With: core.Handle{Service: core.WhatsApp, ID: "31600@s.whatsapp.net", Name: "Reza"}, Last: now},
		{Service: core.WhatsApp, ID: "123-456@g.us", Name: "Team", Group: true, Last: now},
		{Service: core.WhatsApp, ID: "999@g.us", Name: "Muted crowd", Group: true, Last: now},
		{Service: core.WhatsApp, ID: "121@newsletter", Name: "Starred news", Channel: true, With: core.Handle{Service: core.WhatsApp, ID: "121@newsletter"}, Last: now},
		{Service: core.Slack, ID: "D1", Name: "mina", With: core.Handle{Service: core.Slack, ID: "U1", Name: "mina"}, Last: now},
		{Service: core.Slack, ID: "G1", Name: "mina, omid", Group: true, Last: now},
		{Service: core.Slack, ID: "C1", Name: "#general", Group: true, Channel: true, Last: now},
		{Service: core.Signal, ID: "group:abc", Name: "Friends", Group: true, Last: now},
		{Service: core.Signal, ID: "+31611", Name: "Nima", With: core.Handle{Service: core.Signal, ID: "+31611", Name: "Nima"}, Last: now},
	}
	// As the WhatsApp connector makes them: a newsletter is not a group,
	// so its handle is the newsletter itself.
	return (&people.Book{}).Threads(chats)
}

func TestIncomingEventKindAndFavourite(t *testing.T) {
	os.Remove(listsPath())
	defer os.Remove(listsPath())
	if err := saveLists(map[string]bool{"group:telegram:c5": true, "group:telegram:c404": true},
		map[string]bool{"group:telegram:c6": true, "group:whatsapp:999@g.us": true, "handle:slack:U404": true}); err != nil {
		t.Fatal(err)
	}
	threads := eventWorld()
	favs := map[string]bool{"group:telegram:c2": true, "group:telegram:ch4": true, "group:whatsapp:123-456@g.us": true,
		"handle:whatsapp:121@newsletter": true, "group:slack:C1": true, "handle:signal:+31611": true}
	cases := []struct {
		name, svc, chat string
		ok              bool
		kind            string
		fav, personal   bool
	}{
		{"person", "telegram", "u1", true, chatPerson, false, true},
		{"favourite group", "telegram", "c2", true, chatGroup, true, false},
		{"other group (a supergroup)", "telegram", "ch3", false, "", false, false},
		{"favourite channel", "telegram", "ch4", true, chatChannel, true, false},
		{"whatsapp newsletter", "whatsapp", "120@newsletter", false, "", false, false},
		{"whatsapp person", "whatsapp", "31600@s.whatsapp.net", true, chatPerson, false, true},
		{"whatsapp favourite group", "whatsapp", "123-456@g.us", true, chatGroup, true, false},
		{"whatsapp favourite newsletter", "whatsapp", "121@newsletter", true, chatChannel, true, false},
		{"slack dm", "slack", "D1", true, chatPerson, false, true},
		{"slack group dm", "slack", "G1", false, "", false, false},
		{"slack favourite channel", "slack", "C1", true, chatChannel, true, false},
		{"signal group", "signal", "group:abc", false, "", false, false},
		{"signal favourite person", "signal", "+31611", true, chatPerson, true, true},
		{"hidden", "telegram", "c5", false, "", false, false},
		{"ignored", "telegram", "c6", false, "", false, false},
		{"ignored whatsapp group", "whatsapp", "999@g.us", false, "", false, false},
		{"hidden, not listed yet", "telegram", "c404", false, "", false, false},
		{"unknown chat", "telegram", "u99", true, chatPerson, false, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := core.Message{Service: core.Service(c.svc), ChatID: c.chat, ID: "m1", From: core.Handle{Name: "Ali"}, Kind: core.Text, Text: "hi"}
			ev, ok := incomingEvent(threads, favs, m, now)
			if ok != c.ok {
				t.Fatalf("told = %v", ok)
			}
			if !ok {
				return
			}
			if ev.ChatKind != c.kind || ev.Favourite != c.fav || ev.Personal != c.personal {
				t.Fatalf("%+v", ev)
			}
			if ev.Source != "msgtui" || ev.Kind != "message" || ev.ID != c.svc+":m1" || !ev.Expires.Equal(now.Add(6*time.Hour)) {
				t.Fatalf("%+v", ev)
			}
		})
	}
}

// The new fields are optional JSON: an old reader (notify.Event) reads the
// event as before, and a person's event without a favourite has no
// "favourite" key.
func TestMessageEventJSON(t *testing.T) {
	ev := messageEvent{Event: notify.Event{Source: "msgtui", Kind: "message", ID: "telegram:1", Title: "x", At: now},
		ChatKind: chatGroup, Favourite: true}
	b, err := json.Marshal([]messageEvent{ev})
	if err != nil {
		t.Fatal(err)
	}
	var raw []map[string]any
	if json.Unmarshal(b, &raw) != nil || raw[0]["chat_kind"] != "group" || raw[0]["favourite"] != true || raw[0]["source"] != "msgtui" {
		t.Fatalf("%s", b)
	}
	var old []notify.Event
	if json.Unmarshal(b, &old) != nil || old[0].ID != "telegram:1" || old[0].Title != "x" {
		t.Fatalf("%s", b)
	}
	b, _ = json.Marshal(messageEvent{Event: notify.Event{ID: "1"}, ChatKind: chatPerson})
	var one map[string]any
	_ = json.Unmarshal(b, &one)
	if _, has := one["favourite"]; has {
		t.Fatalf("%s", b)
	}
}

func TestSendEventsToACommand(t *testing.T) {
	out := filepath.Join(t.TempDir(), "got")
	ev := messageEvent{Event: notify.Event{Source: "msgtui", Kind: "message", ID: "1", Title: "T"}, ChatKind: chatChannel}
	if err := sendEvents(context.Background(), "cat > "+out, ev); err != nil {
		t.Fatal(err)
	}
	var got []messageEvent
	data, _ := os.ReadFile(out)
	if json.Unmarshal(data, &got) != nil || len(got) != 1 || got[0].ChatKind != chatChannel || got[0].ID != "1" {
		t.Fatalf("%s", data)
	}
	if err := sendEvents(context.Background(), "off", ev); err != nil {
		t.Fatal(err)
	}
}

// A hidden or ignored conversation never reaches the notify setting, end
// to end; a favourite read from the Favourites file is marked.
func TestTellIncomingHiddenNeverSent(t *testing.T) {
	os.Remove(listsPath())
	defer os.Remove(listsPath())
	if err := saveLists(map[string]bool{"group:telegram:c5": true}, map[string]bool{"group:telegram:c8": true}); err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(dataDir(), 0o700)
	if err := os.WriteFile(favsPath(), []byte(`["group:telegram:c9"]`), 0o600); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(favsPath())
	tg := &fake{svc: core.Telegram, msgs: map[string][]core.Message{},
		chats: []core.Chat{{Service: core.Telegram, ID: "c5", Name: "Secret", Group: true, Last: now},
			{Service: core.Telegram, ID: "c8", Name: "Noise", Group: true, Last: now}}}
	h := &Hub{cfg: Config{Notify: "true"}, conns: []core.Connector{tg}, book: &people.Book{}}
	old := sendEvents
	defer func() { sendEvents = old }()
	sent := make(chan messageEvent, 1)
	sendEvents = func(_ context.Context, _ string, evs ...messageEvent) error { sent <- evs[0]; return nil }
	tellIncoming(h, core.Message{Service: core.Telegram, ChatID: "c5", ID: "x", Text: "private"})
	tellIncoming(h, core.Message{Service: core.Telegram, ChatID: "c8", ID: "z", Text: "ignored"})
	select {
	case ev := <-sent:
		t.Fatalf("told: %+v", ev)
	case <-time.After(200 * time.Millisecond):
	}
	h.conns[0].(*fake).chats = append(tg.chats, core.Chat{Service: core.Telegram, ID: "c7", Name: "Open", Group: true, Last: now})
	tellIncoming(h, core.Message{Service: core.Telegram, ChatID: "c7", ID: "y", Text: "hello"})
	select {
	case ev := <-sent:
		t.Fatalf("a group that is not a favourite was told: %+v", ev)
	case <-time.After(200 * time.Millisecond):
	}
	h.conns[0].(*fake).chats = append(h.conns[0].(*fake).chats, core.Chat{Service: core.Telegram, ID: "c9", Name: "Fav", Group: true, Last: now})
	tellIncoming(h, core.Message{Service: core.Telegram, ChatID: "c9", ID: "w", Text: "hello"})
	select {
	case ev := <-sent:
		if ev.ChatKind != chatGroup || !ev.Favourite {
			t.Fatalf("%+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a favourite group was not told")
	}
}

// With no Favourites list yet, groups and channels are told as before.
func TestIncomingEventNoFavouritesTellsGroups(t *testing.T) {
	os.Remove(listsPath())
	threads := eventWorld()
	for _, c := range []struct{ svc, chat string }{{"telegram", "ch3"}, {"whatsapp", "120@newsletter"}, {"slack", "G1"}} {
		m := core.Message{Service: core.Service(c.svc), ChatID: c.chat, ID: "m1", From: core.Handle{Name: "Ali"}, Kind: core.Text, Text: "hi"}
		if _, ok := incomingEvent(threads, map[string]bool{}, m, now); !ok {
			t.Fatalf("%s %s was not told", c.svc, c.chat)
		}
	}
}

// ignore / unignore edit the list the window uses, by name, and a message
// from an ignored conversation is then never told.
func TestIgnoreAndUnignore(t *testing.T) {
	os.Remove(listsPath())
	defer os.Remove(listsPath())
	tg := &fake{svc: core.Telegram, msgs: map[string][]core.Message{},
		chats: []core.Chat{{Service: core.Telegram, ID: "c2", Name: "Family", Group: true, Last: now}}}
	h := &Hub{conns: []core.Connector{tg}, book: &people.Book{}}
	if r := answer(h, request{Cmd: "ignore", Chat: "family"}); r.Error != "" {
		t.Fatal(r.Error)
	}
	if !private("group:telegram:c2") {
		t.Fatal("not ignored")
	}
	m := core.Message{Service: core.Telegram, ChatID: "c2", ID: "m1", Text: "hi"}
	if _, ok := incomingEvent(h.Threads(), map[string]bool{}, m, now); ok {
		t.Fatal("an ignored conversation was told")
	}
	if r := answer(h, request{Cmd: "unignore", Chat: "Family"}); r.Error != "" {
		t.Fatal(r.Error)
	}
	if private("group:telegram:c2") {
		t.Fatal("still ignored")
	}
	if r := answer(h, request{Cmd: "ignore", Chat: "nobody"}); r.Error == "" {
		t.Fatal("no error for an unknown name")
	}
}

// desktop = on shows the same messages as a desktop notification, with no
// notify setting needed; off (the default) shows none.
func TestTellIncomingDesktop(t *testing.T) {
	os.Remove(listsPath())
	defer os.Remove(listsPath())
	tg := &fake{svc: core.Telegram, msgs: map[string][]core.Message{},
		chats: []core.Chat{{Service: core.Telegram, ID: "u1", Name: "Sara", With: core.Handle{Service: core.Telegram, ID: "u1", Name: "Sara"}, Last: now}}}
	old := desktopNotify
	defer func() { desktopNotify = old }()
	shown := make(chan messageEvent, 1)
	desktopNotify = func(ev messageEvent) error { shown <- ev; return nil }
	h := &Hub{cfg: Config{}, conns: []core.Connector{tg}, book: &people.Book{}}
	msg := core.Message{Service: core.Telegram, ChatID: "u1", ID: "x", Text: "hello"}
	tellIncoming(h, msg)
	select {
	case ev := <-shown:
		t.Fatalf("shown with desktop off: %+v", ev)
	case <-time.After(200 * time.Millisecond):
	}
	h.cfg.Desktop = true
	tellIncoming(h, msg)
	select {
	case ev := <-shown:
		if ev.ChatKind != chatPerson {
			t.Fatalf("%+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("not shown with desktop on")
	}
}

func TestConfigDesktop(t *testing.T) {
	var c Config
	if err := c.set("desktop", "on"); err != nil || !c.Desktop {
		t.Fatal(err, c)
	}
	if err := c.set("desktop", "maybe"); err == nil {
		t.Fatal("accepted maybe")
	}
}

// ignore list / add / remove --service: the same list file as the window,
// names not keys, an ambiguous name refused with its candidates, and an
// ignored conversation is out of unread and chats for an assistant.
func TestIgnoreListAddRemove(t *testing.T) {
	os.Remove(listsPath())
	defer os.Remove(listsPath())
	tg := &fake{svc: core.Telegram, msgs: map[string][]core.Message{
		"c2": {{Service: core.Telegram, ChatID: "c2", ID: "m1", Text: "hi", Unread: true}}},
		chats: []core.Chat{
			{Service: core.Telegram, ID: "c2", Name: "Family", Group: true, Unread: 1, Last: now},
			{Service: core.Telegram, ID: "c3", Name: "Family news", Group: true, Last: now},
		}}
	wa := &fake{svc: core.WhatsApp, msgs: map[string][]core.Message{},
		chats: []core.Chat{{Service: core.WhatsApp, ID: "g1@g.us", Name: "Family", Group: true, Last: now}}}
	h := &Hub{conns: []core.Connector{tg, wa}, book: &people.Book{}}

	if r := answer(h, request{Cmd: "ignorelist"}); r.Error != "" || len(r.Threads) != 0 {
		t.Fatalf("empty list: %+v", r)
	}
	// "family" is three conversations: refused, nothing written.
	r := answer(h, request{Cmd: "ignore", Chat: "family"})
	if r.Error == "" || !strings.Contains(r.Error, "Family") {
		t.Fatalf("ambiguity not refused with candidates: %+v", r)
	}
	if l := answer(h, request{Cmd: "ignorelist"}); len(l.Threads) != 0 {
		t.Fatal("a refused add wrote the list")
	}
	// the service narrows it
	if r := answer(h, request{Cmd: "ignore", Chat: "family", Via: "telegram"}); r.Error == "" {
		t.Log("telegram has Family and Family news; exact name wins:", r.Error)
	}
	if !private("group:telegram:c2") {
		t.Fatalf("telegram Family not ignored")
	}
	if private("group:whatsapp:g1@g.us") || private("group:telegram:c3") {
		t.Fatal("too much ignored")
	}
	if r := answer(h, request{Cmd: "ignore", Chat: "Family", Via: "signal"}); r.Error == "" {
		t.Fatal("no error for a service without conversations")
	}
	l := answer(h, request{Cmd: "ignorelist"})
	if len(l.Threads) != 1 || l.Threads[0].Name != "Family" || l.Threads[0].Services[0] != "telegram" {
		t.Fatalf("list: %+v", l.Threads)
	}
	// the list is the window's list
	if _, ign := loadLists(); !ign["group:telegram:c2"] {
		t.Fatal("not in the shared list")
	}
	// out of unread and chats for an assistant, back with --all
	if u := answer(h, request{Cmd: "unread"}); len(u.Threads) != 0 {
		t.Fatalf("unread shows an ignored conversation: %+v", u.Threads)
	}
	for _, th := range answer(h, request{Cmd: "chats"}).Threads {
		if th.Key == "group:telegram:c2" {
			t.Fatal("chats shows an ignored conversation")
		}
	}
	if r := answer(h, request{Cmd: "read", Chat: "group:telegram:c2"}); r.Error == "" {
		t.Fatal("read opened an ignored conversation")
	}
	// remove, by name and service
	if r := answer(h, request{Cmd: "unignore", Chat: "Family", Via: "telegram"}); r.Error != "" {
		t.Fatal(r.Error)
	}
	if l := answer(h, request{Cmd: "ignorelist"}); len(l.Threads) != 0 {
		t.Fatalf("still listed: %+v", l.Threads)
	}
	// a key whose conversation is gone is still listed, by key
	_ = saveLists(map[string]bool{}, map[string]bool{"group:telegram:gone": true})
	if l := answer(h, request{Cmd: "ignorelist"}); len(l.Threads) != 1 || l.Threads[0].Name != "group:telegram:gone" {
		t.Fatalf("orphan key: %+v", l.Threads)
	}
}

// The CLI words: list, add, remove, and the older forms.
func TestIgnoreCLIUsage(t *testing.T) {
	var b bytes.Buffer
	for _, a := range [][]string{{"ignore", "add"}, {"ignore", "list", "x"}, {"ignore"}} {
		if err := dispatch(a[0], a[1:], &b); err == nil {
			t.Fatalf("%v: no usage error", a)
		}
	}
}
