package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"gitlab.com/koushamad/tuikit/cmdline"

	"gitlab.com/koushamad/msgtui/core"
)

// The window's command line (: as in vim), the same as the other tools'.

var windowCommands = [][2]string{
	{"open NAME", "open a conversation (the menu lists them)"},
	{"photo PATH", "send a photo (the menu lists files)"},
	{"video PATH", "send a video"},
	{"file PATH", "send a file"},
	{"voice", "record a voice message (also ctrl-r)"},
	{"read", "mark the conversation read"},
	{"older", "ask for older messages (also K)"},
	{"via SERVICE", "write by this service"},
	{"set KEY VALUE", "a setting: notify, country"},
	{"help", "every key (also ?)"},
	{"q", "quit"},
}

var fileCommands = map[string]core.Kind{"photo": core.Photo, "video": core.Video, "file": core.File, "audio": core.Audio}

func (m *model) Suggest(l *cmdline.Line) ([]cmdline.Suggestion, int) {
	word, from, _, fields := l.Word()
	if len(fields) == 0 || len(fields) == 1 && word != "" {
		var opts []cmdline.Suggestion
		for _, c := range windowCommands {
			n := strings.Fields(c[0])[0]
			opts = append(opts, cmdline.Suggestion{Insert: n, Label: n, Detail: c[1]})
		}
		return cmdline.Match(opts, word), from
	}
	name := strings.ToLower(fields[0])
	before := l.Before()
	start := len([]rune(fields[0])) + 1
	rest := strings.TrimSpace(string([]rune(before)[min(start, len([]rune(before))):]))
	switch {
	case name == "open":
		if _, taken := l.Picked[strings.Trim(rest, `"`)]; taken && strings.HasSuffix(before, " ") {
			return nil, from
		}
		return m.threadSuggestions(rest), start
	case fileCommands[name] != "":
		return fileSuggestions(strings.Trim(rest, `"`)), start
	case name == "via":
		t, _ := m.current()
		var opts []cmdline.Suggestion
		for _, c := range t.Chats {
			opts = append(opts, cmdline.Suggestion{Insert: string(c.Service), Label: c.Service.Name(), Color: c.Service.Color()})
		}
		return cmdline.Match(opts, word), from
	case name == "set" && len(fields) <= 2:
		var opts []cmdline.Suggestion
		for k, d := range configKeys {
			opts = append(opts, cmdline.Suggestion{Insert: k, Label: k, Detail: d})
		}
		return cmdline.Match(opts, word), from
	}
	return nil, from
}

func (m *model) threadSuggestions(q string) []cmdline.Suggestion {
	lq := strings.ToLower(strings.Trim(q, `"`))
	var first, then []cmdline.Suggestion
	for _, t := range m.threads {
		lt := strings.ToLower(t.Title)
		ins := t.Title
		if strings.ContainsAny(ins, ` "'`) {
			ins = `"` + strings.ReplaceAll(ins, `"`, `\"`) + `"`
		}
		var svc []string
		for _, s := range t.Services() {
			svc = append(svc, s.Name())
		}
		sg := cmdline.Suggestion{Insert: ins, Label: t.Title, Detail: strings.Join(svc, ", "), ID: t.Key}
		switch {
		case lq == "" || strings.HasPrefix(lt, lq):
			first = append(first, sg)
		case strings.Contains(lt, lq):
			then = append(then, sg)
		}
	}
	out := append(first, then...)
	if len(out) > 200 {
		out = out[:200]
	}
	return out
}

func fileSuggestions(typed string) []cmdline.Suggestion {
	path := typed
	if strings.HasPrefix(path, "~/") {
		home, _ := os.UserHomeDir()
		path = filepath.Join(home, path[2:])
	}
	dir, base := filepath.Split(path)
	shown, _ := filepath.Split(typed)
	if dir == "" {
		dir, shown = ".", ""
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []cmdline.Suggestion
	for _, e := range entries {
		n := e.Name()
		if strings.HasPrefix(n, ".") && !strings.HasPrefix(base, ".") || !strings.HasPrefix(strings.ToLower(n), strings.ToLower(base)) {
			continue
		}
		ins, label := shown+n, n
		if e.IsDir() {
			ins += "/"
			label += "/"
		}
		if strings.ContainsAny(ins, ` "'`) {
			ins = `"` + ins + `"`
		}
		out = append(out, cmdline.Suggestion{Insert: ins, Label: label})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Label < out[j].Label })
	return out
}

func (m *model) Hint(text string) string {
	f := strings.Fields(text)
	if len(f) == 0 {
		return "a command: open, photo, video, file, voice, read, help ...  (tab or ↑↓ choose, enter takes)"
	}
	for _, c := range windowCommands {
		if strings.Fields(c[0])[0] == strings.ToLower(f[0]) {
			return c[0] + ": " + c[1]
		}
	}
	return ""
}

func (m *model) execute(line string) tea.Cmd {
	args, err := cmdline.SplitArgs(line)
	if err != nil || len(args) == 0 {
		if err != nil {
			m.setStatus(err.Error(), true)
		}
		return nil
	}
	name, rest := strings.ToLower(args[0]), args[1:]
	arg := strings.Join(rest, " ")
	switch name {
	case "q", "quit", "x", "wq":
		return tea.Quit
	case "help", "h", "?":
		m.popup, m.helpTop = popHelp, 0
		return nil
	case "open", "o", "chat":
		key, ok := m.cmd.Picked[arg]
		for i, t := range m.shown {
			if (ok && t.Key == key) || (!ok && strings.EqualFold(t.Title, arg)) {
				m.sel = i
				return m.openThread()
			}
		}
		m.filter = ""
		m.applyFilter("")
		for i, t := range m.shown {
			if (ok && t.Key == key) || (!ok && strings.EqualFold(t.Title, arg)) {
				m.sel = i
				return m.openThread()
			}
		}
		if s := m.threadSuggestions(arg); len(s) == 1 {
			for i, t := range m.shown {
				if t.Key == s[0].ID {
					m.sel = i
					return m.openThread()
				}
			}
		}
		m.setStatus("No conversation "+arg, true)
		return nil
	case "voice":
		return m.startRecording()
	case "read":
		if t, ok := m.current(); ok {
			return m.markRead(t)
		}
		return nil
	case "older":
		return m.older()
	case "via":
		t, ok := m.current()
		if !ok {
			return nil
		}
		for i, c := range t.Chats {
			if strings.EqualFold(string(c.Service), arg) || strings.EqualFold(c.Service.Name(), arg) {
				m.via = i
				m.setStatus("Writing by "+c.Service.Name(), false)
				return nil
			}
		}
		m.setStatus(t.Title+" is not on "+arg, true)
		return nil
	case "set":
		if len(rest) < 1 {
			m.setStatus("set KEY VALUE", true)
			return nil
		}
		if err := setConfigValue(rest[0], strings.Join(rest[1:], " ")); err != nil {
			m.setStatus(err.Error(), true)
			return nil
		}
		if cfg, err := loadConfig(); err == nil {
			m.cfg, m.hub.cfg = cfg, cfg
		}
		m.setStatus("Set "+rest[0], false)
		return nil
	}
	if kind, ok := fileCommands[name]; ok {
		if arg == "" {
			m.setStatus(fmt.Sprintf(":%s PATH (tab lists files)", name), true)
			return nil
		}
		return m.sendFile(kind, arg)
	}
	if n, err := strconv.Atoi(name); err == nil && n > 0 && n <= len(m.shown) {
		m.sel = n - 1
		return m.openThread()
	}
	m.setStatus(fmt.Sprintf("no command %q; :help lists them", name), true)
	return nil
}
