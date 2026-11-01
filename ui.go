package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"gitlab.com/koushamad/tuikit/cmdline"
	"gitlab.com/koushamad/tuikit/fsx"
	"gitlab.com/koushamad/tuikit/ui"
	"golang.org/x/term"

	"gitlab.com/koushamad/msgtui/core"
	"gitlab.com/koushamad/msgtui/people"
)

// The window: Messages' two columns (conversations, the conversation) for
// every service at once. vim's keys, a search as you type, the command
// line, and Messages' own: write, reply, react, and for media: download,
// open, play, save, and recording a voice note.

func runWindow() error {
	if !term.IsTerminal(int(os.Stdout.Fd())) {
		return errors.New("the window needs a terminal; see msgtui help for the commands")
	}
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	lock, err := sessionForWindow() // a background msgtui steps aside
	if err != nil {
		return err
	}
	defer lock.Close()
	mode := ui.Colors256
	switch {
	case os.Getenv("NO_COLOR") != "":
		mode = ui.ColorsOff
	case strings.Contains(os.Getenv("COLORTERM"), "truecolor") || strings.Contains(os.Getenv("COLORTERM"), "24bit"):
		mode = ui.ColorsTrue
	}
	hub := newHub(cfg)
	if err := adoptWatui(hub); err != nil {
		lock.Close()
		return err
	}
	hub.Load()
	pics := newPictures() // before the window owns the terminal
	m := newModel(cfg, hub, time.Now, mode, lipgloss.HasDarkBackground())
	m.pics = pics
	p := tea.NewProgram(m, tea.WithAltScreen(), tea.WithMouseCellMotion())
	hub.OnEvent = func(e core.Event) { p.Send(hubMsg(e)) }
	hub.Incoming = func(msg core.Message) { tellIncoming(hub, msg) }
	ctx, cancel := context.WithCancel(context.Background())
	hub.Start(ctx)
	startControl(hub) // susu and the commands use the window's connections
	_, err = p.Run()
	// Closing the window ends the reading it started, however it closed:
	// a voice must not go on from a window that is gone, and a message
	// paused here would stay held with nothing to carry it on.
	m.stopReading()
	cancel()
	hub.Close()
	return err
}

type pane int

const (
	paneList pane = iota
	paneConv
)

type popupKind int

const (
	popNone popupKind = iota
	popHelp
	popCmdline
	popOutput
	popPick
	popConfirm
)

type model struct {
	cfg   Config
	hub   *Hub
	now   func() time.Time
	mode  ui.ColorMode
	theme palette
	w, h  int

	threads []people.Thread
	shown   []people.Thread // after the filter
	sel     int
	top     int
	filter  string
	editing bool // typing the filter

	focus   pane
	open    string // the open thread's key
	msgs    []core.Message
	msgSel  int // the selected message, -1: none (the newest is in view)
	msgTop  int // scrolled up by this many lines from the bottom
	convW   int // the conversation's inner width as last drawn
	tsel    *textSel
	voice   voice  // reads words aloud, through Susu
	readID  string // the reading this window started and has not ended
	via     int    // which of the thread's chats a new message goes to
	writing bool
	input   textinput.Model
	replyTo *core.Message

	rec *recording

	states  map[core.Service]core.State
	status  string
	bad     bool
	popup   popupKind
	cmd     *cmdline.Line
	output  *outputState
	pick    *pickState
	confirm *confirmState
	helpTop int

	pendingG bool
	hits     *[]hit

	tab    int             // 0 Favourites, 1 People, 2 Groups, 3 Channels
	favs   map[string]bool // favourite conversations, by key
	pics   *pictures       // profile pictures, where the terminal draws them
	placed []placed        // the pictures of the frame being drawn
}

var tabNames = []string{"Favourites", "People", "Groups", "Channels", "Hidden", "Ignored"}

const (
	tabHidden  = 4
	tabIgnored = 5
)

func favsPath() string { return filepath.Join(dataDir(), "favourites.json") }

