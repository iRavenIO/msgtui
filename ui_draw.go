package main

import (
	"fmt"
	"hash/fnv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/mattn/go-runewidth"
	qrcode "github.com/skip2/go-qrcode"
	"gitlab.com/koushamad/tuikit/ui"

	"gitlab.com/koushamad/msgtui/core"
	"gitlab.com/koushamad/msgtui/people"
)

// Drawing, as Messages lays it out: conversations on the left (name, time,
// the last message, a dot per service), the conversation on the right as
// bubbles, and a line to write at the bottom.

type hitKind int

const (
	hitThread hitKind = iota
	hitTab
	hitMessage
	hitPopup
)

type hit struct {
	x, y, w, h int
	kind       hitKind
	index      int
	// For a message's line: which of its words this is (1-based, 0: not
	// words), and the screen column the words start at.
	tline, tx int
}

func (m *model) addHit(h hit) { *m.hits = append(*m.hits, h) }

func (m *model) narrow() bool { return m.w < 90 }

func (m *model) listW() int {
	if m.narrow() {
		return m.w
	}
	return min(46, max(36, m.w/3))
}

func (m *model) listRows() int { return max(1, m.h-3) }

func (m *model) View() string {
	*m.hits = (*m.hits)[:0]
	m.placed = m.placed[:0]
	if m.w == 0 || m.h == 0 {
		return ""
	}
	cv := ui.NewCanvas(m.w, m.h)
	if m.w < 40 || m.h < 12 {
		cv.Text(0, 0, "msgtui needs a window of at least 40x12.", ui.Style{}, m.w)
		return cv.Render(m.mode)
	}
	lw := m.listW()
	m.drawToolbar(cv)
	if !m.narrow() || m.focus == paneList {
		listW := lw
		if m.narrow() {
			listW = m.w
		}
		m.panel(cv, 0, 1, listW, m.h-2, "Conversations", "", m.focus == paneList)
		m.drawList(cv, 1, 2, listW-2, m.h-4)
	}
	if !m.narrow() {
		m.drawConversation(cv, lw, 1, m.w-lw, m.h-2)
	} else if m.focus == paneConv {
		m.drawConversation(cv, 0, 1, m.w, m.h-2)
	}
	m.drawStatus(cv)
	switch m.popup {
	case popHelp:
		m.drawHelp(cv)
	case popOutput:
		m.drawOutput(cv)
	case popPick:
		m.drawPick(cv)
	case popConfirm:
		m.drawConfirm(cv)
	case popCmdline:
		m.cmd.Draw(cv, m.theme.Pop(), m.theme.Sel())
	}
	out := cv.Render(m.mode)
	if m.popup == popNone {
		out = m.pics.overlay(out, m.placed)
	}
	return out
}

func (m *model) drawToolbar(cv *ui.Canvas) {
	unread := 0
	for _, t := range m.threads {
		if t.Unread > 0 && !t.Muted && !private(t.Key) {
			unread++
		}
	}
	n := cv.Text(1, 0, "Messages", ui.Style{Bold: true}, 20)
	if unread > 0 {
		cv.Text(n+3, 0, fmt.Sprintf("%d unread", unread), ui.Style{Faint: true}, 20)
	}
	search := "⌕ Search  /"
	st := ui.Style{Faint: true}
	if m.editing || m.filter != "" {
		search = "⌕ " + m.filter
		if m.editing {
			search += "▏"
		}
		st = ui.Style{BG: m.theme.Sel()}
	}
	w := min(m.listW()-2, 30)
	if !m.narrow() {
		cv.Fill(m.listW()-w-1, 0, w, 1, st)
		cv.Text(m.listW()-w, 0, search, st, w-1)
	}
	// each service's state, on the right
	x := m.w - 1
	for _, s := range []core.Service{core.Signal, core.Slack, core.Telegram, core.WhatsApp} {
		state, known := m.states[s]
		if !known || strings.HasPrefix(state.Text, "not linked") || strings.HasPrefix(state.Text, "not set up") {
			continue // a service that is not linked is not shown
		}
		label := s.Name()
		dot := ui.Style{FG: m.theme.mine(s)}
		if !state.Connected {
			dot = ui.Style{FG: m.theme.Line()}
			if state.Text != "" {
				label += " · " + state.Text
			}
		}
		x -= runewidth.StringWidth(label) + 2
		cv.Text(x, 0, serviceIcon(s), dot, 1)
		cv.Text(x+2, 0, label, ui.Style{Faint: true}, m.w-x-2)
	}
}

