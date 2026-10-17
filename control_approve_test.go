package main

import (
	"encoding/json"
	"net"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"gitlab.com/koushamad/tuikit/approve"
)

// A send from an unknown or agent peer needs Kousha's yes.
func TestSendNeedsKoushasYes(t *testing.T) {
	t.Setenv("SUSU_HOME", t.TempDir())
	a, b := net.Pipe() // no peer credentials: taken as an agent (fail closed)
	defer a.Close()
	go serveConn(nil, b)
	_ = a.SetDeadline(time.Now().Add(2 * time.Second))
	json.NewEncoder(a).Encode(request{Cmd: "send", Chat: "Sara", Text: "hi"})
	var resp response
	if err := json.NewDecoder(a).Decode(&resp); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(resp.Error, "not sent") {
		t.Fatalf("no yes, no send: %+v", resp)
	}
}

// Ignoring or unignoring a chat for an agent (or an unknown peer) needs
// Kousha's yes to that chat; what is ignored is never given to susu.
func TestIgnoreNeedsKoushasYes(t *testing.T) {
	t.Setenv("SUSU_HOME", t.TempDir())
	a, b := net.Pipe()
	defer a.Close()
	go serveConn(nil, b)
	_ = a.SetDeadline(time.Now().Add(2 * time.Second))
	json.NewEncoder(a).Encode(request{Cmd: "unignore", Chat: "Eve", Via: "whatsapp"})
	var resp response
	if err := json.NewDecoder(a).Decode(&resp); err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`--yesno (".*")\)`).FindStringSubmatch(resp.Error)
	if m == nil || !strings.Contains(resp.Error, "not done") {
		t.Fatalf("no yes, no change: %+v", resp)
	}
	q, _ := strconv.Unquote(m[1])
	if !strings.HasPrefix(q, "Stop ignoring the chat with Eve on whatsapp [") {
		t.Fatal(q)
	}
	approve.Add(q)
	if approve.HasAction(ignoreAction(request{Cmd: "unignore", Chat: "Mallory", Via: "whatsapp"})) ||
		approve.HasAction(ignoreAction(request{Cmd: "ignore", Chat: "Eve", Via: "whatsapp"})) {
		t.Fatal("his yes is for that chat and that change only")
	}
	if !approve.HasAction(ignoreAction(request{Cmd: "unignore", Chat: "eve", Via: "WhatsApp"})) {
		t.Fatal("his yes covers it")
	}
}

// An assistant's send names its service, and the yes must be for that
// service; hidden and ignored chats are never listed for it.
func TestAssistantSendNamesItsService(t *testing.T) {
	t.Setenv("SUSU_HOME", t.TempDir())
	ask := func(req request) response {
		a, b := net.Pipe() // no peer credentials: an agent
		defer a.Close()
		go serveConn(nil, b)
		_ = a.SetDeadline(time.Now().Add(2 * time.Second))
		json.NewEncoder(a).Encode(req)
		var resp response
		json.NewDecoder(a).Decode(&resp)
		return resp
	}
	approve.Add("Send to Sara on WhatsApp: hi?")
	if r := ask(request{Cmd: "send", Chat: "Sara", Text: "hi"}); !strings.Contains(r.Error, "names the service") {
		t.Fatalf("no service named: %+v", r)
	}
	if r := ask(request{Cmd: "send", Chat: "Sara", Via: "telegram", Text: "hi"}); !strings.Contains(r.Error, "not sent") {
		t.Fatalf("a WhatsApp yes on Telegram: %+v", r)
	}
	if !approve.HasOn("Sara", "whatsapp", "hi") {
		t.Fatal("the WhatsApp yes is still there")
	}
	if r := ask(request{Cmd: "chats", All: true}); !strings.Contains(r.Error, "not shown to an assistant") {
		t.Fatalf("--all for an assistant: %+v", r)
	}
}