// favourites is the Favourites list as the notify path needs it: the keys,
// and whether the list could be read at all. A map on its own cannot tell
// "nothing is starred" from "the file is broken", and the two must not
// mean the same thing: with notify_scope = favourites a list that cannot
// be read has to mean silence, never everything.
type favourites struct {
	keys map[string]bool
	ok   bool // the list was read; no file yet counts, that is an empty list
}

// has says whether a conversation is starred. A list that could not be
// read stars nothing.
func (f favourites) has(key string) bool { return f.ok && f.keys[key] }

// any says whether anything is starred at all; false for a broken list,
// where it is not known.
func (f favourites) any() bool { return f.ok && len(f.keys) > 0 }

// loadFavs reads the Favourites file. No file yet is an empty list, not a
// failure: that is how a fresh msgtui starts, and groups are still told
// then. A file that is there but cannot be read or parsed is a failure,
// and the keys stay empty, so nothing is taken for a favourite.
func loadFavs() (favourites, error) {
	f := favourites{keys: map[string]bool{}}
	b, err := os.ReadFile(favsPath())
	if errors.Is(err, os.ErrNotExist) {
		f.ok = true
		return f, nil
	}
	if err != nil {
		return f, err
	}
	var keys []string
	if err := json.Unmarshal(b, &keys); err != nil {
		return f, fmt.Errorf("%s: %v", favsPath(), err)
	}
	for _, k := range keys {
		f.keys[k] = true
	}
	f.ok = true
	return f, nil
}

func (m *model) saveFavs() {
	var keys []string
	for k := range m.favs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	b, _ := json.Marshal(keys)
	_ = os.MkdirAll(dataDir(), 0o700)
	_ = fsx.WriteFileAtomic(favsPath(), b, 0o600) // msgtui serve reads it for each new message
}

// inTab says whether a conversation belongs to a tab.
func (m *model) inTab(t people.Thread, tab int) bool {
	hidden, ignored := loadLists()
	switch {
	case tab == tabHidden:
		return hidden[t.Key]
	case tab == tabIgnored:
		return ignored[t.Key] && !hidden[t.Key]
	case hidden[t.Key] || ignored[t.Key]:
		return false
	}
	switch tab {
	case 0:
		return m.favs[t.Key]
	case 1:
		return !t.Group()
	case 2:
		return t.Group() && !t.Channel
	}
	return t.Channel
}

// toggleFav makes the selected (or open) conversation a favourite, or not.
func (m *model) toggleFav() {
	t, ok := m.selected()
	if m.focus == paneConv {
		t, ok = m.current()
	}
	if !ok {
		return
	}
	if m.favs[t.Key] {
		delete(m.favs, t.Key)
		m.setStatus("Removed "+t.Title+" from Favourites", false)
	} else {
		m.favs[t.Key] = true
		m.setStatus("★ "+t.Title+" is a favourite", false)
	}
	m.saveFavs()
	m.applyFilter(m.keepKey())
}

// openKey opens a conversation by key, going to the tab it is in.
func (m *model) openKey(key string) tea.Cmd {
	m.filter = ""
	for _, t := range m.threads {
		if t.Key != key {
			continue
		}
		if !m.inTab(t, m.tab) {
			for tab := 1; tab < len(tabNames); tab++ {
				if m.inTab(t, tab) {
					m.tab = tab
				}
			}
		}
	}
	m.applyFilter(key)
	for i, t := range m.shown {
		if t.Key == key {
			m.sel = i
			return m.openThread()
		}
	}
	return nil
}

// toggleList hides (or ignores) the selected or open conversation, or
// brings it back.
func (m *model) toggleList(ignore bool) {
	t, ok := m.selected()
	if m.focus == paneConv {
		t, ok = m.current()
	}
	if !ok {
		return
	}
	hidden, ignored := loadLists()
	h, i := copySet(hidden), copySet(ignored)
	set, word := h, "Hidden"
	if ignore {
		set, word = i, "Ignored"
	}
	if set[t.Key] {
		delete(set, t.Key)
		m.setStatus(t.Title+" is back in its tab", false)
	} else {
		set[t.Key] = true
		m.setStatus(fmt.Sprintf("%s %s (g%s shows them); susu is not told about it", word, t.Title, strings.ToLower(word[:1])), false)
		if m.open == t.Key {
			m.open, m.focus = "", paneList
		}
	}
	if err := saveLists(h, i); err != nil {
		m.setStatus(err.Error(), true)
	}
	m.applyFilter(m.keepKey())
}

