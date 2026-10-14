// Package core is the one model every messaging service is turned into,
// and the interface a service's connector meets. The window, the store,
// people and the commands know only this package.
package core

import (
	"context"
	"time"
)

// Service names a messaging service.
type Service string

const (
	WhatsApp Service = "whatsapp"
	Telegram Service = "telegram"
	IMessage Service = "imessage"
	Slack    Service = "slack"
	Signal   Service = "signal"
)

// Name is the service as people say it.
func (s Service) Name() string {
	switch s {
	case WhatsApp:
		return "WhatsApp"
	case Telegram:
		return "Telegram"
	case IMessage:
		return "iMessage"
	case Slack:
		return "Slack"
	case Signal:
		return "Signal"
	}
	return string(s)
}

// Color is the service's own colour, for its small mark.
func (s Service) Color() string {
	switch s {
	case WhatsApp:
		return "#25D366"
	case Telegram:
		return "#2AABEE"
	case IMessage:
		return "#0A84FF"
	case Slack:
		return "#E01E5A"
	case Signal:
		return "#3A76F0"
	}
	return "#8E8E93"
}

// Handle is someone on one service.
type Handle struct {
	Service Service `json:"service"`
	ID      string  `json:"id"`              // the service's own: a JID, a user ID, an address
	Name    string  `json:"name,omitempty"`  // as the service names them
	Phone   string  `json:"phone,omitempty"` // E.164, when the service knows it
	Email   string  `json:"email,omitempty"`
}

// Key is unique across services.
func (h Handle) Key() string { return string(h.Service) + ":" + h.ID }

// Chat is a conversation on one service: with one person, or a group.
type Chat struct {
	Service Service   `json:"service"`
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Group   bool      `json:"group,omitempty"`
	Channel bool      `json:"channel,omitempty"` // a broadcast channel (only some write)
	With    Handle    `json:"with,omitempty"`    // the other person, when not a group
	Unread  int       `json:"unread,omitempty"`
	Last    time.Time `json:"last,omitempty"`
	Muted   bool      `json:"muted,omitempty"`
	Account string    `json:"account,omitempty"` // which of our accounts, when there are several
}

// Key is unique across services.
func (c Chat) Key() string { return string(c.Service) + ":" + c.ID }

// Kind of message.
type Kind string

const (
	Text     Kind = "text"
	Photo    Kind = "photo"
	Video    Kind = "video"
	Voice    Kind = "voice" // a voice note
	Audio    Kind = "audio"
	File     Kind = "file"
	Sticker  Kind = "sticker"
	Location Kind = "location"
	Contact  Kind = "contact"
	Notice   Kind = "notice" // someone joined, the subject changed ...
)

// Media is what a message carries besides its text. It is downloaded only
// when the person asks.
type Media struct {
	Mime     string        `json:"mime,omitempty"`
	Name     string        `json:"name,omitempty"`
	Size     int64         `json:"size,omitempty"`
	Duration time.Duration `json:"duration,omitempty"`
	Width    int           `json:"width,omitempty"`
	Height   int           `json:"height,omitempty"`
	Thumb    []byte        `json:"thumb,omitempty"` // a small JPEG the service sent along
	Local    string        `json:"local,omitempty"` // the file, once downloaded
}

// Link is the preview of a link in a message, as the sender's app made it
// and the service carried it: nothing is fetched from the web for it.
type Link struct {
	URL         string `json:"url,omitempty"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	Site        string `json:"site,omitempty"`
	Thumb       []byte `json:"thumb,omitempty"` // a small JPEG
}

// Quote is the message a reply answers.
type Quote struct {
	ID   string `json:"id"`
	From string `json:"from,omitempty"`
	Text string `json:"text,omitempty"`
}

// Status of one of our own messages.
type Status int

const (
	Pending Status = iota
	Sent
	Delivered
	Read
	Failed
)

// Message is one message, from any service.
type Message struct {
	Service   Service           `json:"service"`
	ChatID    string            `json:"chat"`
	ID        string            `json:"id"`
	From      Handle            `json:"from"`
	FromMe    bool              `json:"from_me,omitempty"`
	Time      time.Time         `json:"time"`
	Kind      Kind              `json:"kind"`
	Text      string            `json:"text,omitempty"`
	Media     *Media            `json:"media,omitempty"`
	Link      *Link             `json:"link,omitempty"` // the preview the service sent with a link
	Reply     *Quote            `json:"reply,omitempty"`
	Forwarded bool              `json:"forwarded,omitempty"`
	Edited    bool              `json:"edited,omitempty"`
	Deleted   bool              `json:"deleted,omitempty"`
	Status    Status            `json:"status,omitempty"`
	Reactions map[string]string `json:"reactions,omitempty"` // who -> emoji
	Unread    bool              `json:"unread,omitempty"`
}

// ChatKey is the key of its chat.
func (m Message) ChatKey() string { return string(m.Service) + ":" + m.ChatID }

// Outgoing is what to send: text, or a file of a kind, maybe as a reply.
type Outgoing struct {
	Text    string
	Kind    Kind   // Text, Photo, Video, Voice, Audio, File
	Path    string // the file to send
	ReplyTo string // a message ID
	// Duration of a voice note or audio, when known
	Duration time.Duration
}

// EventType of what a connector reports.
type EventType int

const (
	EvMessage EventType = iota // a new message (or one changed: edited, deleted, reacted)
	EvChats                    // the list of chats changed
	EvStatus                   // connected, offline, needs linking ...
	EvHistory                  // older messages arrived for a chat
)

// Event is what a connector tells the app.
type Event struct {
	Type    EventType
	Service Service
	Message *Message
	New     bool // a message that has just come (not history, not a change)
	ChatID  string
	State   State
}

// State of a connector.
type State struct {
	Connected bool
	Text      string // what to show: "connected", "offline", "scan the code" ...
	QR        string // a code to scan to link, when linking
	Err       string
}

// Avatars is a connector that can fetch profile pictures: the picture of a
// chat (a person's, a group's, a channel's) saved as a file in dir; "" when
// it has none.
type Avatars interface {
	Avatar(ctx context.Context, chatID, dir string) (string, error)
}

// Connector is one service.
type Connector interface {
	Service() Service
	// Start connects and reports on events until ctx ends.
	Start(ctx context.Context, events chan<- Event) error
	// Chats are the conversations, newest first.
	Chats() []Chat
	// Messages of a chat, oldest first.
	Messages(chatID string) []Message
	// Older asks for messages before the oldest known (they come as EvHistory).
	Older(ctx context.Context, chatID string) error
	Send(ctx context.Context, chatID string, out Outgoing) (Message, error)
	// Download saves a message's media into dir and returns the file.
	Download(ctx context.Context, m Message, dir string) (string, error)
	MarkRead(ctx context.Context, chatID string) error
	// Handles are everyone the service knows by name (its contacts).
	Handles() []Handle
	State() State
	// Close saves what must survive and disconnects.
	Close() error
}
