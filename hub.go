package main

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"gitlab.com/koushamad/msgtui/connectors/imessage"
	"gitlab.com/koushamad/msgtui/connectors/signal"
	"gitlab.com/koushamad/msgtui/connectors/telegram"
	"gitlab.com/koushamad/msgtui/connectors/whatsapp"
	"gitlab.com/koushamad/msgtui/core"
	"gitlab.com/koushamad/msgtui/people"
)

// The hub runs the services' connectors, joins their chats into threads
// with the contacts, and passes their events on (to the window, and new
// messages to the notify setting).

type Hub struct {
	cfg   Config
	conns []core.Connector

	mu   sync.Mutex
	book *people.Book

	events   chan core.Event
	OnEvent  func(core.Event)   // the window's
	Incoming func(core.Message) // a message that has just come
}

func newHub(cfg Config) *Hub {
	h := &Hub{cfg: cfg, events: make(chan core.Event, 256)}
	h.conns = []core.Connector{whatsapp.New(dataDir()), telegram.New(dataDir(), telegramApp()),
		imessage.New(dataDir(), cfg.IMessage, imessageToken(cfg.IMessage)),
		signal.New(dataDir(), cfg.IMessage, imessageToken(cfg.IMessage))}
	for _, s := range slackConnectors() {
		h.conns = append(h.conns, s)
	}
	h.book = people.Load(cfg.Country)
	return h
}

// Load reads what every service saw before, without connecting.
func (h *Hub) Load() {
	for _, c := range h.conns {
		if l, ok := c.(interface{ Load() error }); ok {
			_ = l.Load()
		}
	}
}

// Start connects every service and passes events on until ctx ends.
func (h *Hub) Start(ctx context.Context) {
	for _, c := range h.conns {
		go func(c core.Connector) {
			if err := c.Start(ctx, h.events); err != nil && ctx.Err() == nil {
				h.events <- core.Event{Type: core.EvStatus, Service: c.Service(), State: core.State{Text: "stopped", Err: err.Error()}}
			}
		}(c)
	}
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case e := <-h.events:
				if e.Type == core.EvMessage && e.New && e.Message != nil && !e.Message.FromMe && h.Incoming != nil {
					h.Incoming(*e.Message)
				}
				if h.OnEvent != nil {
					h.OnEvent(e)
				}
			}
		}
	}()
}

func (h *Hub) Close() {
	for _, c := range h.conns {
		_ = c.Close()
	}
}

func (h *Hub) conn(s core.Service) core.Connector {
	for _, c := range h.conns {
		if c.Service() == s {
			return c
		}
	}
	return nil
}

// connFor is the connector a chat belongs to (Slack has one per workspace).
func (h *Hub) connFor(s core.Service, chatID string) core.Connector {
	var first core.Connector
	for _, c := range h.conns {
		if c.Service() != s {
			continue
		}
		if first == nil {
			first = c
		}
		for _, ch := range c.Chats() {
			if ch.ID == chatID {
				return c
			}
		}
	}
	return first
}

// ReloadContacts reads the contacts again (contui may have changed them).
func (h *Hub) ReloadContacts() {
	b := people.Load(h.cfg.Country)
	h.mu.Lock()
	h.book = b
	h.mu.Unlock()
}

// Threads is the conversation list, newest first.
func (h *Hub) Threads() []people.Thread {
	var chats []core.Chat
	for _, c := range h.conns {
		chats = append(chats, c.Chats()...)
	}
	h.mu.Lock()
	b := h.book
	h.mu.Unlock()
	return b.Threads(chats)
}

// Messages of a thread from all its chats, oldest first.
func (h *Hub) Messages(t people.Thread) []core.Message {
	var out []core.Message
	for _, ch := range t.Chats {
		if c := h.connFor(ch.Service, ch.ID); c != nil {
			out = append(out, c.Messages(ch.ID)...)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Time.Before(out[j].Time) })
	return out
}

func (h *Hub) Send(ctx context.Context, chat core.Chat, out core.Outgoing) (core.Message, error) {
	c := h.connFor(chat.Service, chat.ID)
	if c == nil {
		return core.Message{}, fmt.Errorf("%s is not set up", chat.Service.Name())
	}
	return c.Send(ctx, chat.ID, out)
}

func (h *Hub) Download(ctx context.Context, m core.Message) (string, error) {
	c := h.connFor(m.Service, m.ChatID)
	if c == nil {
		return "", errors.New("the service of this message is not set up")
	}
	return c.Download(ctx, m, mediaDir())
}

func (h *Hub) MarkRead(ctx context.Context, t people.Thread) {
	for _, ch := range t.Chats {
		if ch.Unread == 0 {
			continue
		}
		if c := h.connFor(ch.Service, ch.ID); c != nil {
			_ = c.MarkRead(ctx, ch.ID)
		}
	}
}

func (h *Hub) Older(ctx context.Context, t people.Thread) error {
	var last error
	for _, ch := range t.Chats {
		if c := h.connFor(ch.Service, ch.ID); c != nil {
			if err := c.Older(ctx, ch.ID); err != nil {
				last = err
			}
		}
	}
	return last
}

func (h *Hub) React(ctx context.Context, m core.Message, emoji string) error {
	c := h.connFor(m.Service, m.ChatID)
	r, ok := c.(interface {
		React(ctx context.Context, chatID, msgID, emoji string) error
	})
	if !ok {
		return fmt.Errorf("%s has no reactions here yet", m.Service.Name())
	}
	return r.React(ctx, m.ChatID, m.ID, emoji)
}

// States of every service.
func (h *Hub) States() map[core.Service]core.State {
	out := map[core.Service]core.State{}
	for _, c := range h.conns {
		out[c.Service()] = c.State()
	}
	return out
}

// whenLabel is a time as the list shows it.
func whenLabel(t, now time.Time) string {
	t = t.In(now.Location())
	y1, m1, d1 := t.Date()
	y2, m2, d2 := now.Date()
	switch {
	case t.IsZero():
		return ""
	case y1 == y2 && m1 == m2 && d1 == d2:
		return t.Format("15:04")
	case now.Sub(t) < 48*time.Hour && now.AddDate(0, 0, -1).Day() == d1:
		return "Yesterday"
	case now.Sub(t) < 6*24*time.Hour:
		return t.Format("Monday")
	case y1 == y2:
		return t.Format("2 Jan")
	}
	return t.Format("02-01-2006")
}