func copySet(in map[string]bool) map[string]bool {
	out := map[string]bool{}
	for k, v := range in {
		out[k] = v
	}
	return out
}

// setTab goes to a tab: the four, or Hidden and Ignored after them.
func (m *model) setTab(i int) {
	n := 4
	if m.tab >= 4 || i >= 4 {
		n = len(tabNames)
	}
	m.tab = (i + n) % n
	m.sel, m.top = 0, 0
	m.applyFilter("")
}

type hubMsg core.Event
type tickMsg time.Time
type doneMsg struct {
	note string
	err  error
}
type sentMsg struct {
	err  error
	note string
}

// readMsg is the answer to a request to read words aloud.
type readMsg struct {
	id  string
	err error
}

func newModel(cfg Config, hub *Hub, now func() time.Time, mode ui.ColorMode, dark bool) *model {
	in := textinput.New()
	in.Prompt = ""
	in.Placeholder = "Message"
	in.CharLimit = 8000
	favs, favsErr := loadFavs()
	m := &model{cfg: cfg, hub: hub, now: now, mode: mode, theme: newPalette(dark), input: in,
		msgSel: -1, hits: &[]hit{}, states: map[core.Service]core.State{}, favs: favs.keys, pics: &pictures{}, tab: 1,
		voice: newSusuVoice()}
	if len(m.favs) > 0 {
		m.tab = 0
	}
	m.refresh()
	if favsErr != nil {
		// Starring something writes the list again, so say it is broken
		// before that quietly throws the old one away.
		m.setStatus("The Favourites list could not be read: "+favsErr.Error(), true)
	}
	return m
}

func (m *model) Init() tea.Cmd { return tick() }

func tick() tea.Cmd { return tea.Tick(time.Minute, func(t time.Time) tea.Msg { return tickMsg(t) }) }

// refresh reads the threads again, keeping the selection and the open one.
func (m *model) refresh() {
	keep := ""
	if t, ok := m.selected(); ok {
		keep = t.Key
	}
	m.threads = m.hub.Threads()
	m.applyFilter(keep)
	m.loadOpen()
}

func (m *model) applyFilter(keep string) {
	q := strings.ToLower(strings.TrimSpace(m.filter))
	m.shown = m.shown[:0]
	for _, t := range m.threads {
		// a search looks in every tab
		if q == "" && !m.inTab(t, m.tab) || q != "" && !strings.Contains(strings.ToLower(t.Title), q) {
			continue
		}
		m.shown = append(m.shown, t)
	}
	m.sel = min(m.sel, max(0, len(m.shown)-1))
	for i, t := range m.shown {
		if t.Key == keep {
			m.sel = i
		}
	}
}

func (m *model) selected() (people.Thread, bool) {
	if m.sel >= 0 && m.sel < len(m.shown) {
		return m.shown[m.sel], true
	}
	return people.Thread{}, false
}

// current is the open thread.
func (m *model) current() (people.Thread, bool) {
	for _, t := range m.threads {
		if t.Key == m.open {
			return t, true
		}
	}
	return people.Thread{}, false
}

func (m *model) loadOpen() {
	t, ok := m.current()
	if !ok {
		m.msgs = nil
		return
	}
	var keepID string
	if m.msgSel >= 0 && m.msgSel < len(m.msgs) {
		keepID = m.msgs[m.msgSel].ID
	}
	m.msgs = m.hub.Messages(t)
	m.msgSel = -1
	if keepID != "" {
		for i, x := range m.msgs {
			if x.ID == keepID {
				m.msgSel = i
			}
		}
	}
	if m.msgSel < 0 {
		m.clearWords()
	}
	if m.via >= len(t.Chats) {
		m.via = 0
	}
}

