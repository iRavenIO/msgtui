package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"gitlab.com/koushamad/msgtui/core"
	"gitlab.com/koushamad/msgtui/people"
)

// The facts a conversation and a message carry in the control answers.

func factsHub(t *testing.T) *Hub {
	t.Helper()
	sara := core.Handle{Service: core.Telegram, ID: "u1", Name: "Sara"}
	tg := &fake{svc: core.Telegram, msgs: map[string][]core.Message{}, chats: []core.Chat{
		{Service: core.Telegram, ID: "u1", Name: "Sara", With: sara, Unread: 1, Last: now},
		{Service: core.Telegram, ID: "g1", Name: "Family", Group: true, Muted: true, Unread: 3, Last: now.Add(-time.Hour)},
		{Service: core.Telegram, ID: "c1", Name: "News", Group: true, Channel: true, Last: now.Add(-2 * time.Hour)},
		{Service: core.Telegram, ID: "g2", Name: "Plain", Group: true, Last: now.Add(-3 * time.Hour)},
		{Service: core.Telegram, ID: "h1", Name: "Secret", Group: true, Unread: 1, Last: now.Add(-4 * time.Hour)},
		{Service: core.Telegram, ID: "i1", Name: "Noise", Group: true, Unread: 1, Last: now.Add(-5 * time.Hour)},
		{Service: core.Telegram, ID: "d1", Name: "Twin", Group: true, Last: now.Add(-6 * time.Hour)},
		{Service: core.Telegram, ID: "d2", Name: "Twin", Group: true, Last: now.Add(-7 * time.Hour)},
	}}
	tg.msgs["u1"] = []core.Message{
		{Service: core.Telegram, ChatID: "u1", ID: "m1", From: sara, Time: now, Kind: core.Text, Text: "plain", Unread: true},
		{Service: core.Telegram, ChatID: "u1", ID: "m2", From: sara, Time: now, Kind: core.File, Text: "report",
			Media: &core.Media{Name: "report.pdf", Size: 2048, Mime: "application/pdf"},
			Reply: &core.Quote{ID: "m1"}, Edited: true, Deleted: true},
	}
	_ = os.MkdirAll(dataDir(), 0o700)
	os.Remove(favsPath())
	os.Remove(listsPath())
	if err := saveLists(map[string]bool{"group:telegram:h1": true}, map[string]bool{"group:telegram:i1": true}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(favsPath(), []byte(`["group:telegram:g2"]`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(favsPath()); os.Remove(listsPath()) })
	h := &Hub{cfg: Config{Country: "31"}, conns: []core.Connector{tg}, events: make(chan core.Event, 8)}
	h.book = people.Load("31")
	return h
}

func byName(ts []threadOut, name string) (threadOut, bool) {
	for _, t := range ts {
		if t.Name == name {
			return t, true
		}
	}
	return threadOut{}, false
}

func TestChatsCarryKindMutedFavouriteAvatar(t *testing.T) {
	h := factsHub(t)
	avatar := core.AvatarPath(avatarDir(), core.Telegram, "u1")
	_ = os.MkdirAll(avatarDir(), 0o700)
	if err := os.WriteFile(avatar, []byte("jpeg"), 0o600); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(avatar)
	resp := answer(h, request{Cmd: "chats"})
	for _, w := range []struct {
		name, kind        string
		group, muted, fav bool
		avatar            string
		unread            int
	}{
		{"Sara", "person", false, false, false, avatar, 1},
		{"Family", "group", true, true, false, "", 3}, // muted threads are listed, with their count
		{"News", "channel", true, false, false, "", 0},
		{"Plain", "group", true, false, true, "", 0},
	} {
		got, ok := byName(resp.Threads, w.name)
		if !ok {
			t.Fatalf("%s is not listed", w.name)
		}
		if got.Kind != w.kind || got.Group != w.group || got.Muted != w.muted || got.Favourite != w.fav || got.Avatar != w.avatar || got.Unread != w.unread {
			t.Errorf("%s: %+v", w.name, got)
		}
	}
	// absent when false, in the JSON itself
	data, _ := json.Marshal(resp.Threads)
	var raw []map[string]any
	_ = json.Unmarshal(data, &raw)
	for _, r := range raw {
		switch r["name"] {
		case "Sara":
			for _, k := range []string{"muted", "favourite"} {
				if _, has := r[k]; has {
					t.Errorf("Sara has %s", k)
				}
			}
			if r["avatar"] != avatar || r["kind"] != "person" {
				t.Errorf("Sara: %v", r)
			}
		case "Family":
			if r["muted"] != true {
				t.Errorf("Family is not muted: %v", r)
			}
			if _, has := r["avatar"]; has {
				t.Error("Family has an avatar")
			}
		case "Plain":
			if r["favourite"] != true {
				t.Errorf("Plain is not a favourite: %v", r)
			}
		}
	}
	// the old keys are still there
	for _, k := range []string{"key", "name", "services", "unread", "last"} {
		if _, has := raw[0][k]; !has {
			t.Errorf("key %s is gone", k)
		}
	}
}

func TestUnreadStillSkipsMuted(t *testing.T) {
	resp := answer(factsHub(t), request{Cmd: "unread"})
	if _, ok := byName(resp.Threads, "Family"); ok {
		t.Error("a muted thread is in unread")
	}
	if got, ok := byName(resp.Threads, "Sara"); !ok || got.Kind != "person" {
		t.Errorf("%+v", resp.Threads)
	}
}

func TestAvatarIsNeverFetchedByAnAnswer(t *testing.T) {
	h := factsHub(t)
	_ = answer(h, request{Cmd: "chats"})
	if _, err := os.Stat(avatarDir()); err == nil {
		ents, _ := os.ReadDir(avatarDir())
		for _, e := range ents {
			if strings.HasSuffix(e.Name(), ".none") {
				t.Errorf("an answer asked for a picture: %s", e.Name())
			}
		}
	}
}

func TestHiddenAndIgnoredAreNeverListed(t *testing.T) {
	h := factsHub(t)
	for _, cmd := range []string{"chats", "unread"} {
		resp := answer(h, request{Cmd: cmd})
		for _, n := range []string{"Secret", "Noise"} {
			if _, ok := byName(resp.Threads, n); ok {
				t.Errorf("%s lists %s", cmd, n)
			}
		}
	}
	if resp := answer(h, request{Cmd: "read", Chat: "group:telegram:h1"}); resp.Error == "" {
		t.Error("a hidden thread was read by its key")
	}
	// and an assistant cannot ask for them with All
	if resp := askControl(t, request{Cmd: "chats", All: true}); !strings.Contains(resp.Error, "not shown to an assistant") {
		t.Errorf("%+v", resp)
	}
}

func TestReadAndSendFindAThreadByKey(t *testing.T) {
	h := factsHub(t)
	// names are not unique: "Twin" is two threads, the key says which
	if resp := answer(h, request{Cmd: "read", Chat: "Twin"}); !strings.Contains(resp.Error, "could be") {
		t.Fatalf("an ambiguous name was taken: %+v", resp)
	}
	resp := answer(h, request{Cmd: "read", Chat: "group:telegram:d2"})
	if resp.Error != "" || len(resp.Threads) != 1 || resp.Threads[0].Key != "group:telegram:d2" {
		t.Fatalf("%+v", resp)
	}
	// the key wins over a name that is the same text
	threads := h.Threads()
	for i := range threads {
		if threads[i].Key == "group:telegram:d1" {
			threads[i].Title = "group:telegram:d2"
		}
	}
	got, err := findThread(threads, "group:telegram:d2")
	if err != nil || got.Key != "group:telegram:d2" {
		t.Fatalf("%+v %v", got, err)
	}
	resp = answer(h, request{Cmd: "send", Chat: "group:telegram:d1", Text: "hi", Via: "telegram"})
	if resp.Error != "" || len(resp.Threads) != 1 || resp.Threads[0].Key != "group:telegram:d1" {
		t.Fatalf("%+v", resp)
	}
}

func TestMessagesCarryMediaReplyEditedDeleted(t *testing.T) {
	h := factsHub(t)
	resp := answer(h, request{Cmd: "read", Chat: "Sara"})
	if resp.Error != "" || len(resp.Threads) != 1 || len(resp.Threads[0].Messages) != 2 {
		t.Fatalf("%+v", resp)
	}
	data, _ := json.Marshal(resp.Threads[0].Messages)
	var raw []map[string]any
	_ = json.Unmarshal(data, &raw)
	plain, file := raw[0], raw[1]
	for _, k := range []string{"file_name", "file_size", "reply_to", "edited", "deleted", "thumb"} {
		if _, has := plain[k]; has {
			t.Errorf("a plain message has %s", k)
		}
	}
	if file["kind"] != "file" || file["file_name"] != "report.pdf" || file["file_size"] != float64(2048) ||
		file["reply_to"] != "m1" || file["edited"] != true || file["deleted"] != true {
		t.Errorf("%v", file)
	}
	if _, has := file["thumb"]; has {
		t.Error("a list carries a thumbnail")
	}
}
