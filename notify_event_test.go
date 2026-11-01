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

// favsOf is a Favourites list that was read without trouble.
func favsOf(keys ...string) favourites {
	f := favourites{keys: map[string]bool{}, ok: true}
	for _, k := range keys {
		f.keys[k] = true
	}
	return f
}

// brokenFavs is a Favourites list that is there but could not be read. It
// carries keys on purpose, though loadFavs returns none for a list it
// could not read: nothing may count as starred while ok is false, whatever
// is in the map.
func brokenFavs(keys ...string) favourites {
	f := favsOf(keys...)
	f.ok = false
	return f
}

func TestIncomingEventKindAndFavourite(t *testing.T) {
	os.Remove(listsPath())
	defer os.Remove(listsPath())
	if err := saveLists(map[string]bool{"group:telegram:c5": true, "group:telegram:c404": true},
		map[string]bool{"group:telegram:c6": true, "group:whatsapp:999@g.us": true, "handle:slack:U404": true}); err != nil {
		t.Fatal(err)
	}
	threads := eventWorld()
	favs := favsOf("group:telegram:c2", "group:telegram:ch4", "group:whatsapp:123-456@g.us",
		"handle:whatsapp:121@newsletter", "group:slack:C1", "handle:signal:+31611")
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
			ev, ok := incomingEvent(threads, favs, scopePeople, m, now)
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
		if _, ok := incomingEvent(threads, favsOf(), scopePeople, m, now); !ok {
			t.Fatalf("%s %s was not told", c.svc, c.chat)
		}
	}
}

// notify_scope decides which conversations are told. people is the
// default and is what msgtui did before the setting; favourites tells only
// what is starred; all tells everything that is not hidden or ignored. A
// Favourites list that could not be read is never read as an empty one.
func TestIncomingEventNotifyScope(t *testing.T) {
	os.Remove(listsPath())
	defer os.Remove(listsPath())
	if err := saveLists(map[string]bool{"group:telegram:c5": true}, map[string]bool{"group:telegram:c6": true}); err != nil {
		t.Fatal(err)
	}
	threads := eventWorld()
	favs := favsOf("group:telegram:c2", "handle:signal:+31611")
	// c5 is hidden and c6 ignored; starring them changes nothing
	hidden := favsOf("group:telegram:c5", "group:telegram:c6")
	cases := []struct {
		name, scope, svc, chat string
		favs                   favourites
		ok                     bool
	}{
		// favourites: only what is starred, whatever kind it is
		{"starred person", scopeFavourites, "signal", "+31611", favs, true},
		{"starred group", scopeFavourites, "telegram", "c2", favs, true},
		{"person who is not starred", scopeFavourites, "telegram", "u1", favs, false},
		{"group that is not starred", scopeFavourites, "telegram", "ch3", favs, false},
		{"channel that is not starred", scopeFavourites, "whatsapp", "120@newsletter", favs, false},
		{"a chat not in the list yet", scopeFavourites, "telegram", "u99", favs, false},
		{"nothing starred at all", scopeFavourites, "telegram", "u1", favsOf(), false},
		{"starred group, list unreadable", scopeFavourites, "telegram", "c2", brokenFavs("group:telegram:c2"), false},
		{"person, list unreadable", scopeFavourites, "telegram", "u1", brokenFavs("group:telegram:c2"), false},

		// people (the default): every person, plus starred groups and channels
		{"person", scopePeople, "telegram", "u1", favs, true},
		{"starred group", scopePeople, "telegram", "c2", favs, true},
		{"group that is not starred", scopePeople, "telegram", "ch3", favs, false},
		{"channel that is not starred", scopePeople, "whatsapp", "120@newsletter", favs, false},
		{"group, nothing starred at all", scopePeople, "telegram", "ch3", favsOf(), true},
		{"channel, nothing starred at all", scopePeople, "whatsapp", "120@newsletter", favsOf(), true},
		{"a chat not in the list yet", scopePeople, "telegram", "u99", favs, true},
		{"person, list unreadable", scopePeople, "telegram", "u1", brokenFavs("group:telegram:c2"), true},
		{"group, list unreadable", scopePeople, "telegram", "ch3", brokenFavs("group:telegram:c2"), false},

		// all: everything that is not hidden or ignored
		{"person", scopeAll, "telegram", "u1", favs, true},
		{"group that is not starred", scopeAll, "telegram", "ch3", favs, true},
		{"channel that is not starred", scopeAll, "whatsapp", "120@newsletter", favs, true},
		{"a chat not in the list yet", scopeAll, "telegram", "u99", favs, true},
		{"group, nothing starred at all", scopeAll, "telegram", "ch3", favsOf(), true},
		{"group, list unreadable", scopeAll, "telegram", "ch3", brokenFavs("group:telegram:c2"), true},

		// hidden and ignored: never, in any scope
		{"hidden", scopeFavourites, "telegram", "c5", hidden, false},
		{"hidden", scopePeople, "telegram", "c5", hidden, false},
		{"hidden", scopeAll, "telegram", "c5", hidden, false},
		{"ignored", scopeFavourites, "telegram", "c6", hidden, false},
		{"ignored", scopePeople, "telegram", "c6", hidden, false},
		{"ignored", scopeAll, "telegram", "c6", hidden, false},
	}
	for _, c := range cases {
		t.Run(c.scope+"/"+c.name, func(t *testing.T) {
			m := core.Message{Service: core.Service(c.svc), ChatID: c.chat, ID: "m1",
				From: core.Handle{Name: "Ali"}, Kind: core.Text, Text: "hi"}
			if _, ok := incomingEvent(threads, c.favs, c.scope, m, now); ok != c.ok {
				t.Fatalf("told = %v, want %v", ok, c.ok)
			}
		})
	}
}