// openThread opens the selected thread and marks it read.
func (m *model) openThread() tea.Cmd {
	t, ok := m.selected()
	if !ok {
		return nil
	}
	if m.open != t.Key {
		// Another conversation: what was being read from this one, and
		// the words selected in it, do not follow.
		m.stopReading()
		m.clearWords()
		m.open, m.msgSel, m.msgTop, m.via, m.replyTo = t.Key, -1, 0, 0, nil
	}
	m.loadOpen()
	m.focus = paneConv
	hub := m.hub
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		hub.MarkRead(ctx, t)
		return doneMsg{}
	}
}

func (m *model) setStatus(s string, bad bool) { m.status, m.bad = s, bad }

// --- update ---------------------------------------------------------------------

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		m.pics.resize()
	case tickMsg:
		m.hub.ReloadContacts()
		m.refresh()
		return m, tick()
	case hubMsg:
		e := core.Event(msg)
		switch e.Type {
		case core.EvStatus:
			m.states[e.Service] = e.State
			if e.State.Err != "" {
				m.setStatus(e.Service.Name()+": "+e.State.Err, true)
			}
		default:
			m.refresh()
			if e.Type == core.EvMessage && e.Message != nil && m.focus == paneConv {
				if t, ok := m.current(); ok && e.New && !e.Message.FromMe {
					for _, c := range t.Chats {
						if c.Service == e.Message.Service && c.ID == e.Message.ChatID {
							return m, m.markRead(t)
						}
					}
				}
			}
		}
	case doneMsg:
		if msg.err != nil {
			m.setStatus(msg.err.Error(), true)
		} else if msg.note != "" {
			m.setStatus(msg.note, false)
		}
		m.refresh()
	case sentMsg:
		if msg.err != nil {
			m.setStatus("Not sent: "+msg.err.Error(), true)
		} else if msg.note != "" {
			m.setStatus(msg.note, false)
		}
		m.refresh()
	case readMsg:
		if msg.err != nil {
			if m.readID == msg.id {
				m.readID = "" // it never began: nothing to clean up
			}
			m.setStatus("Not read aloud: "+msg.err.Error(), true)
		} else if m.readID == msg.id {
			m.setStatus("Reading aloud · space pauses · X stops", false)
		}
	case recDoneMsg:
		return m, m.afterRecording(msg)
	case recTickMsg:
		if m.rec != nil {
			return m, recTick()
		}
	case tea.MouseMsg:
		return m, m.mouse(msg)
	case tea.KeyMsg:
		return m, m.key(msg)
	}
	return m, nil
}

func (m *model) markRead(t people.Thread) tea.Cmd {
	hub := m.hub
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		hub.MarkRead(ctx, t)
		return doneMsg{}
	}
}

func (m *model) key(k tea.KeyMsg) tea.Cmd {
	s := k.String()
	if s == "ctrl+c" {
		return tea.Quit
	}
	switch m.popup {
	case popCmdline:
		switch res, line := m.cmd.Key(k, m); res {
		case cmdline.Run:
			m.popup = popNone
			return m.execute(line)
		case cmdline.Closed:
			m.popup = popNone
		}
		return nil
	case popHelp:
		return m.scrollKey(s, &m.helpTop, len(helpLines()))
	case popOutput:
		return m.scrollKey(s, &m.output.top, len(m.output.lines))
	case popPick:
		return m.pickKey(k)
	case popConfirm:
		c := m.confirm
		m.popup, m.confirm = popNone, nil
		if s == "y" || s == "enter" {
			return c.yes()
		}
		return nil
	}
	if m.rec != nil {
		return m.recordKey(s)
	}
	if m.writing {
		return m.writeKey(k)
	}
	if m.editing {
		return m.filterKey(k)
	}
	if m.pendingG {
		m.pendingG = false
		switch s {
		case "t": // vim's next tab
			m.setTab((m.tab + 1) % 4)
			return nil
		case "T":
			m.setTab((m.tab + 3) % 4)
			return nil
		case "h": // the hidden ones
			m.setTab(tabHidden)
			m.focus = paneList
			return nil
		case "i": // the ignored ones
			m.setTab(tabIgnored)
			m.focus = paneList
			return nil
		}
		if s == "g" {
			if m.focus == paneConv {
				m.selectMsg(0)
			} else {
				m.sel = 0
			}
			return nil
		}
	}
	switch s {
	case "q":
		return tea.Quit
	case "?":
		m.popup, m.helpTop = popHelp, 0
		return nil
	case ":":
		m.openCmdline("")
		return nil
	case "/":
		m.editing, m.focus = true, paneList
		return nil
	case "g":
		m.pendingG = true
		return nil
	case "1", "2", "3", "4":
		m.setTab(int(s[0] - '1'))
		m.focus = paneList
		return nil
	case "f":
		m.toggleFav()
		return nil
	case "H":
		m.toggleList(false)
		return nil
	case "I":
		m.toggleList(true)
		return nil
	case "tab":
		if m.focus == paneList {
			return m.openThread()
		}
		m.focus = paneList
		return nil
	}
	if m.focus == paneList {
		return m.listKey(s)
	}
	return m.convKey(k)
}

