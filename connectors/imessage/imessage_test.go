package imessage

import (
	"context"
	"database/sql"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gitlab.com/koushamad/msgtui/core"
)

// a Messages database with the parts the bridge reads
func fakeDB(t *testing.T) (string, *sql.DB) {
	path := filepath.Join(t.TempDir(), "chat.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE handle (ROWID INTEGER PRIMARY KEY, id TEXT, service TEXT)`,
		`CREATE TABLE chat (ROWID INTEGER PRIMARY KEY, guid TEXT, chat_identifier TEXT, display_name TEXT, style INTEGER, service_name TEXT)`,
		`CREATE TABLE message (ROWID INTEGER PRIMARY KEY, guid TEXT, text TEXT, attributedBody BLOB, date INTEGER, is_from_me INTEGER,
			handle_id INTEGER, is_read INTEGER, is_delivered INTEGER, date_read INTEGER, associated_message_type INTEGER,
			associated_message_guid TEXT, thread_originator_guid TEXT, date_edited INTEGER, date_retracted INTEGER,
			is_audio_message INTEGER, cache_has_attachments INTEGER)`,
		`CREATE TABLE chat_message_join (chat_id INTEGER, message_id INTEGER)`,
		`CREATE TABLE attachment (ROWID INTEGER PRIMARY KEY, filename TEXT, mime_type TEXT, total_bytes INTEGER, transfer_name TEXT)`,
		`CREATE TABLE message_attachment_join (message_id INTEGER, attachment_id INTEGER)`,
		`INSERT INTO handle VALUES (1, '+31612345678', 'iMessage')`,
		`INSERT INTO chat VALUES (1, 'iMessage;-;+31612345678', '+31612345678', '', 45, 'iMessage')`,
		`INSERT INTO chat VALUES (2, 'iMessage;+;chat123', 'chat123', 'Family', 43, 'iMessage')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
	return path, db
}

func appleNS(t time.Time) int64 { return int64(t.Sub(appleEpoch)) }

func addMsg(t *testing.T, db *sql.DB, row int, chat int, guid, text string, body []byte, at time.Time, fromMe, read int, assocType int, assoc, thread string, att int) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO message VALUES (?,?,?,?,?,?,1,?,1,0,?,?,?,0,0,0,?)`, row, guid, text, body, appleNS(at), fromMe, read, assocType, assoc, thread, att)
	if err != nil {
		t.Fatal(err)
	}
	db.Exec(`INSERT INTO chat_message_join VALUES (?,?)`, chat, row)
}

func TestBridgeAndConnector(t *testing.T) {
	path, db := fakeDB(t)
	now := time.Now().Add(-time.Hour)
	// newer macOS keeps the text only in attributedBody
	body := append([]byte("streamtyped\x81\xe8\x03\x84\x01@\x84\x84\x84\x12NSAttributedString\x00\x84\x84\x08NSObject\x00\x85\x92\x84\x84\x84\x08NSString\x01\x94\x84\x01+"), append([]byte{byte(len("Hoi Kousha"))}, []byte("Hoi Kousha")...)...)
	addMsg(t, db, 1, 1, "G1", "", body, now, 0, 1, 0, "", "", 0)
	addMsg(t, db, 2, 1, "G2", "Dinner tonight?", nil, now.Add(time.Minute), 0, 0, 0, "", "", 0)
	addMsg(t, db, 3, 1, "G3", "Yes!", nil, now.Add(2*time.Minute), 1, 1, 0, "", "G2", 0)
	addMsg(t, db, 4, 1, "G4", "", nil, now.Add(3*time.Minute), 0, 0, 2000, "p:0/G3", "", 0)
	addMsg(t, db, 5, 2, "G5", "￼", nil, now.Add(4*time.Minute), 0, 0, 0, "", "", 1)
	photo := filepath.Join(t.TempDir(), "IMG_1.heic")
	os.WriteFile(photo, []byte("heic"), 0o600)
	db.Exec(`INSERT INTO attachment VALUES (1, ?, 'image/heic', 4, 'IMG_1.heic')`, photo)
	db.Exec(`INSERT INTO message_attachment_join VALUES (5, 1)`)

	var sent [][3]string
	runScript = func(ctx context.Context, script, a, b string) ([]byte, error) {
		sent = append(sent, [3]string{script, a, b})
		return nil, nil
	}
	br := &Bridge{DB: path, Token: "secret"}
	if _, err := br.open(); err != nil {
		t.Fatal(err)
	}
	mux := httptest.NewServer(nil)
	mux.Close()
	srv := httptest.NewServer(muxOf(br))
	defer srv.Close()

	// a wrong token is refused
	bad := New(t.TempDir(), srv.URL, "nope")
	if err := bad.Ping(context.Background()); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("wrong token: %v", err)
	}
	c := New(t.TempDir(), srv.URL, "secret")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := c.refreshChats(ctx, true); err != nil {
		t.Fatal(err)
	}
	chats := c.Chats()
	if len(chats) != 2 || chats[0].Name != "Family" || !chats[0].Group || chats[1].With.Phone != "+31612345678" || chats[1].Unread != 1 {
		t.Fatalf("chats: %+v", chats)
	}
	ms := c.Messages("iMessage;-;+31612345678")
	if len(ms) != 3 || ms[0].Text != "Hoi Kousha" || ms[1].Text != "Dinner tonight?" || !ms[1].Unread {
		t.Fatalf("messages: %+v", ms)
	}
	if ms[2].Reply == nil || ms[2].Reply.Text != "Dinner tonight?" || ms[2].Reactions["+31612345678"] != "❤️" || !ms[2].FromMe {
		t.Fatalf("reply and tapback: %+v", ms[2])
	}
	fam := c.Messages("iMessage;+;chat123")
	if len(fam) != 1 || fam[0].Kind != core.Photo || fam[0].Media.Name != "IMG_1.heic" || fam[0].Text != "" {
		t.Fatalf("photo: %+v", fam)
	}
	got, err := c.Download(ctx, fam[0], t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(got); string(b) != "heic" {
		t.Fatalf("download: %q", b)
	}

	// a new message comes through the long poll
	c.since = 5
	addMsg(t, db, 6, 1, "G6", "See you at 8", nil, time.Now(), 0, 0, 0, "", "", 0)
	if err := c.poll(ctx); err != nil {
		t.Fatal(err)
	}
	if ms := c.Messages("iMessage;-;+31612345678"); len(ms) != 4 || ms[3].Text != "See you at 8" {
		t.Fatalf("after poll: %+v", ms)
	}

	// sending goes to Messages by AppleScript
	if _, err := c.Send(ctx, "iMessage;-;+31612345678", core.Outgoing{Text: "Great", Kind: core.Text}); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 1 || sent[0][1] != "Great" || sent[0][2] != "iMessage;-;+31612345678" || !strings.Contains(sent[0][0], "chat id") {
		t.Fatalf("sent: %+v", sent)
	}
}
