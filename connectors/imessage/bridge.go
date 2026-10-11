package imessage

import (
	"bytes"
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite" // pure Go SQLite

	"gitlab.com/koushamad/msgtui/core"
)

// The bridge runs on the Mac, where Messages is: it reads Messages'
// database (~/Library/Messages/chat.db, which needs Full Disk Access) and
// sends through the Messages app (AppleScript), and answers msgtui over
// HTTP with a token. It never changes the database.

// Bridge serves one Mac's Messages.
type Bridge struct {
	DB    string // chat.db
	Token string

	mu     sync.Mutex
	db     *sql.DB
	signal string          // the linked Signal account, when signal-cli runs
	cols   map[string]bool // message's columns (they differ by macOS version)
}

// apple time: nanoseconds (or, before High Sierra, seconds) since 2001.
var appleEpoch = time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)

func appleTime(v int64) time.Time {
	if v == 0 {
		return time.Time{}
	}
	if v > 1e12 {
		return appleEpoch.Add(time.Duration(v))
	}
	return appleEpoch.Add(time.Duration(v) * time.Second)
}

func (b *Bridge) open() (*sql.DB, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.db != nil {
		return b.db, nil
	}
	if _, err := os.Stat(b.DB); err != nil {
		return nil, fmt.Errorf("Messages' database cannot be read (%v): give the terminal Full Disk Access in System Settings > Privacy & Security", err)
	}
	db, err := sql.Open("sqlite", "file:"+b.DB+"?mode=ro&_pragma=busy_timeout(3000)")
	if err != nil {
		return nil, err
	}
	rows, err := db.Query("PRAGMA table_info(message)")
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("Messages' database cannot be read: give the terminal Full Disk Access (%v)", err)
	}
	b.cols = map[string]bool{}
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull, pk int
		var def any
		if rows.Scan(&cid, &name, &typ, &notnull, &def, &pk) == nil {
			b.cols[name] = true
		}
	}
	rows.Close()
	b.db = db
	return db, nil
}

func (b *Bridge) col(name, fallback string) string {
	if b.cols[name] {
		return "m." + name
	}
	return fallback
}

// Serve answers on addr until ctx ends.
func (b *Bridge) Serve(ctx context.Context, addr string) error {
	if _, err := b.open(); err != nil {
		return err
	}
	srv := &http.Server{Addr: addr, Handler: muxOf(b), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		srv.Close()
	}()
	err := srv.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func muxOf(b *Bridge) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/chats", b.auth(b.chats))
	mux.HandleFunc("/v1/messages", b.auth(b.messages))
	mux.HandleFunc("/v1/updates", b.auth(b.updates))
	mux.HandleFunc("/v1/send", b.auth(b.send))
	mux.HandleFunc("/v1/attachment", b.auth(b.attachment))
	mux.HandleFunc("/v1/ping", b.auth(func(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, "ok") }))
	b.signalRoutes(mux)
	return mux
}

func (b *Bridge) auth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if b.Token == "" || subtle.ConstantTimeCompare([]byte(got), []byte(b.Token)) != 1 {
			http.Error(w, "not allowed", http.StatusUnauthorized)
			return
		}
		h(w, r)
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, err error) {
	http.Error(w, err.Error(), http.StatusInternalServerError)
}

// --- chats ---------------------------------------------------------------------

func (b *Bridge) chats(w http.ResponseWriter, r *http.Request) {
	db, err := b.open()
	if err != nil {
		fail(w, err)
		return
	}
	rows, err := db.Query(`
		SELECT c.ROWID, c.guid, COALESCE(c.chat_identifier,''), COALESCE(c.display_name,''), COALESCE(c.style,0),
		       COALESCE(c.service_name,''),
		       (SELECT MAX(m.date) FROM message m JOIN chat_message_join j ON j.message_id = m.ROWID WHERE j.chat_id = c.ROWID),
		       (SELECT COUNT(*) FROM message m JOIN chat_message_join j ON j.message_id = m.ROWID
		          WHERE j.chat_id = c.ROWID AND m.is_read = 0 AND m.is_from_me = 0 AND COALESCE(m.associated_message_type,0) = 0)
		FROM chat c`)
	if err != nil {
		fail(w, err)
		return
	}
	defer rows.Close()
	var out []core.Chat
	for rows.Next() {
		var id int64
		var guid, ident, name, service string
		var style int
		var last sql.NullInt64
		var unread int
		if err := rows.Scan(&id, &guid, &ident, &name, &style, &service, &last, &unread); err != nil {
			continue
		}
		if !last.Valid {
			continue
		}
		ch := core.Chat{Service: core.IMessage, ID: guid, Name: name, Group: style == 43, Unread: unread, Last: appleTime(last.Int64)}
		if !ch.Group {
			ch.With = handleOf(ident)
			if ch.Name == "" {
				ch.Name = ident
			}
		}
		if strings.EqualFold(service, "SMS") {
			ch.Account = "SMS"
		}
		out = append(out, ch)
	}
	writeJSON(w, out)
}

