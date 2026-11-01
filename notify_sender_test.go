package main

import (
	"encoding/json"
	"os"
	"testing"

	"gitlab.com/koushamad/msgtui/core"
)

// The event names the conversation and the person by the service's own ids,
// so a receiver can key a sender without display names.
func TestIncomingEventSenderKey(t *testing.T) {
	os.Remove(listsPath())
	defer os.Remove(listsPath())
	threads := eventWorld()
	favs := favsOf("group:telegram:c2")
	m := core.Message{Service: core.Telegram, ChatID: "c2", ID: "m1", From: core.Handle{ID: "u77", Name: "Ali"}, Kind: core.Text, Text: "hi"}
	ev, ok := incomingEvent(threads, favs, scopePeople, m, now)
	if !ok || ev.ChatID != "c2" || ev.Chat != "Family" || ev.SenderID != "u77" {
		t.Fatalf("%v %+v", ok, ev)
	}
	b, _ := json.Marshal(ev)
	var raw map[string]any
	if json.Unmarshal(b, &raw) != nil || raw["chat_id"] != "c2" || raw["chat"] != "Family" || raw["sender_id"] != "u77" {
		t.Fatalf("%s", b)
	}
	// a chat that is not in the list yet keeps its id, and no sender id is made up
	m = core.Message{Service: core.Telegram, ChatID: "u99", ID: "m2", From: core.Handle{Name: "Eve"}, Kind: core.Text, Text: "hi"}
	ev, ok = incomingEvent(threads, favs, scopePeople, m, now)
	if !ok || ev.ChatID != "u99" || ev.SenderID != "" {
		t.Fatalf("%v %+v", ok, ev)
	}
}
