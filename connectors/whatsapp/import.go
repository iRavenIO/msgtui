package whatsapp

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"

	"gitlab.com/koushamad/msgtui/core"
)

// watui's saved store (msgtui replaces watui): chats, names and messages,
// each message with its WhatsApp form, so media still downloads.
type watuiStore struct {
	Chats map[string]struct {
		Id          string
		IsGroup     bool
		Name        string
		Unread      int
		LastMessage int64
	}
	Contacts map[string]struct {
		Id, Name, Short string
	}
	Messages map[string][]struct {
		Id, ChatId, SenderId string
		Timestamp            uint64
		FromMe, Unread       bool
		Status               int
		Raw                  []byte
	}
}

// Adopt takes over watui's linked device and what it had seen, once: the
// session file is moved (two programs must never use one device), the
// store is read. It does nothing when msgtui has its own session already.
func (c *Connector) Adopt(watuiSession, watuiStore string) (bool, error) {
	if c.Linked() {
		return false, nil
	}
	if _, err := os.Stat(watuiSession); err != nil {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(c.sessionPath), 0o700); err != nil {
		return false, err
	}
	if err := c.importStore(watuiStore); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if err := c.Save(); err != nil {
		return false, err
	}
	// The session last: once it is moved, watui is no longer linked.
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if _, err := os.Stat(watuiSession + suffix); err == nil {
			if err := os.Rename(watuiSession+suffix, c.sessionPath+suffix); err != nil {
				return false, err
			}
		}
	}
	return true, nil
}

func (c *Connector) importStore(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var f watuiStore
	if err := json.Unmarshal(data, &f); err != nil {
		return err
	}
	c.mu.Lock()
	for id, ct := range f.Contacts {
		if n := firstOf(ct.Name, ct.Short); n != "" {
			c.names[id] = n
		}
	}
	for id, ch := range f.Chats {
		x := c.chat(id)
		x.Group = ch.IsGroup
		if ch.Name != "" {
			x.Name = ch.Name
		}
		x.Unread = ch.Unread
		if ch.LastMessage > 0 {
			x.Last = time.Unix(ch.LastMessage, 0)
		}
	}
	c.dirty = true
	c.mu.Unlock()
	for chatID, msgs := range f.Messages {
		chat, err := types.ParseJID(chatID)
		if err != nil {
			continue
		}
		for _, wm := range msgs {
			if len(wm.Raw) == 0 {
				continue
			}
			raw := &waE2E.Message{}
			if proto.Unmarshal(wm.Raw, raw) != nil {
				continue
			}
			sender := chat
			if s, err := types.ParseJID(wm.SenderId); err == nil && wm.SenderId != "" {
				sender = s
			}
			info := types.MessageInfo{
				MessageSource: types.MessageSource{Chat: chat, Sender: sender, IsFromMe: wm.FromMe, IsGroup: chat.Server == types.GroupServer},
				ID:            types.MessageID(wm.Id), Timestamp: time.Unix(int64(wm.Timestamp), 0),
			}
			m, ok := c.convert(info, raw)
			if !ok {
				continue
			}
			m.Unread = wm.Unread
			if wm.FromMe {
				m.Status = core.Status(wm.Status) // watui: 1 sent, 2 delivered, 3 read, as here
			}
			c.mu.Lock()
			if _, seen := c.byID[m.ID]; !seen {
				c.byID[m.ID] = chatID
				c.messages[chatID] = append(c.messages[chatID], m)
			}
			c.mu.Unlock()
		}
	}
	c.mu.Lock()
	for id := range c.messages {
		list := c.messages[id]
		sortStored(list)
	}
	c.mu.Unlock()
	return nil
}
