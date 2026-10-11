package main

import (
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"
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
