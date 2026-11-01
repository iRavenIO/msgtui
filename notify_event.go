package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"gitlab.com/koushamad/tuikit/notify"

	"gitlab.com/koushamad/msgtui/core"
	"gitlab.com/koushamad/msgtui/people"
)

// The kinds of conversation a message event names (chat_kind).
const (
	chatPerson  = "person"
	chatGroup   = "group"
	chatChannel = "channel"
)

// messageEvent is the notify event of a new message, plus what the
// receiver needs to weigh it: the kind of conversation, as the service
// gives it, and whether it is one of the Favourites. Both are optional in
// the JSON, so a reader that does not know them reads the event as before.
type messageEvent struct {
	notify.Event
	ChatKind  string `json:"chat_kind,omitempty"` // person, group, channel
	Favourite bool   `json:"favourite,omitempty"` // in the Favourites tab
	// Who it is from, as the service knows them, so a receiver can key a
	// sender by ids and not by display names.
	ChatID   string `json:"chat_id,omitempty"`   // the conversation's id on its service
	Chat     string `json:"chat,omitempty"`      // the conversation's title
	SenderID string `json:"sender_id,omitempty"` // the person's id on the service, when it has one
}

// chatKind is the conversation's kind from the service's own type: a
// broadcast channel (Telegram broadcast, WhatsApp newsletter, a Slack
// channel), a group, or a chat with one person.
func chatKind(c core.Chat) string {
	switch {
	case c.Channel:
		return chatChannel
	case c.Group:
		return chatGroup
	}
	return chatPerson
}

// tellScope weighs a conversation against notify_scope, once it is known
// to be neither hidden nor ignored:
//
//	favourites  only what is starred, person, group or channel alike
//	people      every person; a group or channel only when it is starred,
//	            and all of them while nothing is starred at all (what
//	            msgtui did before there was a scope)
//	all         everything
//
// A Favourites list that could not be read is never taken for "nothing is
// starred": it keeps groups and channels quiet instead of letting them all
// through.
func tellScope(scope, kind string, favs favourites, fav bool) bool {
	switch scope {
	case scopeAll:
		return true
	case scopeFavourites:
		return fav
	}
	if kind == chatPerson {
		return true
	}
	if !favs.ok {
		return false // a list that cannot be read keeps them quiet, never lets them all in
	}
	return fav || !favs.any()
}

// incomingEvent makes the event of a new message, or says there is none.
// A hidden or ignored conversation is never told, whatever the scope; the
// rest is up to notify_scope. Nothing is told means no event at all: the
// message stays stored and readable in the window.
func incomingEvent(threads []people.Thread, favs favourites, scope string, m core.Message, now time.Time) (messageEvent, bool) {
	var thread *people.Thread
	var chat core.Chat
	for i := range threads {
		for _, c := range threads[i].Chats {
			if c.Service == m.Service && c.ID == m.ChatID {
				thread, chat = &threads[i], c
				break
			}
		}
		if thread != nil {
			break
		}
	}
	if thread != nil && private(thread.Key) {
		return messageEvent{}, false // hidden or ignored: never told
	}
	if thread == nil {
		// Not in the list (yet): the keys it would have there.
		key := string(m.Service) + ":" + m.ChatID
		if private("group:"+key) || private("handle:"+key) {
			return messageEvent{}, false
		}
	}
	who := firstOf(m.From.Name, m.From.Phone, "someone")
	where, personal, known := "", true, false
	title := chat.Name
	kind, fav := chatPerson, false
	if thread != nil {
		kind, fav = chatKind(chat), favs.has(thread.Key)
	}
	if !tellScope(scope, kind, favs, fav) {
		return messageEvent{}, false
	}
	if thread != nil {
		title = firstOf(chat.Name, thread.Title)
		if thread.Group() || kind == chatChannel {
			where, personal = " in "+thread.Title, false
		} else if known = strings.HasPrefix(thread.Person.ID, "card:"); known {
			who = thread.Person.Name
		}
	}
	text := m.Text
	if label := mediaLabel(m); label != "" {
		text = strings.TrimSpace(label + " " + text)
	}
	return messageEvent{Event: notify.Event{Source: "msgtui", Kind: "message", ID: string(m.Service) + ":" + m.ID,
		Title: m.Service.Name() + " message from " + who + where + ".",
		Short: who + where, Detail: who + where + ": " + text, Sender: who, Known: known, Personal: personal,
		Account: m.Service.Name(), At: now, Expires: now.Add(6 * time.Hour)},
		ChatKind: kind, Favourite: fav, ChatID: m.ChatID, Chat: title, SenderID: m.From.ID}, true
}

// sendEvents hands message events to the notify setting, the way
// tuikit's notify.Send does (susu notify --json, or a command with the
// JSON on its input), with the two message fields that notify.Event does
// not carry yet. When tuikit's Event has them, this goes back to
// notify.Send.
var sendEvents = func(ctx context.Context, setting string, events ...messageEvent) error {
	if !notify.On(setting) || len(events) == 0 {
		return nil
	}
	data, err := json.Marshal(events)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var cmd *exec.Cmd
	if strings.TrimSpace(setting) == "susu" {
		path, err := exec.LookPath("susu")
		if err != nil {
			return notify.ErrNoSusu
		}
		cmd = exec.CommandContext(ctx, path, "notify", "--json")
	} else {
		cmd = exec.CommandContext(ctx, "sh", "-c", setting)
		e := events[0]
		cmd.Env = append(os.Environ(), "TUI_EVENT_TITLE="+e.Title, "TUI_EVENT_KIND="+e.Kind,
			"TUI_EVENT_SOURCE="+e.Source, "TUI_EVENT_ID="+e.ID, fmt.Sprintf("TUI_EVENT_COUNT=%d", len(events)))
	}
	cmd.Stdin = bytes.NewReader(data)
	out, err := cmd.CombinedOutput()
	if err != nil {
		if strings.TrimSpace(setting) != "susu" {
			// Another command may echo its input: no message text in the log.
			return fmt.Errorf("notify: %v", err)
		}
		return fmt.Errorf("notify: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
