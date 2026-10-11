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
	hitMessage
	hitPopup
)

type hit struct {
	x, y, w, h int
	kind       hitKind
	index      int
}

func (m *model) addHit(h hit) { *m.hits = append(*m.hits, h) }

func (m *model) narrow() bool { return m.w < 90 }

func (m *model) listW() int {
	if m.narrow() {
		return m.w
	}
	return min(40, max(30, m.w/3))
}

func (m *model) listRows() int { return max(1, m.h-3) }

func (m *model) View() string {
	*m.hits = (*m.hits)[:0]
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
		m.drawList(cv, 0, 2, lw, m.h-3)
	}
	if !m.narrow() {
		for y := 1; y < m.h-1; y++ {
			cv.Set(lw, y, '│', ui.Style{FG: m.theme.Line()})
		}
		m.drawConversation(cv, lw+1, 1, m.w-lw-1, m.h-2)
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
	return cv.Render(m.mode)
}

func (m *model) drawToolbar(cv *ui.Canvas) {
	unread := 0
	for _, t := range m.threads {
		if t.Unread > 0 && !t.Muted {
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
	for _, s := range []core.Service{core.WhatsApp} {
		state := m.states[s]
		label := s.Name()
		dot := ui.Style{FG: s.Color()}
		if !state.Connected {
			dot = ui.Style{FG: m.theme.Line()}
			if state.Text != "" {
				label += " · " + state.Text
			}
		}
		x -= runewidth.StringWidth(label) + 2
		cv.Set(x, 0, '●', dot)
		cv.Text(x+2, 0, label, ui.Style{Faint: true}, m.w-x-2)
	}
}

// Each conversation is two lines: name and time, then the last message.
const rowH = 2

func (m *model) drawList(cv *ui.Canvas, x, y, w, h int) {
	per := max(1, h/rowH)
	if m.sel < m.top {
		m.top = m.sel
	}
	if m.sel >= m.top+per {
		m.top = m.sel - per + 1
	}
	m.top = max(0, min(m.top, len(m.shown)-per))
	for i := 0; i < per && m.top+i < len(m.shown); i++ {
		idx := m.top + i
		t := m.shown[idx]
		ly := y + i*rowH
		st := ui.Style{}
		faint := ui.Style{Faint: true}
		if idx == m.sel {
			st.BG = m.theme.Sel()
			if m.focus == paneList {
				st = ui.Style{BG: m.theme.Accent(), FG: "#FFFFFF"}
			}
			faint = ui.Style{BG: st.BG, FG: st.FG, Faint: st.FG == ""}
			cv.Fill(x, ly, w, rowH, st)
		} else if t.Key == m.open {
			cv.Fill(x, ly, w, rowH, ui.Style{BG: m.theme.Pop()})
			st.BG, faint.BG = m.theme.Pop(), m.theme.Pop()
		}
		if t.Unread > 0 {
			dot := st
			if st.FG == "" {
				dot.FG = m.theme.Accent()
			}
			cv.Set(x+1, ly, '●', dot)
		}
		when := whenLabel(t.Last, m.now())
		ww := runewidth.StringWidth(when)
		bold := st
		bold.Bold = true
		title := t.Title
		if t.Group() {
			title = "👥 " + title
		}
		n := cv.Text(x+3, ly, title, bold, w-ww-7)
		// a dot per service
		sx := x + 3 + n + 1
		for _, s := range t.Services() {
			if sx >= x+w-ww-2 {
				break
			}
			ds := ui.Style{FG: s.Color(), BG: st.BG}
			cv.Set(sx, ly, '•', ds)
			sx++
		}
		cv.TextRight(x, ly, w-1, when, faint)
		cv.Text(x+3, ly+1, m.lastLine(t), faint, w-4)
		m.addHit(hit{x: x, y: ly, w: w, h: rowH, kind: hitThread, index: idx})
	}
	if len(m.shown) == 0 {
		msg := "No conversations yet"
		if m.filter != "" {
			msg = "Nobody called " + m.filter
		}
		cv.Text(x+3, y+1, msg, ui.Style{Faint: true}, w-4)
	}
}

// lastLine is the newest message of a thread, as the list shows it.
func (m *model) lastLine(t people.Thread) string {
	var last core.Message
	found := false
	for _, ch := range t.Chats {
		c := m.hub.conn(ch.Service)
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

// --- the conversation -------------------------------------------------------------

// A line of the drawn conversation.
type convLine struct {
	text    string
	x       int // from the left edge of the conversation
	w       int // the bubble's width (background)
	style   string
	msg     int // which message (-1: a day line)
	mine    bool
	service core.Service
}

func (m *model) bubbleW(w int) int { return max(20, min(64, w*2/3)) }

// layout turns the messages into lines, newest at the bottom.
func (m *model) layout(t people.Thread, w int) []convLine {
	var out []convLine
	bw := m.bubbleW(w)
	multi := len(t.Services()) > 1
	var lastDay string
	for i, x := range m.msgs {
		day := dayLabel(x.Time, m.now())
		if day != lastDay {
			out = append(out, convLine{text: day, msg: -1, style: "day"}, convLine{msg: -1})
			lastDay = day
		}
		var body []string
		var kinds []string
		if t.Group() && !x.FromMe {
			body = append(body, firstOf(x.From.Name, x.From.Phone, "someone"))
			kinds = append(kinds, "sender")
		}
		if x.Reply != nil {
			q := "▎" + firstOf(x.Reply.From, "") + ": " + strings.Join(strings.Fields(x.Reply.Text), " ")
			if x.Reply.From == "" {
				q = "▎" + strings.Join(strings.Fields(x.Reply.Text), " ")
			}
			body = append(body, runewidth.Truncate(q, bw-4, "…"))
			kinds = append(kinds, "quote")
		}
		if x.Deleted {
			body = append(body, "This message was deleted")
			kinds = append(kinds, "deleted")
		} else {
			if label := mediaLabel(x); label != "" {
				info := []string{label}
				if x.Media != nil {
					if s := size(x.Media.Size); s != "" && x.Kind != core.Voice {
						info = append(info, s)
					}
					if x.Media.Local != "" {
						info = append(info, "downloaded")
					}
				}
				body = append(body, strings.Join(info, " · "))
				kinds = append(kinds, "media")
			}
			for _, l := range ui.Wrap(x.Text, bw-4) {
				if x.Text == "" {
					break
				}
				body = append(body, l)
				kinds = append(kinds, "text")
			}
		}
		foot := x.Time.In(m.now().Location()).Format("15:04")
		if x.Edited {
			foot = "edited " + foot
		}
		if x.FromMe {
			foot += " " + statusTick(x.Status)
		}
		if multi {
			foot += " · " + x.Service.Name()
		}
		body = append(body, foot)
		kinds = append(kinds, "foot")
		inner := 0
		for _, l := range body {
			inner = max(inner, runewidth.StringWidth(l))
		}
		bwide := min(bw, inner+4)
		xpos := 2
		if x.FromMe {
			xpos = w - bwide - 2
		}
		for j, l := range body {
			out = append(out, convLine{text: l, x: xpos, w: bwide, style: kinds[j], msg: i, mine: x.FromMe, service: x.Service})
		}
		if len(x.Reactions) > 0 {
			count := map[string]int{}
			var order []string
			for _, r := range x.Reactions {
				if count[r] == 0 {
					order = append(order, r)
				}
				count[r]++
			}
			var parts []string
			for _, r := range order {
				p := r
				if count[r] > 1 {
					p += fmt.Sprint(count[r])
				}
				parts = append(parts, p)
			}
			rl := strings.Join(parts, " ")
			rx := xpos + 1
			if x.FromMe {
				rx = xpos + bwide - runewidth.StringWidth(rl) - 1
			}
			out = append(out, convLine{text: rl, x: rx, style: "react", msg: i})
		}
		out = append(out, convLine{msg: -1})
	}
	return out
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

func (m *model) drawConversation(cv *ui.Canvas, x, y, w, h int) {
	t, ok := m.current()
	if !ok {
		if st := m.states[core.WhatsApp]; st.QR != "" {
			m.drawQR(cv, x, y, w, h, st)
			return
		}
		msg := "Choose a conversation (enter)"
		if len(m.threads) == 0 {
			msg = "No conversations yet"
		}
		cv.Text(x+(w-runewidth.StringWidth(msg))/2, y+h/2, msg, ui.Style{Faint: true}, w)
		return
	}
	// the header: the name, and the ways to reach them
	cv.Text(x+2, y, t.Title, ui.Style{Bold: true}, w-4)
	var ways []string
	for i, c := range t.Chats {
		s := c.Service.Name()
		if i == m.via && len(t.Chats) > 1 {
			s = "[" + s + "]"
		}
		ways = append(ways, s)
	}
	cv.TextRight(x, y, w-2, strings.Join(ways, " · "), ui.Style{Faint: true})
	for cx := x; cx < x+w; cx++ {
		cv.Set(cx, y+1, '─', ui.Style{FG: m.theme.Line()})
	}
	bottom := y + h - 2 // the writing line
	area := bottom - (y + 2)
	lines := m.layout(t, w)
	// the selected message in view; else the newest at the bottom
	end := len(lines)
	if m.msgSel >= 0 {
		last := -1
		first := -1
		for i, l := range lines {
			if l.msg == m.msgSel {
				if first < 0 {
					first = i
				}
				last = i
			}
		}
		if last >= 0 {
			end = max(min(len(lines), last+3), min(len(lines), first+area))
		}
	}
	start := max(0, end-area)
	for i := start; i < end; i++ {
		l := lines[i]
		ly := y + 2 + (i - start)
		m.drawLine(cv, x, ly, w, l)
		if l.msg >= 0 {
			m.addHit(hit{x: x, y: ly, w: w, h: 1, kind: hitMessage, index: l.msg})
		}
	}
	if start > 0 {
		cv.TextRight(x, y+2, w-1, "↑ K older", ui.Style{Faint: true})
	}
	m.drawWriting(cv, x, bottom, w, t)
}

func (m *model) drawLine(cv *ui.Canvas, x, y, w int, l convLine) {
	switch l.style {
	case "day":
		cv.Text(x+(w-runewidth.StringWidth(l.text))/2, y, l.text, ui.Style{Faint: true, Bold: true}, w)
		return
	case "react":
		cv.Text(x+l.x, y, l.text, ui.Style{}, w-l.x)
		return
	case "":
		return
	}
	bg := m.theme.Pop()
	fg := ""
	if m.theme.Dark {
		bg = "#3A3A3C"
	} else {
		bg = "#E9E9EB"
	}
	if l.mine {
		bg, fg = "#0A84FF", "#FFFFFF"
	}
	selected := l.msg == m.msgSel && m.focus == paneConv
	if selected {
		if l.mine {
			bg = "#0060DF"
		} else if m.theme.Dark {
			bg = "#545458"
		} else {
			bg = "#C7C7CC"
		}
	}
	st := ui.Style{BG: bg, FG: fg}
	cv.Fill(x+l.x, y, l.w, 1, st)
	if selected {
		mark := x + l.x - 2
		if l.mine {
			mark = x + l.x - 2
		}
		cv.Set(mark, y, '▶', ui.Style{FG: m.theme.Accent()})
	}
	tx := x + l.x + 2
	switch l.style {
	case "sender":
		cv.Text(tx, y, l.text, ui.Style{BG: bg, FG: senderColor(l.text), Bold: true}, l.w-3)
	case "quote":
		cv.Text(tx, y, l.text, ui.Style{BG: bg, FG: fg, Faint: true, Italic: true}, l.w-3)
	case "deleted":
		cv.Text(tx, y, l.text, ui.Style{BG: bg, FG: fg, Faint: true, Italic: true}, l.w-3)
	case "media":
		cv.Text(tx, y, l.text, ui.Style{BG: bg, FG: fg, Bold: true}, l.w-3)
	case "foot":
		fs := ui.Style{BG: bg, FG: fg, Faint: !l.mine}
		if l.mine {
			fs.FG = "#D6E9FF"
		}
		cv.TextRight(x+l.x, y, l.w-1, l.text, fs)
		if strings.Contains(l.text, "·") {
			// the service's colour on its name
			name := l.service.Name()
			if i := strings.LastIndex(l.text, name); i >= 0 {
				nx := x + l.x + l.w - 1 - runewidth.StringWidth(l.text) + runewidth.StringWidth(l.text[:i])
				cv.Text(nx, y, name, ui.Style{BG: bg, FG: l.service.Color(), Bold: true}, runewidth.StringWidth(name))
			}
		}
	default:
		cv.Text(tx, y, l.text, st, l.w-3)
	}
}

// drawWriting is the line to write: who it goes to (and by which service),
// the reply, the text.
func (m *model) drawWriting(cv *ui.Canvas, x, y, w int, t people.Thread) {
	if m.rec != nil {
		el := time.Since(m.rec.started)
		cv.Fill(x, y, w, 1, ui.Style{BG: m.theme.Sel()})
		cv.Text(x+2, y, fmt.Sprintf("● Recording %s   enter send · esc drop", clock(el)), ui.Style{BG: m.theme.Sel(), FG: ui.AppleRed, Bold: true}, w-4)
		return
	}
	if m.replyTo != nil {
		q := "Replying to " + firstOf(m.replyTo.From.Name, "you") + ": " + summary(*m.replyTo)
		if m.replyTo.FromMe {
			q = "Replying to yourself: " + summary(*m.replyTo)
		}
		cv.Text(x+2, y-1, q, ui.Style{Faint: true, Italic: true}, w-4)
	}
	via := ""
	if len(t.Chats) > 0 {
		via = t.Chats[min(m.via, len(t.Chats)-1)].Service.Name()
	}
	st := ui.Style{BG: m.theme.Sel()}
	cv.Fill(x+1, y, w-2, 1, st)
	label := via + " ›"
	n := cv.Text(x+2, y, label, ui.Style{BG: st.BG, FG: firstColor(t, m.via), Bold: true}, 20)
	ix := x + 2 + n + 1
	iw := w - (ix - x) - 2
	val := m.input.Value()
	if !m.writing {
		hint := "i write · r reply · d download · o open · p play · ctrl-r voice"
		if val != "" {
			hint = val
		}
		cv.Text(ix, y, hint, ui.Style{BG: st.BG, Faint: true}, iw)
		return
	}
	r := []rune(val)
	pos := min(m.input.Position(), len(r))
	before := string(r[:pos])
	for runewidth.StringWidth(before) > iw-2 && len([]rune(before)) > 0 {
		before = string([]rune(before)[1:])
	}
	k := cv.Text(ix, y, before, st, iw-1)
	cur := ' '
	if pos < len(r) {
		cur = r[pos]
	}
	cv.Set(ix+k, y, cur, ui.Style{BG: m.theme.Accent(), FG: "#FFFFFF"})
	if pos+1 < len(r) {
		cv.Text(ix+k+1, y, string(r[pos+1:]), st, iw-k-1)
	}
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
		return "jk message · i write · r reply · + react · d o p media · h back · ? keys"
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
		{"#", "Conversations"},
		{"j k  ↓ ↑", "the next / previous conversation"},
		{"gg  G", "the first / the last"},
		{"enter  l  tab", "open it (marks it read)"},
		{"n", "the next conversation with unread messages"},
		{"/", "find a person or a group as you type"},
		{"i", "write to the selected conversation"},
		{"", ""},
		{"#", "In a conversation"},
		{"j k", "the next / previous message (k starts from the newest)"},
		{"G", "back to the newest"},
		{"K", "ask for older messages"},
		{"i  a  enter", "write"},
		{"r", "reply to the selected message"},
		{"+", "react (1-6 choose)"},
		{"y", "copy its text"},
		{"t", "write by another service (when the person has several)"},
		{"h  esc", "back to the conversations"},
		{"", ""},
		{"#", "Photos, videos, voice, files (nothing downloads by itself)"},
		{"d", "download the selected message's media"},
		{"o", "open it (downloads first)"},
		{"p", "play a voice message or audio (again: stop)"},
		{"S", "save it to Downloads"},
		{"ctrl-r", "record a voice message: enter sends, esc drops"},
		{":photo PATH", "send a photo (tab completes the path); :video, :file, :voice"},
		{"", ""},
		{"#", "Writing"},
		{"enter", "send"},
		{"esc", "stop writing (the text stays)"},
		{"ctrl-t", "the other service"},
		{"", ""},
		{"#", "Commands (: as in vim; tab or ↑↓ choose, enter takes)"},
		{":open NAME", "open a conversation by name (the menu lists them)"},
		{":photo :video :file PATH", "send a file of that kind"},
		{":voice", "record a voice message"},
		{":read", "mark the conversation read"},
		{":set notify susu", "tell new messages to susu"},
		{":q", "quit"},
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
		if msg.Action != tea.MouseActionPress || h == nil {
			return nil
		}
	default:
		return nil
	}
	switch h.kind {
	case hitThread:
		m.sel = h.index
		return m.openThread()
	case hitMessage:
		m.focus = paneConv
		m.msgSel = h.index
	}
	return nil
}
