package telegram

import (
	"testing"
	"time"

	"github.com/gotd/td/tg"

	"gitlab.com/koushamad/msgtui/core"
)

func TestConvertAndChanges(t *testing.T) {
	c := New(t.TempDir(), App{})
	c.self = 1
	c.learn([]tg.UserClass{&tg.User{ID: 7, FirstName: "Ali", LastName: "Rezaei", Phone: "31612345678", AccessHash: 99}}, nil)
	now := int(time.Now().Unix())
	key := "u7"
	text := &tg.Message{ID: 10, Date: now - 60, PeerID: &tg.PeerUser{UserID: 7}, Message: "Salam"}
	photo := &tg.Message{ID: 11, Date: now - 50, PeerID: &tg.PeerUser{UserID: 7}, Message: "look", Media: &tg.MessageMediaPhoto{
		Photo: &tg.Photo{ID: 5, AccessHash: 6, FileReference: []byte{1}, Sizes: []tg.PhotoSizeClass{
			&tg.PhotoStrippedSize{Type: "i", Bytes: []byte{9}}, &tg.PhotoSize{Type: "y", W: 1280, H: 960, Size: 200000}}}}}
	voice := &tg.Message{ID: 12, Date: now - 40, PeerID: &tg.PeerUser{UserID: 7}, Media: &tg.MessageMediaDocument{
		Document: &tg.Document{ID: 8, MimeType: "audio/ogg", Size: 9000, Attributes: []tg.DocumentAttributeClass{&tg.DocumentAttributeAudio{Voice: true, Duration: 7}}}}}
	mine := &tg.Message{ID: 13, Date: now - 30, Out: true, PeerID: &tg.PeerUser{UserID: 7}, Message: "Merci",
		ReplyTo: &tg.MessageReplyHeader{ReplyToMsgID: 10}}
	for _, m := range []*tg.Message{text, photo, voice, mine} {
		c.add(c.convert(m, key, 11, 0))
	}
	ms := c.Messages(key)
	if len(ms) != 4 {
		t.Fatalf("%d messages", len(ms))
	}
	if ms[0].From.Name != "Ali Rezaei" || ms[0].From.Phone != "+31612345678" || ms[0].Unread || ms[2].Unread == false {
		t.Fatalf("from/unread: %+v %+v", ms[0], ms[2])
	}
	if ms[1].Kind != core.Photo || ms[1].Media.Size != 200000 || ms[1].Media.Width != 1280 || len(ms[1].Media.Thumb) != 1 {
		t.Fatalf("photo: %+v", ms[1].Media)
	}
	if ms[2].Kind != core.Voice || ms[2].Media.Duration != 7*time.Second {
		t.Fatalf("voice: %+v", ms[2])
	}
	if !ms[3].FromMe || ms[3].Reply == nil || ms[3].Reply.Text != "Salam" || ms[3].Reply.From != "Ali Rezaei" || ms[3].Status != core.Sent {
		t.Fatalf("reply: %+v", ms[3])
	}
	chats := c.Chats()
	if len(chats) != 1 || chats[0].Name != "Ali Rezaei" || chats[0].With.Phone != "+31612345678" || chats[0].Group {
		t.Fatalf("chat: %+v", chats)
	}
	if p := c.peers[key]; p.Hash != 99 || p.Kind != "user" {
		t.Fatalf("peer: %+v", p)
	}
	c.readOut(key, 13)
	c.deleted("", []int{11})
	ms = c.Messages(key)
	if ms[3].Status != core.Read || !ms[1].Deleted || ms[1].Media != nil {
		t.Fatalf("after: %+v %+v", ms[3], ms[1])
	}
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	d := New(c.storePath[:len(c.storePath)-len("/telegram.json")], App{})
	if err := d.Load(); err != nil || len(d.Messages(key)) != 4 || d.peers[key].Hash != 99 {
		t.Fatalf("loaded: %v %d", err, len(d.Messages(key)))
	}
}

func TestALinksPreviewIsKept(t *testing.T) {
	c := New(t.TempDir(), App{})
	c.self = 1
	m := &tg.Message{ID: 20, Date: int(time.Now().Unix()), PeerID: &tg.PeerUser{UserID: 7}, Message: "see https://go.dev/blog",
		Media: &tg.MessageMediaWebPage{Webpage: &tg.WebPage{URL: "https://go.dev/blog", SiteName: "go.dev", Title: "The Go Blog",
			Description: "News from the Go team", Photo: &tg.Photo{Sizes: []tg.PhotoSizeClass{&tg.PhotoStrippedSize{Type: "i", Bytes: []byte{1, 20, 30, 7}}}}}}}
	x := c.convert(m, "u7", 0, 0).Message
	l := x.Link
	if x.Kind != core.Text || x.Text != "see https://go.dev/blog" || l == nil || l.Title != "The Go Blog" || l.Site != "go.dev" ||
		l.Description != "News from the Go team" || l.URL != "https://go.dev/blog" {
		t.Fatalf("the preview: %+v", x)
	}
	if len(l.Thumb) < 600 || l.Thumb[0] != 0xff || l.Thumb[1] != 0xd8 {
		t.Error("its picture is a JPEG again")
	}
	bare := &tg.Message{ID: 21, Date: int(time.Now().Unix()), PeerID: &tg.PeerUser{UserID: 7}, Message: "x.com",
		Media: &tg.MessageMediaWebPage{Webpage: &tg.WebPageEmpty{}}}
	if c.convert(bare, "u7", 0, 0).Link != nil {
		t.Error("no preview when the service had none")
	}
}
