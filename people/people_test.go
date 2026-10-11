package people

import (
	"testing"
	"time"

	"gitlab.com/koushamad/msgtui/core"
)

func TestNormalize(t *testing.T) {
	for in, want := range map[string]string{
		"+31 6 1234 5678": "+31612345678", "0612345678": "+31612345678", "0031612345678": "+31612345678",
		"+98 912 123 4567": "+989121234567", "12": "", "(020) 123-4567": "+31201234567",
	} {
		if got := Normalize(in, "31"); got != want {
			t.Errorf("Normalize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestThreadsMergeAPersonAcrossServices(t *testing.T) {
	b := &Book{byPhone: map[string]*Person{}, byEmail: map[string]*Person{}, country: "31"}
	sara := &Person{ID: "card:sara", Name: "Sara Ahmadi", Phones: []string{"+31612345678"}, Emails: []string{"sara@icloud.com"}}
	b.Add(sara)
	now := time.Now()
	threads := b.Threads([]core.Chat{
		{Service: core.WhatsApp, ID: "31612345678@s.whatsapp.net", With: core.Handle{Service: core.WhatsApp, Phone: "+31612345678"}, Last: now.Add(-time.Hour), Unread: 1},
		{Service: core.IMessage, ID: "sara@icloud.com", With: core.Handle{Service: core.IMessage, Email: "sara@icloud.com"}, Last: now, Unread: 2},
		{Service: core.WhatsApp, ID: "fam@g.us", Group: true, Name: "Family", Last: now.Add(-2 * time.Hour)},
		{Service: core.Telegram, ID: "777", With: core.Handle{Service: core.Telegram, ID: "777", Name: "Ali"}, Name: "Ali", Last: now.Add(-3 * time.Hour)},
	})
	if len(threads) != 3 {
		t.Fatalf("%d threads: %+v", len(threads), threads)
	}
	s := threads[0]
	if s.Title != "Sara Ahmadi" || len(s.Chats) != 2 || s.Unread != 3 || s.Chats[0].Service != core.IMessage ||
		len(s.Services()) != 2 {
		t.Fatalf("sara: %+v", s)
	}
	if !threads[1].Group() || threads[1].Title != "Family" || threads[2].Title != "Ali" || threads[2].Person.ID != "handle:telegram:777" {
		t.Fatalf("others: %+v %+v", threads[1], threads[2])
	}
}
