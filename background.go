package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"gitlab.com/koushamad/tuikit/notify"

	"gitlab.com/koushamad/msgtui/connectors/whatsapp"
	"gitlab.com/koushamad/msgtui/core"
)

// The background: "msgtui serve" keeps every service connected with no
// window, so messages come in (and are told, with the notify setting)
// while msgtui is closed. A service like WhatsApp allows one connection,
// so one process holds them: whoever has the session lock. The window asks
// the background to step aside (a handover file), takes the lock, and lets
// it go when it closes; the background (a service started again by its
// supervisor) waits for the lock and connects again.

// stateDirOverride is for the tests.
var stateDirOverride string

func stateDir() string {
	if stateDirOverride != "" {
		return stateDirOverride
	}
	return configDir()
}

func sessionLockPath() string { return filepath.Join(stateDir(), "session.lock") }
func handoverPath() string    { return filepath.Join(stateDir(), "handover") }

func takeSession(wait bool) (*os.File, error) {
	if err := os.MkdirAll(stateDir(), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(sessionLockPath(), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	how := syscall.LOCK_EX
	if !wait {
		how |= syscall.LOCK_NB
	}
	if err := syscall.Flock(int(f.Fd()), how); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// sessionForWindow: the window's turn; a background msgtui steps aside.
func sessionForWindow() (*os.File, error) {
	if f, err := takeSession(false); err == nil {
		return f, nil
	}
	_ = os.WriteFile(handoverPath(), []byte(fmt.Sprint(os.Getpid())), 0o600)
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if f, err := takeSession(false); err == nil {
			os.Remove(handoverPath())
			return f, nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	os.Remove(handoverPath())
	return nil, errors.New("another msgtui window holds the connections; close it first")
}

// adoptWatui takes over watui's linked WhatsApp and history, once (msgtui
// replaces watui). watui must not run then, nor afterwards: its session is
// moved, and two programs on one linked device break it.
func adoptWatui(h *Hub) error {
	c, ok := h.conn(core.WhatsApp).(*whatsapp.Connector)
	if !ok || c.Linked() {
		return nil
	}
	home, _ := os.UserHomeDir()
	cfgHome := os.Getenv("XDG_CONFIG_HOME")
	if cfgHome == "" {
		cfgHome = filepath.Join(home, ".config")
	}
	dataHome := os.Getenv("XDG_DATA_HOME")
	if dataHome == "" {
		dataHome = filepath.Join(home, ".local", "share")
	}
	session := filepath.Join(cfgHome, "watui", "session.db")
	if _, err := os.Stat(session); err != nil {
		return nil // nothing to take over: msgtui links its own
	}
	// watui (its window or watui serve) holds this lock while it runs
	if f, err := os.OpenFile(filepath.Join(cfgHome, "watui", "session.lock"), os.O_CREATE|os.O_RDWR, 0o600); err == nil {
		if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
			f.Close()
			return errors.New("watui is running; stop it first (close its window, and: systemctl --user disable --now watui-serve), then msgtui takes its WhatsApp over")
		}
		defer f.Close()
	}
	moved, err := c.Adopt(session, filepath.Join(dataHome, "watui", "store.json"))
	if err != nil {
		return fmt.Errorf("taking over watui's WhatsApp: %v", err)
	}
	if moved {
		fmt.Fprintln(os.Stderr, "msgtui: WhatsApp taken over from watui (its session and history)")
	}
	return nil
}

// serve is "msgtui serve".
func serve() error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	fmt.Fprintln(os.Stderr, "msgtui serve: waiting for the connections")
	var lock *os.File
	for lock == nil {
		if lock, err = takeSession(false); err != nil {
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(2 * time.Second):
			}
		}
	}
	defer lock.Close()
	os.Remove(handoverPath())
	hub := newHub(cfg)
	if err := adoptWatui(hub); err != nil {
		return err
	}
	hub.Load()
	hub.Incoming = func(m core.Message) { tellIncoming(hub, m) }
	hub.OnEvent = func(e core.Event) {
		if e.Type == core.EvStatus {
			fmt.Fprintf(os.Stderr, "msgtui serve: %s %s %s\n", e.Service.Name(), e.State.Text, e.State.Err)
		}
	}
	sctx, cancel := context.WithCancel(ctx)
	hub.Start(sctx)
	startControl(hub)
	fmt.Fprintln(os.Stderr, "msgtui serve: running; new messages are told to", notifyName(cfg))
	defer func() {
		cancel()
		hub.Close()
	}()
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			if _, err := os.Stat(handoverPath()); err == nil {
				fmt.Fprintln(os.Stderr, "msgtui serve: the window takes the connections")
				return nil
			}
		}
	}
}

func notifyName(cfg Config) string {
	if s := strings.TrimSpace(cfg.Notify); s != "" {
		return s
	}
	return "off"
}

// tellIncoming hands a new message to the notify setting.
func tellIncoming(h *Hub, m core.Message) {
	setting := h.cfg.Notify
	if !notify.On(setting) {
		return
	}
	for _, t := range h.Threads() {
		for _, c := range t.Chats {
			if c.Service == m.Service && c.ID == m.ChatID && private(t.Key) {
				return // hidden or ignored: never told
			}
		}
	}
	who := firstOf(m.From.Name, m.From.Phone, "someone")
	where, personal := "", true
	known := false
	for _, t := range h.Threads() {
		for _, c := range t.Chats {
			if c.Service != m.Service || c.ID != m.ChatID {
				continue
			}
			if t.Group() {
				where, personal = " in "+t.Title, false
			} else {
				known = strings.HasPrefix(t.Person.ID, "card:")
				if known {
					who = t.Person.Name
				}
			}
		}
	}
	text := m.Text
	if label := mediaLabel(m); label != "" {
		text = strings.TrimSpace(label + " " + text)
	}
	ev := notify.Event{Source: "msgtui", Kind: "message", ID: string(m.Service) + ":" + m.ID,
		Title: m.Service.Name() + " message from " + who + where + ".",
		Short: who + where, Detail: who + where + ": " + text, Sender: who, Known: known, Personal: personal,
		Account: m.Service.Name(), At: time.Now(), Expires: time.Now().Add(6 * time.Hour)}
	go func() {
		if err := notify.Send(context.Background(), setting, ev); err != nil {
			fmt.Fprintln(os.Stderr, "msgtui:", err)
		}
	}()
}