func handleOf(ident string) core.Handle {
	h := core.Handle{Service: core.IMessage, ID: ident}
	if strings.Contains(ident, "@") {
		h.Email = strings.ToLower(ident)
	} else if strings.HasPrefix(ident, "+") || strings.IndexFunc(ident, func(r rune) bool { return r < '0' || r > '9' }) < 0 {
		h.Phone = ident
	}
	return h
}

// --- messages ------------------------------------------------------------------

// Wire is a message as the bridge sends it: the core message, its row (to
// page and to follow), and what it changes (a reaction).
type Wire struct {
	core.Message
	Row    int64  `json:"row"`
	Target string `json:"target,omitempty"` // a reaction's message
	Remove bool   `json:"remove,omitempty"` // a reaction taken back
	Attach int64  `json:"attach,omitempty"` // the attachment's row, for /v1/attachment
}

func (b *Bridge) query(where string, args ...any) ([]Wire, error) {
	db, err := b.open()
	if err != nil {
		return nil, err
	}
	q := `
		SELECT m.ROWID, m.guid, COALESCE(m.text,''), m.attributedBody, m.date, m.is_from_me,
		       COALESCE(h.id,''), COALESCE(m.is_read,0), COALESCE(m.is_delivered,0), COALESCE(m.date_read,0),
		       COALESCE(m.associated_message_type,0), COALESCE(m.associated_message_guid,''),
		       ` + b.col("thread_originator_guid", "''") + `, ` + b.col("date_edited", "0") + `, ` + b.col("date_retracted", "0") + `,
		       ` + b.col("is_audio_message", "0") + `, c.guid, COALESCE(m.cache_has_attachments,0)
		FROM message m
		JOIN chat_message_join j ON j.message_id = m.ROWID
		JOIN chat c ON c.ROWID = j.chat_id
		LEFT JOIN handle h ON h.ROWID = m.handle_id
		WHERE ` + where
	rows, err := db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Wire
	for rows.Next() {
		var row, date, dateRead, edited, retracted int64
		var guid, text, sender, assocGUID, thread, chat string
		var body []byte
		var fromMe, read, delivered, assocType, audio, hasAtt int
		if err := rows.Scan(&row, &guid, &text, &body, &date, &fromMe, &sender, &read, &delivered, &dateRead,
			&assocType, &assocGUID, &thread, &edited, &retracted, &audio, &chat, &hasAtt); err != nil {
			continue
		}
		if text == "" && len(body) > 0 {
			text = attributedText(body)
		}
		text = strings.ReplaceAll(text, "￼", "") // the attachment's place
		m := core.Message{Service: core.IMessage, ChatID: chat, ID: guid, FromMe: fromMe == 1, Time: appleTime(date),
			Kind: core.Text, Text: strings.TrimSpace(text), Unread: fromMe == 0 && read == 0, Edited: edited > 0, Deleted: retracted > 0}
		if !m.FromMe {
			m.From = handleOf(sender)
		}
		switch {
		case m.FromMe && dateRead > 0:
			m.Status = core.Read
		case m.FromMe && delivered == 1:
			m.Status = core.Delivered
		case m.FromMe:
			m.Status = core.Sent
		}
		if thread != "" {
			m.Reply = &core.Quote{ID: thread}
		}
		wire := Wire{Message: m, Row: row}
		if assocType >= 2000 && assocType < 4000 {
			wire.Target = assocGUID
			if i := strings.LastIndex(assocGUID, "/"); i >= 0 {
				wire.Target = assocGUID[i+1:]
			} else {
				wire.Target = strings.TrimPrefix(assocGUID, "bp:")
			}
			wire.Remove = assocType >= 3000
			wire.Text = tapback(assocType % 1000)
		}
		if hasAtt == 1 {
			b.attach(&wire, row, audio == 1)
		}
		out = append(out, wire)
	}
	return out, rows.Err()
}

// tapback is a reaction as an emoji.
func tapback(t int) string {
	return map[int]string{0: "❤️", 1: "👍", 2: "👎", 3: "😂", 4: "‼️", 5: "❓"}[t]
}

func (b *Bridge) attach(w *Wire, row int64, audio bool) {
	db, _ := b.open()
	r := db.QueryRow(`SELECT a.ROWID, COALESCE(a.mime_type,''), COALESCE(a.total_bytes,0), COALESCE(a.transfer_name,''), COALESCE(a.filename,'')
		FROM attachment a JOIN message_attachment_join j ON j.attachment_id = a.ROWID WHERE j.message_id = ? LIMIT 1`, row)
	var id, size int64
	var mt, name, file string
	if r.Scan(&id, &mt, &size, &name, &file) != nil {
		return
	}
	w.Media = &core.Media{Mime: mt, Size: size, Name: name}
	switch {
	case audio:
		w.Kind = core.Voice
	case strings.HasPrefix(mt, "image/"):
		w.Kind = core.Photo
	case strings.HasPrefix(mt, "video/"):
		w.Kind = core.Video
	case strings.HasPrefix(mt, "audio/"):
		w.Kind = core.Audio
	default:
		w.Kind = core.File
	}
	w.Media.Name = firstNonEmpty(name, filepath.Base(file))
	w.Attach = id
}