func (m *model) listKey(s string) tea.Cmd {
	switch s {
	case "j", "down":
		m.sel = min(m.sel+1, max(0, len(m.shown)-1))
	case "k", "up":
		m.sel = max(0, m.sel-1)
	case "ctrl+d", "pgdown":
		m.sel = min(m.sel+max(1, m.listRows()/4), max(0, len(m.shown)-1))
	case "ctrl+u", "pgup":
		m.sel = max(0, m.sel-max(1, m.listRows()/4))
	case "G":
		m.sel = max(0, len(m.shown)-1)
	case "enter", "l", "right":
		return m.openThread()
	case "i", "a":
		cmd := m.openThread()
		m.startWriting()
		return cmd
	case "n":
		for i := 1; i <= len(m.shown); i++ {
			j := (m.sel + i) % len(m.shown)
			if m.shown[j].Unread > 0 {
				m.sel = j
				return nil
			}
		}
		m.setStatus("No unread conversations", false)
	case "esc":
		if m.filter != "" {
			m.filter = ""
			m.applyFilter(m.keepKey())
		}
	}
	return nil
}

func (m *model) keepKey() string {
	if t, ok := m.selected(); ok {
		return t.Key
	}
	return ""
}

func (m *model) convKey(k tea.KeyMsg) tea.Cmd {
	s := k.String()
	switch s {
	case "j", "down":
		m.moveMsg(1)
	case "k", "up":
		m.moveMsg(-1)
	case "ctrl+d", "pgdown":
		m.moveMsg(5)
	case "ctrl+u", "pgup":
		m.moveMsg(-5)
	case "G", "end":
		m.msgSel, m.msgTop = -1, 0
		m.clearWords()
	case "h", "left", "esc":
		switch {
		case m.tsel != nil && s == "esc":
			m.clearWords() // the selected words go first
		case m.msgSel >= 0:
			m.msgSel, m.msgTop = -1, 0
			m.clearWords()
		default:
			m.focus = paneList
		}
	case "i", "a", "enter":
		m.startWriting()
	case "r":
		if x, ok := m.selectedMsg(); ok {
			m.replyTo = &x
			m.startWriting()
		}
	case "t":
		m.nextVia()
	case "d":
		return m.downloadSelected(false, false)
	case "o":
		return m.downloadSelected(true, false)
	case "p":
		return m.downloadSelected(false, true)
	case "S":
		return m.saveSelected()
	case "y", "super+c":
		// The selected words, or the whole message when none are. (Most
		// terminals never pass Super on; y is the key that works.)
		m.copyWords()
	case "R":
		return m.readAloud()
	case " ":
		return m.pauseReading()
	case "X", "ctrl+x":
		return m.stopReadingNow()
	case "+":
		m.openReactions()
	case "ctrl+r":
		return m.startRecording()
	case "K":
		return m.older()
	}
	return nil
}

