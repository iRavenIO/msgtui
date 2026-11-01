package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gitlab.com/koushamad/tuikit/fsx"
	"gitlab.com/koushamad/tuikit/notify"
)

// The config file: ~/.config/msgtui/config, "key = value" lines.

// notify_scope: which conversations are told to the notify setting.
const (
	scopeFavourites = "favourites" // only the Favourites, whatever kind they are
	scopePeople     = "people"     // every person, plus favourite groups and channels
	scopeAll        = "all"        // everything that is not hidden or ignored
)

type Config struct {
	Notify  string // tell new messages: off, susu, or a command
	Country string // the calling code for numbers written without one
	Enter   string // "send" (enter sends, alt-enter a new line) or "newline"
	Signal  string // the linked Signal number (msgtui login signal)
	// NotifyScope: which conversations the notify setting hears about;
	// people by default, which is what msgtui did before the setting
	NotifyScope string
	// Desktop also shows a desktop notification (notify-send) for the same
	// messages that are told to the notify setting; off by default
	Desktop bool
	// Avatars fetches and shows profile pictures (on by default)
	Avatars bool
	// Pictures shows photo previews by itself; off (the default), only
	// what you download (d, o, p) is shown
	Pictures bool
}

var configKeys = map[string]string{
	"notify":       "what new messages are told to: off, susu, or a command",
	"notify_scope": "which conversations are told: favourites (only starred ones), people (default: every person, plus starred groups and channels), all (everything not hidden or ignored)",
	"desktop":      "on: also show a desktop notification (notify-send) for the messages notify tells; off (default)",
	"country":      "the calling code for local numbers in the contacts (31 for the Netherlands)",
	"signal":       "the linked Signal number (msgtui login signal sets it)",
	"avatars":      "on (default): fetch and show profile pictures; off: monograms only",
	"pictures":     "on: show photo previews by themselves; off (default): only photos you download",
}

func configDir() string  { return fsx.ConfigDir("msgtui") }
func configPath() string { return filepath.Join(configDir(), "config") }
func dataDir() string    { return fsx.DataDir("msgtui") }
func mediaDir() string   { return filepath.Join(dataDir(), "media") }

func loadConfig() (Config, error) {
	cfg := Config{Country: "31", Avatars: true, NotifyScope: scopePeople}
	f, err := os.Open(configPath())
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, _ := strings.Cut(line, "=")
		if err := cfg.set(strings.TrimSpace(k), strings.TrimSpace(v)); err != nil {
			return cfg, fmt.Errorf("%s line %d: %v", configPath(), n, err)
		}
	}
	return cfg, sc.Err()
}

func (c *Config) set(key, val string) error {
	switch key {
	case "notify":
		if err := notify.Valid(val); err != nil {
			return err
		}
		c.Notify = val
	case "notify_scope":
		switch v := strings.ToLower(strings.TrimSpace(val)); v {
		case "":
			c.NotifyScope = scopePeople
		case scopeFavourites, scopePeople, scopeAll:
			c.NotifyScope = v
		default:
			return fmt.Errorf("notify_scope is %s, %s or %s, not %q", scopeFavourites, scopePeople, scopeAll, val)
		}
	case "country":
		v := strings.TrimPrefix(val, "+")
		for _, r := range v {
			if r < '0' || r > '9' {
				return fmt.Errorf("country is a calling code like 31, not %q", val)
			}
		}
		c.Country = v
	case "signal":
		c.Signal = val
	case "avatars", "pictures", "desktop":
		var on bool
		switch strings.ToLower(val) {
		case "on", "yes", "true", "1":
			on = true
		case "off", "no", "false", "0", "":
		default:
			return fmt.Errorf("%s is on or off, not %q", key, val)
		}
		switch key {
		case "avatars":
			c.Avatars = on
		case "desktop":
			c.Desktop = on
		default:
			c.Pictures = on
		}
	default:
		return fmt.Errorf("unknown setting %q", key)
	}
	return nil
}

// notifyScope is the scope a config asks for. An unset one is people: the
// behaviour msgtui had before the setting existed, so an upgrade changes
// nothing for anyone.
func notifyScope(cfg Config) string {
	if s := strings.ToLower(strings.TrimSpace(cfg.NotifyScope)); s != "" {
		return s
	}
	return scopePeople
}

func setConfigValue(key, val string) error {
	if _, ok := configKeys[key]; !ok {
		return fmt.Errorf("unknown setting %q", key)
	}
	probe := Config{}
	if err := probe.set(key, val); err != nil {
		return err
	}
	data, _ := os.ReadFile(configPath())
	var out []string
	for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		if k, _, ok := strings.Cut(line, "="); ok && strings.TrimSpace(k) == key {
			continue
		}
		if line != "" {
			out = append(out, line)
		}
	}
	if val != "" {
		out = append(out, key+" = "+val)
	}
	if err := os.MkdirAll(configDir(), 0o700); err != nil {
		return err
	}
	return fsx.WriteFileAtomic(configPath(), []byte(strings.Join(out, "\n")+"\n"), 0o600)
}