// An unset scope is people, so an upgrade changes nothing: the scope the
// window and msgtui serve use comes from the config.
func TestNotifyScopeDefault(t *testing.T) {
	if got := notifyScope(Config{}); got != scopePeople {
		t.Fatalf("an unset notify_scope is %q, want %q", got, scopePeople)
	}
	if got := notifyScope(Config{NotifyScope: " FAVOURITES "}); got != scopeFavourites {
		t.Fatalf("%q", got)
	}
	os.Remove(configPath())
	defer os.Remove(configPath())
	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.NotifyScope != scopePeople {
		t.Fatalf("loadConfig gives notify_scope %q, want %q", cfg.NotifyScope, scopePeople)
	}
}

// notify_scope takes the three words and nothing else, and msgtui config
// notify_scope favourites writes it.
func TestConfigNotifyScope(t *testing.T) {
	var c Config
	for val, want := range map[string]string{"favourites": scopeFavourites, "people": scopePeople,
		"all": scopeAll, "ALL": scopeAll, " favourites ": scopeFavourites, "": scopePeople} {
		if err := c.set("notify_scope", val); err != nil {
			t.Fatalf("%q: %v", val, err)
		}
		if c.NotifyScope != want {
			t.Fatalf("%q gives %q, want %q", val, c.NotifyScope, want)
		}
	}
	err := c.set("notify_scope", "groups")
	if err == nil {
		t.Fatal("accepted groups")
	}
	for _, word := range []string{scopeFavourites, scopePeople, scopeAll} {
		if !strings.Contains(err.Error(), word) {
			t.Fatalf("the error does not name %s: %v", word, err)
		}
	}
	if configKeys["notify_scope"] == "" {
		t.Fatal("notify_scope is not in the settings table, so msgtui config does not print it")
	}
	defer os.Remove(configPath())
	if err := setConfigValue("notify_scope", "favourites"); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadConfig()
	if err != nil || cfg.NotifyScope != scopeFavourites {
		t.Fatalf("%+v %v", cfg, err)
	}
	if err := setConfigValue("notify_scope", "groups"); err == nil {
		t.Fatal("wrote an unknown value")
	}
	if cfg, _ := loadConfig(); cfg.NotifyScope != scopeFavourites {
		t.Fatalf("a refused value changed the config: %q", cfg.NotifyScope)
	}
	var b bytes.Buffer
	if err := dispatch("config", nil, &b); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "notify_scope favourites") {
		t.Fatalf("msgtui config does not show the scope:\n%s", b.String())
	}
}