func (m *model) older() tea.Cmd {
	t, ok := m.current()
	if !ok {
		return nil
	}
	hub := m.hub
	m.setStatus("Asking for older messages…", false)
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := hub.Older(ctx, t); err != nil {
			return doneMsg{err: err}
		}
		return doneMsg{note: "Older messages asked for; they arrive in a moment"}
	}
}

func (m *model) selectedMsg() (core.Message, bool) {
	if len(m.msgs) == 0 {
		return core.Message{}, false
	}
	i := m.msgSel
	if i < 0 {
		i = len(m.msgs) - 1
	}
	return m.msgs[i], true
}

// moveMsg selects the next or previous message (k from the newest starts
// at the newest).
func (m *model) moveMsg(d int) {
	if len(m.msgs) == 0 {
		return
	}
	if m.msgSel < 0 {
		if d > 0 {
			return
		}
		m.msgSel = len(m.msgs)
		if d == -1 {
			m.msgSel = len(m.msgs) - 1
			return
		}
	}
	m.selectMsg(m.msgSel + d)
}

func (m *model) selectMsg(i int) {
	if len(m.msgs) == 0 {
		return
	}
	i = min(max(0, i), len(m.msgs)-1)
	if i != m.msgSel {
		m.clearWords() // the selected words belong to the message they were selected in
	}
	if i == len(m.msgs)-1 && m.msgSel >= 0 && i >= m.msgSel {
		m.msgSel = i
		return
	}
	m.msgSel = i
}

// nextVia changes the service a new message goes by.
func (m *model) nextVia() {
	t, ok := m.current()
	if !ok || len(t.Chats) < 2 {
		m.setStatus("Only one way to reach this conversation", false)
		return
	}
	m.via = (m.via + 1) % len(t.Chats)
	m.setStatus("Writing by "+t.Chats[m.via].Service.Name(), false)
}

// --- writing --------------------------------------------------------------------

func (m *model) startWriting() {
	if _, ok := m.current(); !ok {
		return
	}
	m.writing = true
	m.focus = paneConv
	m.input.Focus()
}

// leaveWriting stops writing and keeps the draft, as esc does.
func (m *model) leaveWriting() {
	if !m.writing {
		return
	}
	m.writing = false
	m.input.Blur()
	if m.input.Value() == "" {
		m.replyTo = nil
	}
}

func (m *model) writeKey(k tea.KeyMsg) tea.Cmd {
	switch k.String() {
	case "esc":
		m.leaveWriting()
		return nil
	case "enter":
		text := strings.TrimSpace(m.input.Value())
		if text == "" {
			return nil
		}
		m.input.SetValue("")
		return m.send(core.Outgoing{Text: text, Kind: core.Text})
	case "ctrl+r":
		return m.startRecording()
	case "ctrl+t":
		m.nextVia()
		return nil
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(k)
	return cmd
}

// send sends to the open thread by the chosen service.
func (m *model) send(out core.Outgoing) tea.Cmd {
	t, ok := m.current()
	if !ok || len(t.Chats) == 0 {
		return nil
	}
	chat := t.Chats[min(m.via, len(t.Chats)-1)]
	if m.replyTo != nil {
		// a reply goes where the message came from
		for _, c := range t.Chats {
			if c.Service == m.replyTo.Service && c.ID == m.replyTo.ChatID {
				chat = c
			}
		}
		out.ReplyTo = m.replyTo.ID
	}
	m.replyTo = nil
	m.msgSel, m.msgTop = -1, 0
	m.clearWords()
	hub := m.hub
	what := "Sent"
	if out.Kind != core.Text && out.Kind != "" {
		what = "Sent the " + kindWord(out.Kind)
		m.setStatus("Sending the "+kindWord(out.Kind)+"…", false)
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		_, err := hub.Send(ctx, chat, out)
		if err != nil {
			return sentMsg{err: err}
		}
		if len(t.Chats) > 1 {
			what += " by " + chat.Service.Name()
		}
		return sentMsg{note: what}
	}
}

func kindWord(k core.Kind) string {
	switch k {
	case core.Photo:
		return "photo"
	case core.Video:
		return "video"
	case core.Voice:
		return "voice message"
	case core.Audio:
		return "audio"
	case core.File:
		return "file"
	}
	return string(k)
}

// sendFile sends a file of a kind (photo, video, voice, file) to the open
// thread.
func (m *model) sendFile(kind core.Kind, path string) tea.Cmd {
	if strings.HasPrefix(path, "~/") {
		home, _ := os.UserHomeDir()
		path = filepath.Join(home, path[2:])
	}
	st, err := os.Stat(path)
	if err != nil || st.IsDir() {
		m.setStatus("No file "+path, true)
		return nil
	}
	if st.Size() > 100<<20 {
		m.setStatus("The file is over 100 MB", true)
		return nil
	}
	if kind == "" {
		kind = kindOfFile(path)
	}
	return m.send(core.Outgoing{Kind: kind, Path: path})
}

func kindOfFile(path string) core.Kind {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jpg", ".jpeg", ".png", ".webp", ".heic", ".gif":
		return core.Photo
	case ".mp4", ".mov", ".m4v", ".3gp", ".webm":
		return core.Video
	case ".mp3", ".m4a", ".aac", ".wav", ".flac":
		return core.Audio
	case ".ogg", ".opus", ".oga":
		return core.Voice
	}
	return core.File
}

