package slack

import (
	"testing"

	"github.com/slack-go/slack"
	"github.com/slack-go/slack/slackevents"

	"gitlab.com/koushamad/msgtui/core"
)

func TestSlackMessages(t *testing.T) {
	c := New(t.TempDir(), "iRaven", "", "")
	c.self = "UME"
	c.users["U1"] = person{Name: "Sara Ahmadi", Email: "sara@iraven.io"}
	c.chat("D1").With = core.Handle{Service: core.Slack, ID: "U1"}
	if got := slackText("Hi <@U1>, see <https://x.io|the doc> &amp; <#C1|general> <!here>", c.names()); got != "Hi @Sara Ahmadi, see the doc (https://x.io) & #general @here" {
		t.Fatalf("text: %q", got)
	}
	c.messageEvent(&slackevents.MessageEvent{Channel: "D1", User: "U1", Text: "Hello", TimeStamp: "1760000000.000100"})
	c.messageEvent(&slackevents.MessageEvent{Channel: "D1", User: "UME", Text: "Hi!", TimeStamp: "1760000001.000100", ThreadTimeStamp: "1760000000.000100"})
	c.messageEvent(&slackevents.MessageEvent{Channel: "D1", SubType: "channel_join", User: "U2", TimeStamp: "1760000002.0"})
	c.messageEvent(&slackevents.MessageEvent{Channel: "D1", User: "U1", TimeStamp: "1760000003.0", SubType: "file_share",
		Message: &slack.Msg{User: "U1", Timestamp: "1760000003.0", Files: []slack.File{{Name: "plan.pdf", Mimetype: "application/pdf", Size: 2048, URLPrivateDownload: "https://files/plan.pdf"}}}})
	c.reaction("D1", "1760000001.000100", "U1", "+1", true)
	ms := c.Messages("D1")
	if len(ms) != 3 {
		t.Fatalf("%d messages: %+v", len(ms), ms)
	}
	if ms[0].From.Name != "Sara Ahmadi" || !ms[0].Unread || ms[1].FromMe != true || ms[1].Reply == nil || ms[1].Reply.Text != "Hello" {
		t.Fatalf("messages: %+v", ms)
	}
	if ms[1].Reactions["U1"] != "👍" {
		t.Fatalf("reaction: %+v", ms[1].Reactions)
	}
	if ms[2].Kind != core.File || ms[2].Media.Name != "plan.pdf" || c.fileURLs["D1/1760000003.0"] == "" {
		t.Fatalf("file: %+v", ms[2])
	}
	c.messageEvent(&slackevents.MessageEvent{Channel: "D1", SubType: "message_deleted", DeletedTimeStamp: "1760000000.000100"})
	if !c.Messages("D1")[0].Deleted {
		t.Fatal("not deleted")
	}
	if ch := c.Chats(); len(ch) != 1 || ch[0].Unread != 2 || ch[0].Account != "iRaven" {
		t.Fatalf("chats: %+v", ch)
	}
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
}