// lastLine is the newest message of a thread, as the list shows it.
func (m *model) lastLine(t people.Thread) string {
	var last core.Message
	found := false
	for _, ch := range t.Chats {
		c := m.hub.connFor(ch.Service, ch.ID)
		if c == nil {
			continue
		}
		ms := c.Messages(ch.ID)
		if n := len(ms); n > 0 && (!found || ms[n-1].Time.After(last.Time)) {
			last, found = ms[n-1], true
		}
	}
	if !found {
		return ""
	}
	s := summary(last)
	if last.FromMe {
		s = "You: " + s
	} else if t.Group() && last.From.Name != "" {
		s = firstWord(last.From.Name) + ": " + s
	}
	return s
}

func firstWord(s string) string {
	if f := strings.Fields(s); len(f) > 0 {
		return f[0]
	}
	return s
}

// summary is a message in one line.
func summary(x core.Message) string {
	if x.Deleted {
		return "This message was deleted"
	}
	label := mediaLabel(x)
	text := strings.Join(strings.Fields(x.Text), " ")
	switch {
	case label != "" && text != "":
		return label + " · " + text
	case label != "":
		return label
	}
	return text
}

// mediaLabel: "📷 Photo", "🎤 Voice message 0:12" ...
func mediaLabel(x core.Message) string {
	icon, word := "", ""
	switch x.Kind {
	case core.Photo:
		icon, word = "📷", "Photo"
	case core.Video:
		icon, word = "🎬", "Video"
	case core.Voice:
		icon, word = "🎤", "Voice message"
	case core.Audio:
		icon, word = "🎵", "Audio"
	case core.File:
		icon, word = "📄", "File"
		if x.Media != nil && x.Media.Name != "" {
			word = x.Media.Name
		}
	case core.Sticker:
		icon, word = "🏷", "Sticker"
	case core.Location:
		return "📍 Location"
	case core.Contact:
		return "👤 Contact"
	default:
		return ""
	}
	s := icon + " " + word
	if x.Media != nil && x.Media.Duration > 0 {
		s += " " + clock(x.Media.Duration)
	}
	return s
}

func clock(d time.Duration) string {
	s := int(d.Seconds())
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

func size(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", n>>10)
	case n > 0:
		return fmt.Sprintf("%d bytes", n)
	}
	return ""
}

func statusTick(s core.Status) string {
	switch s {
	case core.Pending:
		return "◷"
	case core.Sent:
		return "✓"
	case core.Delivered:
		return "✓✓"
	case core.Read:
		return "✓✓"
	case core.Failed:
		return "!"
	}
	return ""
}

func dayLabel(t, now time.Time) string {
	t = t.In(now.Location())
	y1, m1, d1 := t.Date()
	y2, m2, d2 := now.Date()
	switch {
	case y1 == y2 && m1 == m2 && d1 == d2:
		return "Today"
	case now.Sub(t) < 48*time.Hour && now.AddDate(0, 0, -1).Day() == d1:
		return "Yesterday"
	case now.Sub(t) < 6*24*time.Hour:
		return t.Format("Monday")
	case y1 == y2:
		return t.Format("Monday 2 January")
	}
	return t.Format("2 January 2006")
}

func firstOf(s ...string) string {
	for _, x := range s {
		if strings.TrimSpace(x) != "" {
			return x
		}
	}
	return ""
}

// senderColor gives each person in a group their own colour.
func senderColor(name string) string {
	colors := []string{"#FF9F0A", "#30D158", "#BF5AF2", "#64D2FF", "#FF375F", "#FFD60A", "#5E5CE6", "#66D4CF"}
	h := fnv.New32a()
	h.Write([]byte(name))
	return colors[int(h.Sum32())%len(colors)]
}

