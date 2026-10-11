package main

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"time"

	"gitlab.com/koushamad/msgtui/core"
	"gitlab.com/koushamad/msgtui/people"
)

// Profile pictures: fetched from each service once (and again after a
// week), kept in the data folder; a chat without one is remembered for a
// few days so it is not asked again and again.

func avatarDir() string { return filepath.Join(dataDir(), "avatars") }

type avatarCache struct {
	mu      sync.Mutex
	asked   map[string]bool
	failed  map[string]time.Time // asked and it failed (not connected yet ...)
	running int
}

var avatars = &avatarCache{asked: map[string]bool{}, failed: map[string]time.Time{}}

// Avatar is the picture file of a thread (the first of its chats that has
// one), or "". Those not fetched yet are asked for in the background, each
// chat in turn; done is called after each answer, so the window looks
// again.
func (h *Hub) Avatar(t people.Thread, done func()) string {
	for _, ch := range t.Chats {
		path := core.AvatarPath(avatarDir(), ch.Service, ch.ID)
		if st, err := os.Stat(path); err == nil && st.Size() > 0 {
			if time.Since(st.ModTime()) > 7*24*time.Hour {
				h.fetchAvatar(ch, done)
			}
			return path
		}
	}
	for _, ch := range t.Chats {
		if !hasNone(ch) {
			h.fetchAvatar(ch, done)
			break
		}
	}
	return ""
}

func nonePath(ch core.Chat) string { return core.AvatarPath(avatarDir(), ch.Service, ch.ID) + ".none" }

// hasNone: the service said lately that this chat has no picture.
func hasNone(ch core.Chat) bool {
	st, err := os.Stat(nonePath(ch))
	return err == nil && time.Since(st.ModTime()) < 3*24*time.Hour
}

func (h *Hub) fetchAvatar(ch core.Chat, done func()) {
	key := ch.Key()
	if hasNone(ch) {
		return
	}
	avatars.mu.Lock()
	if avatars.asked[key] || avatars.running >= 4 || time.Since(avatars.failed[key]) < 2*time.Minute {
		avatars.mu.Unlock()
		return
	}
	avatars.asked[key] = true
	avatars.running++
	avatars.mu.Unlock()
	c, ok := h.connFor(ch.Service, ch.ID).(core.Avatars)
	go func() {
		defer func() {
			avatars.mu.Lock()
			avatars.running--
			avatars.mu.Unlock()
			if done != nil {
				done() // look again: the next pictures are asked for then
			}
		}()
		if !ok {
			_ = os.MkdirAll(avatarDir(), 0o700)
			_ = os.WriteFile(nonePath(ch), nil, 0o600)
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		defer cancel()
		path, err := c.Avatar(ctx, ch.ID, avatarDir())
		switch {
		case err != nil:
			avatars.mu.Lock()
			delete(avatars.asked, key)
			avatars.failed[key] = time.Now()
			avatars.mu.Unlock()
		case path == "":
			_ = os.MkdirAll(avatarDir(), 0o700)
			_ = os.WriteFile(nonePath(ch), nil, 0o600)
		}
	}()
}
