package main

import (
	"os"
	"path/filepath"
	"regexp"

	"gitlab.com/koushamad/tuikit/ui"

	"gitlab.com/koushamad/msgtui/core"
)

// palette is the window's colours: tuikit's Apple ones, or, on Omarchy,
// the current theme's (as amtui), so msgtui looks like the rest of the
// desktop.
type palette struct {
	ui.Theme
	accent, sel, pop, line, muted string
	svc                           map[core.Service]string // your bubbles, per service
}

func (p palette) Accent() string { return firstOf(p.accent, p.Theme.Accent()) }
func (p palette) Sel() string    { return firstOf(p.sel, p.Theme.Sel()) }
func (p palette) Pop() string    { return firstOf(p.pop, p.Theme.Pop()) }
func (p palette) Line() string   { return firstOf(p.line, p.Theme.Line()) }

// mine is the colour of your bubbles on a service.
func (p palette) mine(s core.Service) string {
	if c := p.svc[s]; c != "" {
		return c
	}
	return mineColor(s)
}

func newPalette(dark bool) palette {
	p := palette{Theme: ui.Theme{Dark: dark}}
	home, _ := os.UserHomeDir()
	data, err := os.ReadFile(filepath.Join(home, ".local", "state", "omarchy", "current", "theme", "colors.toml"))
	if err != nil || os.Getenv("MSGTUI_THEME") == "apple" {
		return p
	}
	c := map[string]string{}
	for _, m := range regexp.MustCompile(`(?m)^\s*(\w+)\s*=\s*"(#[0-9a-fA-F]{6})"`).FindAllStringSubmatch(string(data), -1) {
		c[m[1]] = m[2]
	}
	if m := regexp.MustCompile(`(?m)^\s*mode\s*=\s*"(\w+)"`).FindStringSubmatch(string(data)); m != nil {
		p.Dark = m[1] != "light"
	}
	p.accent = c["accent"]
	p.sel = firstOf(c["selection"], c["lighter_background"])
	p.pop = firstOf(c["lighter_background"], c["dark_background"])
	p.line = c["muted"]
	p.muted = c["muted"]
	p.svc = map[core.Service]string{
		core.WhatsApp: c["green"], core.Telegram: firstOf(c["blue"], c["cyan"]),
		core.Slack: c["magenta"], core.Signal: firstOf(c["bright_blue"], c["blue"]),
	}
	return p
}

// The icons (Nerd Font, as Omarchy has); MSGTUI_ICONS=plain uses dots.
var plainIcons = os.Getenv("MSGTUI_ICONS") == "plain"

func serviceIcon(s core.Service) string {
	if plainIcons {
		return "●"
	}
	switch s {
	case core.WhatsApp:
		return "\U000F05A3"
	case core.Telegram:
		return ""
	case core.Slack:
		return "\U000F04B1"
	case core.Signal:
		return "\U000F0FCC"
	}
	return "●"
}

// tabIcon goes before a tab's name.
func tabIcon(tab int) string {
	if plainIcons {
		return map[int]string{0: "★"}[tab]
	}
	return []string{"\U000F04CE", "\U000F0004", "\U000F0849", "\U000F00E6", "\U000F0209", "\U000F0581"}[tab]
}