// --- media ----------------------------------------------------------------------

// downloadSelected downloads the selected message's media (nothing
// downloads by itself), then opens or plays it when asked.
func (m *model) downloadSelected(open, play bool) tea.Cmd {
	x, ok := m.selectedMsg()
	if !ok || x.Media == nil {
		m.setStatus("This message has nothing to download", false)
		return nil
	}
	hub := m.hub
	if x.Media.Local == "" {
		m.setStatus("Downloading the "+kindWord(x.Kind)+"…", false)
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		path, err := hub.Download(ctx, x)
		if err != nil {
			return doneMsg{err: err}
		}
		switch {
		case play:
			if err := playFile(path); err != nil {
				return doneMsg{err: err}
			}
			return doneMsg{note: "Playing (p again: stop)"}
		case open:
			if err := openFile(path); err != nil {
				return doneMsg{err: err}
			}
			return doneMsg{note: "Opened " + filepath.Base(path)}
		}
		return doneMsg{note: "Downloaded: o opens, S saves to Downloads"}
	}
}

func (m *model) saveSelected() tea.Cmd {
	x, ok := m.selectedMsg()
	if !ok || x.Media == nil {
		return nil
	}
	hub := m.hub
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		path, err := hub.Download(ctx, x)
		if err != nil {
			return doneMsg{err: err}
		}
		dst, err := copyToDownloads(path)
		if err != nil {
			return doneMsg{err: err}
		}
		return doneMsg{note: "Saved " + dst}
	}
}

func copyToDownloads(path string) (string, error) {
	home, _ := os.UserHomeDir()
	dir := filepath.Join(home, "Downloads")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	base := filepath.Base(path)
	ext := filepath.Ext(base)
	dst := filepath.Join(dir, base)
	for i := 2; ; i++ {
		f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, os.ErrExist) {
			dst = filepath.Join(dir, fmt.Sprintf("%s %d%s", strings.TrimSuffix(base, ext), i, ext))
			continue
		}
		if err != nil {
			return "", err
		}
		_, err = f.Write(data)
		f.Close()
		return dst, err
	}
}

func openFile(path string) error {
	opener := "xdg-open"
	if runtime.GOOS == "darwin" {
		opener = "open"
	}
	cmd := exec.Command(opener, path)
	cmd.Stdout, cmd.Stderr = nil, nil
	return cmd.Start()
}

var player *exec.Cmd

