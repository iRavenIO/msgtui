package signal

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"gitlab.com/koushamad/msgtui/core"
)

func TestSignal(t *testing.T) {
	now := time.Now().UnixMilli()
	var calls []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/check":
			w.WriteHeader(200)
		case "/api/v1/rpc":
			var req map[string]any
			json.NewDecoder(r.Body).Decode(&req)
			calls = append(calls, req)
			switch req["method"] {
			case "listContacts":
				fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":[{"number":"+31612345678","name":"Sara Ahmadi"}]}`)
			case "listGroups":
				fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":[{"id":"G1","name":"Family"}]}`)
			case "send":
				fmt.Fprintf(w, `{"jsonrpc":"2.0","id":1,"result":{"timestamp":%d}}`, now+5000)
			default:
				fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
			}
		case "/api/v1/events":
			w.Header().Set("Content-Type", "text/event-stream")
			for _, ev := range []string{
				fmt.Sprintf(`{"envelope":{"sourceNumber":"+31612345678","sourceName":"Sara","timestamp":%d,"dataMessage":{"timestamp":%d,"message":"Hoi!"}}}`, now, now),
				fmt.Sprintf(`{"envelope":{"sourceNumber":"+31612345678","timestamp":%d,"dataMessage":{"timestamp":%d,"message":"in the group","groupInfo":{"groupId":"G1"}}}}`, now+1, now+1),
				fmt.Sprintf(`{"envelope":{"sourceNumber":"+31612345678","timestamp":%d,"dataMessage":{"timestamp":%d,"attachments":[{"contentType":"image/jpeg","filename":"beach.jpg","id":"att1","size":1234}]}}}`, now+2, now+2),
				fmt.Sprintf(`{"envelope":{"sourceNumber":"+31600000000","timestamp":%d,"syncMessage":{"sentMessage":{"destinationNumber":"+31612345678","timestamp":%d,"message":"Hi Sara"}}}}`, now+3, now+3),
				fmt.Sprintf(`{"envelope":{"sourceNumber":"+31612345678","timestamp":%d,"dataMessage":{"timestamp":%d,"reaction":{"emoji":"❤️","targetAuthorNumber":"+31600000000","targetSentTimestamp":%d}}}}`, now+4, now+4, now+3),
				fmt.Sprintf(`{"envelope":{"sourceNumber":"+31612345678","timestamp":%d,"receiptMessage":{"isRead":true,"timestamps":[%d]}}}`, now+5, now+3),
			} {
				fmt.Fprintf(w, "event:receive\ndata:%s\n\n", ev)
			}
		}
	}))
	defer srv.Close()
	att := t.TempDir()
	os.WriteFile(att+"/att1", []byte("jpeg"), 0o600)
	t.Setenv("SIGNAL_CLI_ATTACHMENTS", att)
	// the connector's own goroutines (saving, the daemon) may still write
	// for a moment after the test: its folder goes once they have stopped
	dir, err := os.MkdirTemp("", "signal-test-")
	if err != nil {
		t.Fatal(err)
	}
	c := New(dir, "+31600000000")
	c.URL = srv.URL
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	t.Cleanup(func() {
		cancel()
		time.Sleep(300 * time.Millisecond)
		os.RemoveAll(dir)
	})
	go c.Start(ctx, make(chan core.Event, 1000))
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && len(c.Messages("+31612345678")) < 3 {
		time.Sleep(20 * time.Millisecond)
	}
	ms := c.Messages("+31612345678")
	if len(ms) != 3 || ms[0].Text != "Hoi!" || ms[0].From.Name != "Sara Ahmadi" || ms[1].Kind != core.Photo || !ms[2].FromMe {
		t.Fatalf("messages: %+v", ms)
	}
	if ms[2].Reactions["+31612345678"] != "❤️" || ms[2].Status != core.Read {
		t.Fatalf("reaction/receipt: %+v", ms[2])
	}
	g := c.Messages("group:G1")
	if len(g) != 1 || g[0].Text != "in the group" {
		t.Fatalf("group: %+v", g)
	}
	chats := c.Chats()
	names := []string{}
	for _, ch := range chats {
		names = append(names, ch.Name)
	}
	if strings.Join(names, ",") != "Sara Ahmadi,Family" && strings.Join(names, ",") != "Family,Sara Ahmadi" {
		t.Fatalf("chats: %v", names)
	}
	path, err := c.Download(ctx, ms[1], t.TempDir())
	if b, _ := os.ReadFile(path); err != nil || string(b) != "jpeg" {
		t.Fatalf("download: %v %q", err, b)
	}
	if _, err := c.Send(ctx, "+31612345678", core.Outgoing{Text: "Tot zo", ReplyTo: ms[2].ID}); err != nil {
		t.Fatal(err)
	}
	last := calls[len(calls)-1]
	p := last["params"].(map[string]any)
	if last["method"] != "send" || p["message"] != "Tot zo" || p["quoteAuthor"] != "+31600000000" {
		t.Fatalf("send: %+v", last)
	}
	if err := c.React(ctx, "group:G1", g[0].ID, "👍"); err != nil {
		t.Fatal(err)
	}
	if p := calls[len(calls)-1]["params"].(map[string]any); p["groupId"] != "G1" || p["emoji"] != "👍" {
		t.Fatalf("react: %+v", p)
	}
}