func firstColor(t people.Thread, via int) string {
	if len(t.Chats) == 0 {
		return ""
	}
	return t.Chats[min(via, len(t.Chats)-1)].Service.Color()
}

// drawQR shows the code to link WhatsApp, drawn with half blocks.
func (m *model) drawQR(cv *ui.Canvas, x, y, w, h int, st core.State) {
	q, err := qrcode.New(st.QR, qrcode.Low)
	if err != nil {
		cv.Text(x+2, y+2, "The code cannot be drawn: "+err.Error(), ui.Style{FG: ui.AppleRed}, w-4)
		return
	}
	q.DisableBorder = false
	bm := q.Bitmap()
	size := len(bm)
	ox := x + max(0, (w-size)/2)
	cv.Text(x+2, y, "Link WhatsApp", ui.Style{Bold: true}, w-4)
	cv.Text(x+2, y+1, "On the phone: WhatsApp > Settings > Linked devices > Link a device, and scan:", ui.Style{Faint: true}, w-4)
	white, black := ui.Style{FG: "#FFFFFF", BG: "#000000"}, "#FFFFFF"
	_ = black
	for row := 0; row < size; row += 2 {
		ly := y + 3 + row/2
		if ly >= y+h {
			break
		}
		for col := 0; col < size && ox+col < x+w; col++ {
			top := bm[row][col]
			bot := row+1 < size && bm[row+1][col]
			ch := ' '
			switch {
			case top && bot:
				ch = ' '
			case top:
				ch = '▄'
			case bot:
				ch = '▀'
			default:
				ch = '█'
			}
			if top && bot {
				cv.Set(ox+col, ly, ch, ui.Style{BG: "#000000"})
			} else {
				cv.Set(ox+col, ly, ch, white)
			}
		}
	}
}

func (m *model) hints() string {
	switch {
	case m.editing:
		return "type a name  ↑↓ choose  enter open  esc clear"
	case m.writing:
		return "enter send · esc stop writing · ctrl-r voice · ctrl-t service"
	case m.focus == paneConv:
		return "jk message · i write · r reply · + react · y copy · R read · d o p media · ? keys"
	}
	return "jk move · enter open · i write · / search · n unread · : command · ? keys"
}

func (m *model) drawStatus(cv *ui.Canvas) {
	y := m.h - 1
	left, st := m.status, ui.Style{}
	if m.bad {
		st = ui.Style{FG: ui.AppleRed}
	}
	hints := m.hints()
	hw := runewidth.StringWidth(hints)
	cv.Text(1, y, left, st, max(0, m.w-hw-4))
	if m.w-hw-1 > runewidth.StringWidth(left)+3 {
		cv.Text(m.w-hw-1, y, hints, ui.Style{Faint: true}, hw)
	}
}

// --- popovers ----------------------------------------------------------------------

func (m *model) popupBox(cv *ui.Canvas, w, h int) (x, y, iw, ih int) {
	w, h = min(w, m.w-2), min(h, m.h-2)
	x, y = (m.w-w)/2, max(1, (m.h-h)/2)
	cv.Box(x, y, w, h, ui.Style{FG: m.theme.Line(), BG: m.theme.Pop()}, ui.Style{BG: m.theme.Pop()})
	m.addHit(hit{x: x, y: y, w: w, h: h, kind: hitPopup})
	return x + 2, y + 1, w - 4, h - 2
}

func (m *model) drawPick(cv *ui.Canvas) {
	p := m.pick
	x, y, iw, _ := m.popupBox(cv, 44, len(p.options)+4)
	bg := m.theme.Pop()
	cv.Text(x, y, p.title, ui.Style{Bold: true, BG: bg}, iw)
	for i, o := range p.options {
		st := ui.Style{BG: bg}
		if i == p.sel {
			st = ui.Style{BG: m.theme.Accent(), FG: "#FFFFFF"}
			cv.Fill(x, y+2+i, iw, 1, st)
		}
		cv.Text(x+1, y+2+i, fmt.Sprintf("%d  %s", i+1, o), st, iw-2)
	}
}

