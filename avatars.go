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
	running int
}

var avatars = &avatarCache{asked: map[string]bool{}}

// Avatar is the picture file of a thread (its newest chat's), or "".
// When there is none yet it is asked for in the background; done is
// called when one arrives.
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
	if len(t.Chats) > 0 {
		h.fetchAvatar(t.Chats[0], done)
	}
	return ""
}

func (h *Hub) fetchAvatar(ch core.Chat, done func()) {
	key := ch.Key()
	none := core.AvatarPath(avatarDir(), ch.Service, ch.ID) + ".none"
	if st, err := os.Stat(none); err == nil && time.Since(st.ModTime()) < 3*24*time.Hour {
		return
	}
	avatars.mu.Lock()
	if avatars.asked[key] || avatars.running >= 3 {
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
		}()
		if !ok {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		defer cancel()
		path, err := c.Avatar(ctx, ch.ID, avatarDir())
		switch {
		case err != nil:
			avatars.mu.Lock()
			delete(avatars.asked, key) // not connected yet: ask again later
			avatars.mu.Unlock()
		case path == "":
			_ = os.MkdirAll(avatarDir(), 0o700)
			_ = os.WriteFile(none, nil, 0o600)
		default:
			if done != nil {
				done()
			}
		}
	}()
}