func firstNonEmpty(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return ""
}

// attributedText reads the text out of an NSAttributedString in
// "typedstream" form (where newer macOS keeps a message's text).
func attributedText(b []byte) string {
	i := bytes.Index(b, []byte("NSString"))
	if i < 0 {
		return ""
	}
	b = b[i+len("NSString"):]
	j := bytes.IndexByte(b, 0x2B) // '+': a string follows
	if j < 0 || j+1 >= len(b) {
		return ""
	}
	b = b[j+1:]
	n := int(b[0])
	b = b[1:]
	switch n {
	case 0x81:
		if len(b) < 2 {
			return ""
		}
		n = int(b[0]) | int(b[1])<<8
		b = b[2:]
	case 0x82:
		if len(b) < 4 {
			return ""
		}
		n = int(b[0]) | int(b[1])<<8 | int(b[2])<<16 | int(b[3])<<24
		b = b[4:]
	}
	if n > len(b) {
		n = len(b)
	}
	return string(b[:n])
}

func (b *Bridge) messages(w http.ResponseWriter, r *http.Request) {
	chat := r.URL.Query().Get("chat")
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
	if before <= 0 {
		before = 1 << 62
	}
	out, err := b.query("c.guid = ? AND m.ROWID < ? ORDER BY m.ROWID DESC LIMIT ?", chat, before, limit)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, out)
}

// updates waits (up to wait seconds) for messages after the row since,
// and gives them; also messages read or edited since then.
func (b *Bridge) updates(w http.ResponseWriter, r *http.Request) {
	since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
	wait, _ := strconv.Atoi(r.URL.Query().Get("wait"))
	if wait <= 0 || wait > 50 {
		wait = 25
	}
	deadline := time.Now().Add(time.Duration(wait) * time.Second)
	for {
		out, err := b.query("m.ROWID > ? ORDER BY m.ROWID LIMIT 300", since)
		if err != nil {
			fail(w, err)
			return
		}
		if len(out) > 0 || time.Now().After(deadline) || r.Context().Err() != nil {
			if out == nil {
				out = []Wire{}
			}
			writeJSON(w, out)
			return
		}
		time.Sleep(time.Second)
	}
}

func (b *Bridge) attachment(w http.ResponseWriter, r *http.Request) {
	db, err := b.open()
	if err != nil {
		fail(w, err)
		return
	}
	var file string
	if err := db.QueryRow("SELECT COALESCE(filename,'') FROM attachment WHERE ROWID = ?", r.URL.Query().Get("id")).Scan(&file); err != nil || file == "" {
		http.Error(w, "no such attachment", http.StatusNotFound)
		return
	}
	if strings.HasPrefix(file, "~/") {
		home, _ := os.UserHomeDir()
		file = filepath.Join(home, file[2:])
	}
	http.ServeFile(w, r, file)
}

// --- sending -------------------------------------------------------------------

// runScript runs AppleScript with two arguments; replaced in the tests.
var runScript = func(ctx context.Context, script, arg1, arg2 string) ([]byte, error) {
	return exec.CommandContext(ctx, "osascript", "-e", "on run argv", "-e", script, "-e", "end run", arg1, arg2).CombinedOutput()
}

type sendRequest struct {
	Chat string `json:"chat"` // a chat's guid
	To   string `json:"to"`   // or a phone number / address, for a new chat
	Text string `json:"text"`
	Name string `json:"name,omitempty"` // a file's name (the body after the JSON line)
}

func (b *Bridge) send(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST", http.StatusMethodNotAllowed)
		return
	}
	var req sendRequest
	if err := json.Unmarshal([]byte(r.URL.Query().Get("q")), &req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	target := `chat id (item 2 of argv)`
	ref := req.Chat
	if ref == "" {
		target = `participant (item 2 of argv) of (1st account whose service type = iMessage)`
		ref = req.To
	}
	var script, arg string
	if req.Name != "" {
		// Messages sends files from a folder it may read: Pictures
		home, _ := os.UserHomeDir()
		dir := filepath.Join(home, "Pictures", "msgtui")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			fail(w, err)
			return
		}
		path := filepath.Join(dir, fmt.Sprintf("%d-%s", time.Now().UnixNano(), filepath.Base(req.Name)))
		f, err := os.Create(path)
		if err != nil {
			fail(w, err)
			return
		}
		_, err = io.Copy(f, io.LimitReader(r.Body, 100<<20))
		f.Close()
		if err != nil {
			fail(w, err)
			return
		}
		script, arg = `tell application "Messages" to send (POSIX file (item 1 of argv)) to `+target, path
	} else {
		script, arg = `tell application "Messages" to send (item 1 of argv) to `+target, req.Text
	}
	out, err := runScript(r.Context(), script, arg, ref)
	if err != nil {
		http.Error(w, "Messages did not send it: "+strings.TrimSpace(string(out)), http.StatusBadGateway)
		return
	}
	writeJSON(w, map[string]bool{"sent": true})
}