func (m *model) drawConfirm(cv *ui.Canvas) {
	x, y, iw, _ := m.popupBox(cv, 56, 5)
	bg := m.theme.Pop()
	cv.Text(x, y, m.confirm.text, ui.Style{Bold: true, BG: bg}, iw)
	cv.Text(x, y+2, "y "+m.confirm.action+"    esc cancel", ui.Style{Faint: true, BG: bg}, iw)
}

func helpLines() [][2]string {
	return [][2]string{
		{"#", "Tabs"},
		{"1 2 3 4", "Favourites, People, Groups, Channels (or click a tab)"},
		{"gt  gT", "the next / previous tab (as in vim)"},
		{"f", "make the conversation a favourite, or not"},
		{"H", "hide the conversation (again: bring it back)"},
		{"gh", "the hidden conversations"},
		{"I", "ignore the conversation (again: bring it back)"},
		{"gi", "the ignored conversations"},
		{"", "hidden and ignored ones are never told to susu"},
		{"", ""},
		{"#", "Conversations"},
		{"j k  ↓ ↑", "the next / previous conversation"},
		{"gg  G", "the first / the last"},
		{"ctrl-d  ctrl-u", "half a page down / up"},
		{"enter  l  tab", "open it (marks it read)"},
		{"n", "the next conversation with unread messages"},
		{"/", "find a person, a group or a channel in every tab"},
		{"i", "write to the selected conversation"},
		{"", ""},
		{"#", "In a conversation"},
		{"j k", "the next / previous message (k starts from the newest)"},
		{"G", "back to the newest"},
		{"K", "ask for older messages"},
		{"i  a  enter", "write"},
		{"r", "reply to the selected message"},
		{"+", "react (1-6 choose)"},
		{"y", "copy the selected words, or the whole message when none are selected"},
		{"R", "read the selected words aloud (Susu's voice), or the whole message"},
		{"space", "hold the reading where it is, or carry on"},
		{"X  ctrl-x", "stop reading"},
		{"", "select words: drag over them with the mouse; shift-click stretches the selection"},
		{"", "(a terminal may keep shift-click for itself; dragging always works)"},
		{"esc", "drop the selected words (again: the selected message)"},
		{"t", "write by another service (when the person has several)"},
		{"h  esc", "back to the conversations"},
		{"", ""},
		{"#", "Photos, videos, voice, files (nothing downloads by itself)"},
		{"d", "download the selected message's media"},
		{"o", "open it (downloads first)"},
		{"p", "play a voice message or audio (again: stop)"},
		{"S", "save it to Downloads"},
		{"ctrl-r", "record a voice message: enter sends, esc drops"},
		{"", "photos you downloaded show in the message (where the terminal draws pictures)"},
		{"", "profile pictures are fetched (:set avatars off for monograms)"},
		{"", ":set pictures on: photo previews too, without downloading by hand"},
		{"", ""},
		{"#", "Writing"},
		{"enter", "send"},
		{"esc", "stop writing (the text stays)"},
		{"ctrl-t", "the other service"},
		{"ctrl-r", "a voice message instead"},
		{"", ""},
		{"#", "Commands (: as in vim; tab or ↑↓ choose, enter takes)"},
		{":open NAME", "open a conversation by name (the menu lists them)"},
		{":photo :video :file PATH", "send a file of that kind (tab completes the path)"},
		{":voice", "record a voice message"},
		{":via SERVICE", "write by this service"},
		{":read", "mark the conversation read"},
		{":older", "ask for older messages"},
		{":set notify susu", "tell new messages to susu (country, signal ...)"},
		{":help", "this help"},
		{":q", "quit"},
		{"", ""},
		{"#", "Linking, in the terminal"},
		{"msgtui", "WhatsApp: the window shows the code to scan"},
		{"msgtui login telegram", "a code to scan in Telegram > Devices"},
		{"msgtui login slack", "a Slack workspace (again for more)"},
		{"msgtui login signal", "a code to scan in Signal > Linked devices"},
		{"msgtui serve", "connected in the background (the window takes over)"},
		{"", ""},
		{"#", "Look"},
		{"", "colours follow the Omarchy theme; MSGTUI_THEME=apple for Apple's"},
		{"", "icons are Nerd Font ones; MSGTUI_ICONS=plain for none"},
	}
}

