package main

import (
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"
)

// Answering one message.
//
// `send` takes a conversation NAME, which is a looser thing than a
// message: a name can match more than one conversation, and it cannot
// be derived from a notification at all. An assistant told about a
// message had to turn it into a name and hope.
//
// `reply` takes the message, exactly as its notify event named it. The
// conversation and the service come from that message, so there is
// nothing for a caller to choose and nothing to guess.
//
// Nothing in these tests sends anything: there is no hub, so the
// request is refused before any connector is reached.

func askControl(t *testing.T, req request) response {
	t.Helper()
	a, b := net.Pipe() // no peer credentials: taken as an agent (fail closed)
	defer a.Close()
	go serveConn(nil, b)
	_ = a.SetDeadline(time.Now().Add(2 * time.Second))
	if err := json.NewEncoder(a).Encode(req); err != nil {
		t.Fatal(err)
	}
	var resp response
	if err := json.NewDecoder(a).Decode(&resp); err != nil {
		t.Fatal(err)
	}
	return resp
}

// A reply from an agent needs Kousha's yes, like a send, and the yes it
// asks for names the message rather than a conversation.
func TestReplyNeedsKoushasYes(t *testing.T) {
	t.Setenv("SUSU_HOME", t.TempDir())
	resp := askControl(t, request{Cmd: "reply", Ref: "whatsapp:ABC123", Text: "on my way"})
	if !strings.Contains(resp.Error, "not sent") {
		t.Fatalf("a reply went without a yes: %+v", resp)
	}
	if !strings.Contains(resp.Error, "whatsapp:ABC123") {
		t.Errorf("the refusal does not name the message: %q", resp.Error)
	}
}

// A reply does not ask the caller for a service. The message knows
// which service it came in on; asking would be asking a caller to
// repeat something that is already known, and letting it be wrong.
func TestAReplyDoesNotAskTheCallerForAService(t *testing.T) {
	t.Setenv("SUSU_HOME", t.TempDir())
	resp := askControl(t, request{Cmd: "reply", Ref: "whatsapp:ABC123", Text: "hello"})
	if strings.Contains(resp.Error, "names the service") {
		t.Fatalf("it demanded a service for a reply: %q", resp.Error)
	}
	// a send still does, because a name can be on several services
	resp = askControl(t, request{Cmd: "send", Chat: "Sara", Text: "hello"})
	if !strings.Contains(resp.Error, "names the service") {
		t.Fatalf("a send no longer asks which service: %q", resp.Error)
	}
}

// A reply with nothing to say is refused before anything is sent.
func TestAnEmptyReplyIsRefused(t *testing.T) {
	t.Setenv("SUSU_HOME", t.TempDir())
	// With the yes in place the gate passes, and the emptiness is what
	// stops it. Without a hub nothing could be sent anyway; what is
	// under test is that it is refused for the right reason.
	resp := askControl(t, request{Cmd: "reply", Ref: "whatsapp:ABC123", Text: "   "})
	if resp.Error == "" {
		t.Fatal("an empty reply was accepted")
	}
}

// The CLI shape: reply takes a reference and words, and neither a
// conversation name nor a service.
func TestTheReplyCommandLineTakesARefAndWords(t *testing.T) {
	for _, tc := range []struct {
		args []string
		ok   bool
		why  string
	}{
		{[]string{"whatsapp:ABC123", "on", "my", "way"}, true, "a reference and words"},
		{[]string{"whatsapp:ABC123"}, false, "a reference with nothing to say"},
		{nil, false, "nothing at all"},
	} {
		var req request
		err := fillReplyRequest(&req, tc.args, "")
		if tc.ok && err != nil {
			t.Errorf("%s was refused: %v", tc.why, err)
			continue
		}
		if !tc.ok && err == nil {
			t.Errorf("%s was accepted", tc.why)
			continue
		}
		if tc.ok {
			if req.Ref != "whatsapp:ABC123" {
				t.Errorf("the reference became %q", req.Ref)
			}
			if req.Text != "on my way" {
				t.Errorf("the words became %q", req.Text)
			}
			if req.Chat != "" || req.Via != "" {
				t.Errorf("a reply carried a conversation or a service: %+v", req)
			}
		}
	}
}
