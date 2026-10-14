package whatsapp

import (
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"

	"gitlab.com/koushamad/msgtui/core"
)

var sara = types.NewJID("31612345678", types.DefaultUserServer)

func msg(id string, at time.Time, fromMe bool, m *waE2E.Message) *events.Message {
	return &events.Message{Info: types.MessageInfo{
		MessageSource: types.MessageSource{Chat: sara, Sender: sara, IsFromMe: fromMe},
		ID:            types.MessageID(id), Timestamp: at, PushName: "Sara",
	}, Message: m}
}

func TestMessagesAndChanges(t *testing.T) {
	c := New(t.TempDir())
	evs := make(chan core.Event, 100)
	c.events = evs
	now := time.Now()
	c.handle(msg("1", now.Add(-3*time.Minute), false, &waE2E.Message{Conversation: proto.String("Hi Kousha")}))
	c.handle(msg("2", now.Add(-2*time.Minute), false, &waE2E.Message{ImageMessage: &waE2E.ImageMessage{
		Caption: proto.String("the beach"), Mimetype: proto.String("image/jpeg"), FileLength: proto.Uint64(1300000), JPEGThumbnail: []byte{1, 2}}}))
	c.handle(msg("3", now.Add(-time.Minute), false, &waE2E.Message{AudioMessage: &waE2E.AudioMessage{
		PTT: proto.Bool(true), Seconds: proto.Uint32(12), Mimetype: proto.String("audio/ogg; codecs=opus")}}))
	c.handle(msg("4", now, true, &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{
		Text: proto.String("Lovely"), ContextInfo: &waE2E.ContextInfo{StanzaID: proto.String("2"), QuotedMessage: &waE2E.Message{ImageMessage: &waE2E.ImageMessage{}}}}}))

	ms := c.Messages(sara.String())
	if len(ms) != 4 {
		t.Fatalf("%d messages", len(ms))
	}
	if ms[0].Text != "Hi Kousha" || ms[0].From.Name != "Sara" || ms[0].From.Phone != "+31612345678" || !ms[0].Unread {
		t.Fatalf("text: %+v", ms[0])
	}
	if ms[1].Kind != core.Photo || ms[1].Text != "the beach" || ms[1].Media.Size != 1300000 || len(ms[1].Media.Thumb) != 2 {
		t.Fatalf("photo: %+v", ms[1])
	}
	if ms[2].Kind != core.Voice || ms[2].Media.Duration != 12*time.Second {
		t.Fatalf("voice: %+v", ms[2])
	}
	if !ms[3].FromMe || ms[3].Reply == nil || ms[3].Reply.ID != "2" || ms[3].Reply.Text != "Photo" || ms[3].Unread {
		t.Fatalf("reply: %+v", ms[3])
	}
	ch := c.Chats()
	if len(ch) != 1 || ch[0].Unread != 3 || ch[0].With.Phone != "+31612345678" {
		t.Fatalf("chat: %+v", ch)
	}
	// new messages are told as new
	news := 0
	for len(evs) > 0 {
		if e := <-evs; e.Type == core.EvMessage && e.New {
			news++
		}
	}
	if news != 4 {
		t.Fatalf("%d new", news)
	}

	// edited, deleted, a reaction, read ticks, read on the phone
	c.handle(msg("e1", now, false, &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
		Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(), Key: &waCommon.MessageKey{ID: proto.String("1")},
		EditedMessage: &waE2E.Message{Conversation: proto.String("Hi Kousha!")}}}))
	c.handle(msg("e2", now, false, &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
		Type: waE2E.ProtocolMessage_REVOKE.Enum(), Key: &waCommon.MessageKey{ID: proto.String("3")}}}))
	c.handle(msg("e3", now, false, &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{
		Key: &waCommon.MessageKey{ID: proto.String("4")}, Text: proto.String("❤️")}}))
	c.handle(&events.Receipt{MessageSource: types.MessageSource{Chat: sara, Sender: sara}, MessageIDs: []types.MessageID{"4"}, Type: types.ReceiptTypeRead})
	c.handle(&events.Receipt{MessageSource: types.MessageSource{Chat: sara, IsFromMe: true}, MessageIDs: []types.MessageID{"1", "2"}, Type: types.ReceiptTypeRead})
	ms = c.Messages(sara.String())
	if len(ms) != 4 || ms[0].Text != "Hi Kousha!" || !ms[0].Edited || !ms[2].Deleted || ms[2].Media != nil ||
		ms[3].Reactions[sara.String()] != "❤️" || ms[3].Status != core.Read || ms[0].Unread || ms[1].Unread {
		t.Fatalf("changes: %+v", ms)
	}
	if ch := c.Chats(); ch[0].Unread != 1 {
		t.Fatalf("unread after read elsewhere: %d", ch[0].Unread)
	}

	// saved and read back
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	d := New(c.storePath[:len(c.storePath)-len("/whatsapp.json")])
	if err := d.Load(); err != nil {
		t.Fatal(err)
	}
	if got := d.Messages(sara.String()); len(got) != 4 || got[1].Media.Size != 1300000 {
		t.Fatalf("loaded: %+v", got)
	}
	if fileName(ms[1]) == "" || fileName(core.Message{Kind: core.File, Media: &core.Media{Name: "../../etc/passwd"}}) != "passwd" {
		t.Fatal("file names")
	}
}

func TestALinksPreviewIsKept(t *testing.T) {
	c := New(t.TempDir())
	c.events = make(chan core.Event, 10)
	c.handle(msg("L1", time.Now(), false, &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{
		Text: proto.String("look https://go.dev/blog"), MatchedText: proto.String("https://go.dev/blog"),
		Title: proto.String("The Go Blog"), Description: proto.String("News from the Go team"), JPEGThumbnail: []byte{0xff, 0xd8, 1}}}))
	c.handle(msg("L2", time.Now(), false, &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{
		Text: proto.String("plain https://x.com"), MatchedText: proto.String("https://x.com")}}))
	ms := c.Messages(sara.String())
	if len(ms) != 2 {
		t.Fatalf("%d messages", len(ms))
	}
	l := ms[0].Link
	if l == nil || l.URL != "https://go.dev/blog" || l.Title != "The Go Blog" || l.Description != "News from the Go team" || len(l.Thumb) != 3 {
		t.Fatalf("the preview: %+v", ms[0])
	}
	if ms[1].Link != nil {
		t.Error("a link without a preview has none")
	}
}