func (m *model) drawHelp(cv *ui.Canvas) {
	lines := helpLines()
	x, y, iw, ih := m.popupBox(cv, 84, min(len(lines)+4, m.h-2))
	bg := m.theme.Pop()
	cv.Text(x, y, "msgtui keys and commands", ui.Style{Bold: true, BG: bg}, iw)
	cv.TextRight(x, y, iw, "↑↓ scroll  esc close", ui.Style{Faint: true, BG: bg})
	room := ih - 2
	m.helpTop = max(0, min(m.helpTop, len(lines)-room))
	for i, l := range lines[m.helpTop:min(len(lines), m.helpTop+room)] {
		ly := y + 2 + i
		if l[0] == "#" {
			cv.Text(x, ly, l[1], ui.Style{Bold: true, FG: m.theme.Accent(), BG: bg}, iw)
			continue
		}
		cv.Text(x, ly, l[0], ui.Style{Bold: true, BG: bg}, 26)
		cv.Text(x+27, ly, l[1], ui.Style{BG: bg}, iw-27)
	}
}

func (m *model) drawOutput(cv *ui.Canvas) {
	o := m.output
	w := 24
	for _, l := range o.lines {
		w = max(w, runewidth.StringWidth(l)+4)
	}
	x, y, iw, ih := m.popupBox(cv, min(w, m.w-2), min(len(o.lines)+4, m.h-2))
	bg := m.theme.Pop()
	cv.Text(x, y, o.title, ui.Style{Bold: true, BG: bg}, iw)
	room := ih - 2
	o.top = max(0, min(o.top, len(o.lines)-room))
	for i, l := range o.lines[o.top:min(len(o.lines), o.top+room)] {
		cv.Text(x, y+2+i, l, ui.Style{BG: bg}, iw)
	}
}

// --- mouse -------------------------------------------------------------------------

func (m *model) mouse(msg tea.MouseMsg) tea.Cmd {
	if m.popup != popNone {
		return nil
	}
	var h *hit
	for i := len(*m.hits) - 1; i >= 0; i-- {
		c := &(*m.hits)[i]
		if msg.X >= c.x && msg.X < c.x+c.w && msg.Y >= c.y && msg.Y < c.y+c.h {
			h = c
			break
		}
	}
	switch msg.Button {
	case tea.MouseButtonWheelUp, tea.MouseButtonWheelDown:
		if msg.Action != tea.MouseActionPress {
			return nil
		}
		d := 1
		if msg.Button == tea.MouseButtonWheelUp {
			d = -1
		}
		if h != nil && h.kind == hitMessage || m.focus == paneConv && msg.X > m.listW() {
			m.focus = paneConv
			m.moveMsg(d)
		} else {
			m.sel = min(max(0, m.sel+d), max(0, len(m.shown)-1))
		}
		return nil
	case tea.MouseButtonLeft:
		switch msg.Action {
		case tea.MouseActionMotion: // the button is held: the selection grows
			m.dragWords(h, msg)
			return nil
		case tea.MouseActionRelease:
			m.releaseWords()
			return nil
		}
		if msg.Action != tea.MouseActionPress || h == nil {
			return nil
		}
	case tea.MouseButtonNone:
		// Some terminals report a release with no button.
		if msg.Action == tea.MouseActionRelease {
			m.releaseWords()
		}
		return nil
	default:
		return nil
	}
	// A click on a message, a conversation or a tab is a click away from
	// the reply box: the letters that follow are keys, not text.
	switch h.kind {
	case hitThread, hitTab, hitMessage:
		m.leaveWriting()
	}
	switch h.kind {
	case hitThread:
		m.sel = h.index
		return m.openThread()
	case hitTab:
		m.setTab(h.index)
		m.focus = paneList
	case hitMessage:
		m.focus = paneConv
		if h.index != m.msgSel {
			m.clearWords()
		}
		m.msgSel = h.index
		m.pressWords(h, msg)
	}
	return nil
}