// loadFavs tells an empty list from one it could not read: no file yet is
// an empty list (groups are still told with notify_scope = people), a
// corrupt one is trouble and stars nothing.
func TestLoadFavsEmptyVersusUnreadable(t *testing.T) {
	_ = os.MkdirAll(dataDir(), 0o700)
	os.Remove(favsPath())
	f, err := loadFavs()
	if err != nil || !f.ok || f.any() || len(f.keys) != 0 {
		t.Fatalf("no file yet: %+v %v", f, err)
	}
	if err := os.WriteFile(favsPath(), []byte(`["group:telegram:c2"]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if f, err = loadFavs(); err != nil || !f.has("group:telegram:c2") || !f.any() {
		t.Fatalf("a list: %+v %v", f, err)
	}
	if err := os.WriteFile(favsPath(), []byte("{ not a list"), 0o600); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(favsPath())
	f, err = loadFavs()
	if err == nil {
		t.Fatal("a corrupt list read without trouble")
	}
	if f.ok || f.any() || f.has("group:telegram:c2") {
		t.Fatalf("a corrupt list stars something: %+v", f)
	}
}

// A Favourites list that cannot be read is not an empty one: with
// notify_scope = favourites nothing is told at all, end to end.
func TestTellIncomingUnreadableFavourites(t *testing.T) {
	os.Remove(listsPath())
	defer os.Remove(listsPath())
	_ = os.MkdirAll(dataDir(), 0o700)
	if err := os.WriteFile(favsPath(), []byte("{ not a list"), 0o600); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(favsPath())
	favsTrouble.Lock()
	favsTrouble.said = false
	favsTrouble.Unlock()
	tg := &fake{svc: core.Telegram, msgs: map[string][]core.Message{},
		chats: []core.Chat{
			{Service: core.Telegram, ID: "u1", Name: "Sara", With: core.Handle{Service: core.Telegram, ID: "u1", Name: "Sara"}, Last: now},
			{Service: core.Telegram, ID: "c2", Name: "Family", Group: true, Last: now}}}
	h := &Hub{cfg: Config{Notify: "true", NotifyScope: scopeFavourites}, conns: []core.Connector{tg}, book: &people.Book{}}
	old := sendEvents
	defer func() { sendEvents = old }()
	sent := make(chan messageEvent, 2)
	sendEvents = func(_ context.Context, _ string, evs ...messageEvent) error { sent <- evs[0]; return nil }
	tellIncoming(h, core.Message{Service: core.Telegram, ChatID: "u1", ID: "x", Text: "hello"})
	tellIncoming(h, core.Message{Service: core.Telegram, ChatID: "c2", ID: "y", Text: "hello"})
	select {
	case ev := <-sent:
		t.Fatalf("told with an unreadable Favourites list: %+v", ev)
	case <-time.After(200 * time.Millisecond):
	}
	favsTrouble.Lock()
	said := favsTrouble.said
	favsTrouble.Unlock()
	if !said {
		t.Fatal("the unreadable list was not reported")
	}
	// the same list in the all scope changes nothing: everything is told
	h.cfg.NotifyScope = scopeAll
	tellIncoming(h, core.Message{Service: core.Telegram, ChatID: "c2", ID: "z", Text: "hello"})
	select {
	case ev := <-sent:
		if ev.ChatKind != chatGroup || ev.Favourite {
			t.Fatalf("%+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("notify_scope = all did not tell a group")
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
	if _, ok := incomingEvent(h.Threads(), favsOf(), scopePeople, m, now); ok {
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