// playFile plays a voice note or audio (again: stops).
func playFile(path string) error {
	if player != nil && player.Process != nil && player.ProcessState == nil {
		player.Process.Kill()
		player = nil
		return nil
	}
	for _, p := range [][]string{{"mpv", "--no-video", "--really-quiet"}, {"ffplay", "-nodisp", "-autoexit", "-loglevel", "quiet"}, {"afplay"}} {
		if _, err := exec.LookPath(p[0]); err == nil {
			player = exec.Command(p[0], append(p[1:], path)...)
			if err := player.Start(); err != nil {
				return err
			}
			go player.Wait()
			return nil
		}
	}
	return errors.New("no player: install mpv (or ffmpeg)")
}

// --- reactions ------------------------------------------------------------------

var reactions = []string{"👍", "❤️", "😂", "😮", "😢", "🙏"}

func (m *model) openReactions() {
	x, ok := m.selectedMsg()
	if !ok {
		return
	}
	p := &pickState{title: "React to the message"}
	for _, r := range reactions {
		p.options = append(p.options, r)
		p.values = append(p.values, r)
	}
	if x.Reactions["me"] != "" {
		p.options = append(p.options, "remove my reaction")
		p.values = append(p.values, "")
	}
	hub := m.hub
	p.choose = func(v string) tea.Cmd {
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			return doneMsg{err: hub.React(ctx, x, v)}
		}
	}
	m.pick, m.popup = p, popPick
}

// --- filter, scroll, pick ---------------------------------------------------------

func (m *model) filterKey(k tea.KeyMsg) tea.Cmd {
	switch k.String() {
	case "esc":
		m.editing, m.filter = false, ""
	case "enter":
		m.editing = false
		return m.openThread()
	case "backspace":
		if r := []rune(m.filter); len(r) > 0 {
			m.filter = string(r[:len(r)-1])
		} else {
			m.editing = false
		}
	case "down", "ctrl+n":
		m.sel = min(m.sel+1, max(0, len(m.shown)-1))
		return nil
	case "up", "ctrl+p":
		m.sel = max(0, m.sel-1)
		return nil
	default:
		if k.Type == tea.KeySpace {
			m.filter += " "
		} else if k.Type == tea.KeyRunes {
			m.filter += string(k.Runes)
		}
	}
	m.applyFilter(m.keepKey())
	return nil
}

func (m *model) scrollKey(s string, top *int, n int) tea.Cmd {
	switch s {
	case "j", "down":
		*top = min(*top+1, max(0, n-1))
	case "k", "up":
		*top = max(0, *top-1)
	case "ctrl+d", "pgdown", " ":
		*top = min(*top+10, max(0, n-1))
	case "ctrl+u", "pgup":
		*top = max(0, *top-10)
	default:
		m.popup = popNone
	}
	return nil
}

type outputState struct {
	title string
	lines []string
	top   int
}

func (m *model) showOutput(title, text string) {
	m.output = &outputState{title: title, lines: strings.Split(text, "\n")}
	m.popup = popOutput
}

type confirmState struct {
	text, action string
	yes          func() tea.Cmd
}

type pickState struct {
	title   string
	options []string
	values  []string
	sel     int
	choose  func(string) tea.Cmd
}

func (m *model) pickKey(k tea.KeyMsg) tea.Cmd {
	p := m.pick
	switch k.String() {
	case "esc", "q":
		m.popup, m.pick = popNone, nil
	case "down", "j", "tab", "l", "right":
		p.sel = (p.sel + 1) % len(p.options)
	case "up", "k", "shift+tab", "h", "left":
		p.sel = (p.sel - 1 + len(p.options)) % len(p.options)
	case "enter", " ":
		v := p.values[p.sel]
		m.popup, m.pick = popNone, nil
		return p.choose(v)
	default:
		if r := []rune(k.String()); len(r) == 1 && r[0] >= '1' && r[0] <= '9' && int(r[0]-'1') < len(p.options) {
			v := p.values[r[0]-'1']
			m.popup, m.pick = popNone, nil
			return p.choose(v)
		}
	}
	return nil
}

func (m *model) openCmdline(text string) {
	if m.cmd == nil {
		m.cmd = cmdline.New(filepath.Join(dataDir(), "history"))
	}
	m.popup = popCmdline
	m.cmd.Open(text, m)
}
