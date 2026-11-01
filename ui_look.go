package main

import (
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/mattn/go-runewidth"
	"gitlab.com/koushamad/tuikit/ui"

	"gitlab.com/koushamad/msgtui/core"
	"gitlab.com/koushamad/msgtui/people"
)

// The look of Apple's Messages: monogram avatars in the list; rounded bubbles
// (yours in the service's colour, as iMessage is blue and SMS green;
// theirs grey) that run together when one person writes several; the
// time centred between gaps; "Delivered" or "Read" under your last
// message; a rounded line to write in, named after the service.

// mineColor: your bubbles, in the service's colour.
func mineColor(s core.Service) string {
	switch s {
	case core.IMessage:
		return "#0A84FF"
	case core.WhatsApp:
		return "#30B350"
	case core.Telegram:
		return "#2A9FD8"
	case core.Signal:
		return "#3A76F0"
	case core.Slack:
		return "#7C3A82"
	}
	return "#0A84FF"
}

func (m *model) theirsColor() string {
	if m.theme.Dark {
		return "#3B3B3D"
	}
	return "#E9E9EB"
}

func (m *model) monogramColor() string {
	if m.theme.Dark {
		return "#636366"
	}
	return "#A2A2A7"
}

// initials: "SA" for Sara Ahmadi; the first letters of two words.
func initials(name string) string {
	var out []rune
	for _, w := range strings.Fields(name) {
		for _, r := range w {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				out = append(out, unicode.ToUpper(r))
				break
			}
		}
		if len(out) == 2 {
			break
		}
	}
	if len(out) == 0 {
		return "?"
	}
	return string(out)
}

// avatarColor gives each name its own soft colour, as Contacts' monograms.
func avatarColor(name string) string {
	colors := []string{"#FF9F0A", "#30D158", "#BF5AF2", "#64D2FF", "#FF375F", "#5E5CE6", "#66D4CF", "#FFD60A", "#AC8E68", "#0A84FF"}
	var h uint32
	for _, r := range name {
		h = h*31 + uint32(r)
	}
	return colors[int(h%uint32(len(colors)))]
}

// avatar draws a conversation's picture in cols x rows cells: the real
// picture where the terminal can (it is placed over the cells after the
// frame is drawn), else a round monogram.
func (m *model) avatar(cv *ui.Canvas, x, y, cols, rows int, t people.Thread, bg string) {
	if m.pics.ok && m.cfg.Avatars {
		if path := m.hub.Avatar(t, m.avatarArrived); path != "" {
			m.placed = append(m.placed, placed{x: x, y: y, cols: cols, rows: rows, path: path})
			return
		}
	}
	c := avatarColor(t.Title)
	if t.Channel {
		c = "#8E8E93"
	}
	edge := ui.Style{FG: c, BG: bg}
	fill := ui.Style{BG: c, FG: "#FFFFFF", Bold: true}
	if rows == 1 {
		cv.Set(x, y, '▐', edge)
		cv.Fill(x+1, y, cols-2, 1, fill)
		cv.Set(x+cols-1, y, '▌', edge)
	} else {
		// a round shape from half blocks: the top and bottom rows rounded
		cv.Set(x, y, '▗', edge)
		cv.Text(x+1, y, strings.Repeat("▄", cols-2), edge, cols-2)
		cv.Set(x+cols-1, y, '▖', edge)
		for r := 1; r < rows-1; r++ {
			cv.Fill(x, y+r, cols, 1, fill)
		}
		cv.Set(x, y+rows-1, '▝', edge)
		cv.Text(x+1, y+rows-1, strings.Repeat("▀", cols-2), edge, cols-2)
		cv.Set(x+cols-1, y+rows-1, '▘', edge)
	}
	label := initials(t.Title)
	switch {
	case t.Channel:
		label = "📣"
	case t.Group():
		label = "👥"
	}
	ly := y + (rows-1)/2
	if rows == 1 {
		ly = y
	}
	lw := runewidth.StringWidth(label)
	cv.Text(x+(cols-lw)/2, ly, label, fill, lw)
}

// avatarArrived redraws when a picture has come.
func (m *model) avatarArrived() {
	if m.hub.OnEvent != nil {
		m.hub.OnEvent(core.Event{Type: core.EvChats})
	}
}

// drawTabs is the segmented control over the list: Favourites, People,
// Groups, Channels, with a dot where something is unread.
func (m *model) drawTabs(cv *ui.Canvas, x, y, w int) {
	labels := []string{"Favourites", "People", "Groups", "Channels"}
	for i := range labels {
		if ic := tabIcon(i); ic != "" {
			labels[i] = ic + " " + labels[i]
		}
	}
	if m.tab >= 4 {
		labels = []string{"‹ back", strings.TrimSpace(tabIcon(m.tab) + " " + tabNames[m.tab])}
	}
	need := 0
	for _, l := range labels {
		need += runewidth.StringWidth(l) + 2
	}
	if need > w-2 && m.tab < 4 {
		labels = []string{tabIcon(0) + " Favs", "People", "Groups", "Channels"}
		need = 0
		for _, l := range labels {
			need += runewidth.StringWidth(l) + 2
		}
	}
	unread := make([]bool, len(labels))
	for _, t := range m.threads {
		if t.Unread == 0 || t.Muted {
			continue
		}
		for i := range labels {
			if m.inTab(t, i) {
				unread[i] = true
			}
		}
	}
	track := m.theme.Pop()
	cv.Fill(x+1, y, w-2, 1, ui.Style{BG: track})
	cv.Set(x, y, '▐', ui.Style{FG: track})
	cv.Set(x+w-1, y, '▌', ui.Style{FG: track})
	// each segment as wide as its label, the room left shared out
	extra := max(0, (w-2-need)/len(labels))
	sx := x + 1
	for i, l := range labels {
		lw := runewidth.StringWidth(l)
		seg := lw + 2 + extra
		if i == len(labels)-1 {
			seg = x + w - 1 - sx
		}
		st := ui.Style{BG: track, Faint: true}
		idx := i
		if m.tab >= 4 {
			idx = map[int]int{0: 1, 1: m.tab}[i] // back to People, or this one
		}
		if idx == m.tab {
			st = ui.Style{BG: m.theme.Accent(), FG: "#FFFFFF", Bold: true}
			cv.Fill(sx, y, seg, 1, st)
		}
		cv.Text(sx+(seg-lw)/2, y, l, st, seg)
		if unread[i] && idx != m.tab && m.tab < 4 {
			cv.Set(sx+(seg-lw)/2+lw, y, '•', ui.Style{BG: track, FG: m.theme.Accent(), Bold: true})
		}
		m.addHit(hit{x: sx, y: y, w: seg, h: 1, kind: hitTab, index: idx})
		sx += seg
	}
}

// Each conversation: the picture, the name and time, the last message,
// and its services.
const rowH = 3

func (m *model) drawList(cv *ui.Canvas, x, y, w, h int) {
	m.drawTabs(cv, x+1, y, w-2)
	// the tabs are a section of their own, as in amtui's panels
	line := ui.Style{FG: m.theme.Line()}
	if m.focus == paneList {
		line = ui.Style{FG: m.theme.Accent()}
	}
	cv.Set(x-1, y+1, '├', line)
	cv.Text(x, y+1, strings.Repeat("─", w), ui.Style{FG: m.theme.Line()}, w)
	cv.Set(x+w, y+1, '┤', line)
	y += 2
	h -= 2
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
			bg := m.theme.Sel()
			if m.focus == paneList {
				bg = m.theme.Accent()
				st.FG = ui.ReadableOn(bg)
			}
			st.BG = bg
			faint = ui.Style{BG: bg, FG: st.FG, Faint: st.FG == ""}
			cv.Fill(x+1, ly, w-2, rowH, st)
		}
		m.avatar(cv, x+2, ly, 6, 3, t, st.BG)
		tx := x + 9
		when := whenLabel(t.Last, m.now())
		ww := runewidth.StringWidth(when)
		bold := st
		bold.Bold = true
		title := t.Title
		if m.favs[t.Key] && m.tab != 0 {
			title = "★ " + title
		}
		cv.Text(tx, ly, title, bold, x+w-tx-ww-3)
		cv.TextRight(x, ly, w-2, when, faint)
		cv.Text(tx, ly+1, m.lastLine(t), faint, x+w-tx-2)
		// the services, and the unread count as a badge
		sx := tx
		for _, s := range t.Services() {
			n := cv.Text(sx, ly+2, serviceIcon(s)+" ", ui.Style{FG: m.theme.mine(s), BG: st.BG}, 2)
			n += cv.Text(sx+n, ly+2, s.Name(), faint, 12)
			sx += n + 2
			if sx > x+w-12 {
				break
			}
		}
		if t.Unread > 0 {
			badge := fmt.Sprintf(" %d ", t.Unread)
			bw := runewidth.StringWidth(badge)
			bs := ui.Style{BG: m.theme.Accent(), FG: "#FFFFFF", Bold: true}
			if t.Muted {
				bs.BG = "#8E8E93"
			}
			if idx == m.sel && m.focus == paneList {
				bs = ui.Style{BG: "#FFFFFF", FG: m.theme.Accent(), Bold: true}
			}
			bx := x + w - 2 - bw - 1
			cv.Set(bx-1, ly+2, '▐', ui.Style{FG: bs.BG, BG: st.BG})
			cv.Text(bx, ly+2, badge, bs, bw)
			cv.Set(bx+bw, ly+2, '▌', ui.Style{FG: bs.BG, BG: st.BG})
		}
		m.addHit(hit{x: x, y: ly, w: w, h: rowH, kind: hitThread, index: idx})
	}
	if len(m.shown) == 0 {
		msg := map[int]string{0: "No favourites yet: f on a conversation", 1: "No people here", 2: "No groups", 3: "No channels",
			4: "Nothing hidden: H hides a conversation", 5: "Nothing ignored: I ignores a conversation"}[m.tab]
		if m.filter != "" {
			msg = "Nobody called " + m.filter
		}
		cv.Text(x+3, y+1, msg, ui.Style{Faint: true}, w-4)
	}
}

// A line of the drawn conversation.
type convLine struct {
	text    string
	x       int // from the left edge of the conversation
	w       int // the bubble's width
	style   string
	msg     int // which message (-1: none)
	mine    bool
	service core.Service
	first   bool // the bubble's first line
	last    bool // the bubble's last line

	imgRows, imgCols int // a photo's size, on its "img" line

	// tline is 1 + the index of this line among the message's wrapped
	// words, or 0 when it is not one of them (a label, a quote, a frame).
	// Only these lines can have words selected on them.
	tline int
}

func (m *model) bubbleW(w int) int { return max(20, min(60, w*3/5)) }

// layout turns the messages into lines, newest at the bottom.
func (m *model) layout(t people.Thread, w int) []convLine {
	var out []convLine
	bw := m.bubbleW(w)
	multi := len(t.Services()) > 1
	lastMine := -1
	for i := len(m.msgs) - 1; i >= 0; i-- {
		if m.msgs[i].FromMe {
			lastMine = i
			break
		}
	}
	for i, x := range m.msgs {
		var prev *core.Message
		if i > 0 {
			prev = &m.msgs[i-1]
		}
		// the time, centred, after a gap (as iMessage)
		if prev == nil || x.Time.Sub(prev.Time) > 15*time.Minute || dayLabel(x.Time, m.now()) != dayLabel(prev.Time, m.now()) {
			out = append(out, convLine{msg: -1}, convLine{text: timeLabel(x.Time, m.now()), msg: -1, style: "time"}, convLine{msg: -1})
		} else if prev.FromMe != x.FromMe || prev.From.ID != x.From.ID {
			out = append(out, convLine{msg: -1}) // room when another person writes
		}
		run := prev != nil && prev.FromMe == x.FromMe && prev.From.ID == x.From.ID && x.Time.Sub(prev.Time) <= 15*time.Minute
		if t.Group() && !x.FromMe && !run {
			out = append(out, convLine{text: firstOf(x.From.Name, x.From.Phone, "someone"), x: 2, msg: i, style: "sender"})
		}
		var body, kinds []string
		if x.Reply != nil {
			q := strings.Join(strings.Fields(x.Reply.Text), " ")
			if x.Reply.From != "" {
				q = x.Reply.From + ": " + q
			}
			body = append(body, runewidth.Truncate("↩ "+q, bw-4, "…"))
			kinds = append(kinds, "quote")
		}
		switch {
		case x.Deleted:
			body = append(body, "This message was deleted")
			kinds = append(kinds, "deleted")
		default:
			if label := mediaLabel(x); label != "" {
				info := []string{label}
				if x.Media != nil {
					if s := size(x.Media.Size); s != "" && x.Kind != core.Voice && x.Kind != core.Sticker {
						info = append(info, s)
					}
					switch {
					case x.Media.Local != "":
						info = append(info, "o open")
					case x.Kind == core.Voice || x.Kind == core.Audio:
						info = append(info, "p play")
					default:
						info = append(info, "d download")
					}
				}
				body = append(body, strings.Join(info, " · "))
				kinds = append(kinds, "media")
			}
			if x.Text != "" {
				// wrapText breaks exactly as ui.Wrap does; it also knows
				// which breaks were the message's own, for copying.
				for _, l := range wrapText(x.Text, bw-4) {
					body = append(body, l.text)
					kinds = append(kinds, "text")
				}
			}
		}
		if l := x.Link; l != nil && !x.Deleted {
			// the link's preview, as the sender's app made it
			if t := strings.Join(strings.Fields(l.Title), " "); t != "" {
				body = append(body, runewidth.Truncate("▎"+t, bw-4, "…"))
				kinds = append(kinds, "linktitle")
			}
			if d := strings.Join(strings.Fields(l.Description), " "); d != "" {
				for j, dl := range ui.Wrap(d, bw-5) {
					if j == 2 {
						break // two lines of it at most
					}
					body = append(body, "▎"+dl)
					kinds = append(kinds, "linkdesc")
				}
			}
			if site := firstOf(l.Site, linkHost(l.URL)); site != "" {
				body = append(body, runewidth.Truncate("▎"+site, bw-4, "…"))
				kinds = append(kinds, "linkdesc")
			}
		}
		if x.Edited {
			body = append(body, "edited")
			kinds = append(kinds, "edited")
		}
		inner := 0
		for _, l := range body {
			inner = max(inner, runewidth.StringWidth(l))
		}
		bwide := min(bw, inner+4)
		xpos := 2
		if x.FromMe {
			xpos = w - bwide - 2
		}
		// a photo the terminal can show sits in the bubble, under its label
		img, imgRows, imgCols := m.previewOf(x, bw)
		if img != "" {
			bwide = max(bwide, imgCols+4)
			if x.FromMe {
				xpos = w - bwide - 2
			}
		}
		out = append(out, convLine{x: xpos, w: bwide, style: "captop", msg: i, mine: x.FromMe, service: x.Service})
		nwords := 0
		for j, l := range body {
			tl := 0
			if kinds[j] == "text" {
				nwords++
				tl = nwords
			}
			out = append(out, convLine{text: l, x: xpos, w: bwide, style: kinds[j], msg: i, mine: x.FromMe,
				service: x.Service, first: j == 0, last: j == len(body)-1, tline: tl})
			if kinds[j] == "media" && img != "" {
				for r := 0; r < imgRows; r++ {
					st := "imgrow"
					if r == 0 {
						st = "img"
					}
					out = append(out, convLine{text: img, x: xpos, w: bwide, style: st, msg: i, mine: x.FromMe,
						service: x.Service, imgRows: imgRows, imgCols: imgCols})
				}
			}
		}
		out = append(out, convLine{x: xpos, w: bwide, style: "capbot", msg: i, mine: x.FromMe, service: x.Service})
		if len(x.Reactions) > 0 {
			rl := reactionLine(x.Reactions)
			rx := xpos + 1
			if x.FromMe {
				rx = xpos + bwide - runewidth.StringWidth(rl) - 1
			}
			out = append(out, convLine{text: rl, x: rx, style: "react", msg: i})
		}
		// iMessage's "Delivered" / "Read" under your last message; the
		// service when the person has several
		if i == lastMine {
			label := map[core.Status]string{core.Pending: "Sending…", core.Sent: "Sent", core.Delivered: "Delivered",
				core.Read: "Read", core.Failed: "Not Delivered"}[x.Status]
			if x.Status == core.Read {
				label += " " + x.Time.In(m.now().Location()).Format("15:04")
			}
			if multi {
				label = x.Service.Name() + " · " + label
			}
			out = append(out, convLine{text: label, x: w - 2 - runewidth.StringWidth(label), style: "receipt", msg: i})
		} else if multi && !x.FromMe && (i == len(m.msgs)-1 || m.msgs[i+1].From.ID != x.From.ID) {
			out = append(out, convLine{text: x.Service.Name(), x: xpos + 1, style: "via", msg: i, service: x.Service})
		}
	}
	return out
}

func reactionLine(r map[string]string) string {
	count := map[string]int{}
	var order []string
	for _, e := range r {
		if count[e] == 0 {
			order = append(order, e)
		}
		count[e]++
	}
	var parts []string
	for _, e := range order {
		p := e
		if count[e] > 1 {
			p += fmt.Sprint(count[e])
		}
		parts = append(parts, p)
	}
	return strings.Join(parts, " ")
}

// timeLabel: "Today 11:58", "Yesterday 09:10", "Monday 14:00", "6 Oct 2026 at 14:00".
func timeLabel(t, now time.Time) string {
	d := dayLabel(t, now)
	clock := t.In(now.Location()).Format("15:04")
	switch d {
	case "Today", "Yesterday":
		return d + " " + clock
	}
	if now.Sub(t) < 6*24*time.Hour {
		return d + " " + clock
	}
	return d + " at " + clock
}

// panel draws a rounded box with a title in its top border, as amtui's
// panels: the accent colour when it has the focus.
func (m *model) panel(cv *ui.Canvas, x, y, w, h int, title, right string, focused bool) {
	frame := ui.Style{FG: m.theme.Line()}
	ts := ui.Style{Faint: true, Bold: true}
	if focused {
		frame = ui.Style{FG: m.theme.Accent()}
		ts = ui.Style{FG: m.theme.Accent(), Bold: true}
	}
	cv.Box(x, y, w, h, frame, ui.Style{})
	if title != "" && w > 8 {
		n := cv.Text(x+2, y, " "+title+" ", ts, w-6)
		_ = n
	}
	if right != "" && w > 20 {
		rw := runewidth.StringWidth(right) + 2
		cv.Text(x+w-rw-2, y, " "+right+" ", ui.Style{Faint: true}, rw)
	}
}

func (m *model) drawConversation(cv *ui.Canvas, x, y, w, h int) {
	t, ok := m.current()
	if !ok {
		m.panel(cv, x, y, w, h, "Messages", "", m.focus == paneConv)
		if st := m.states[core.WhatsApp]; st.QR != "" {
			m.drawQR(cv, x+1, y+1, w-2, h-2, st)
			return
		}
		msg := "Choose a conversation"
		if len(m.threads) == 0 {
			msg = "No conversations yet"
		}
		cv.Text(x+(w-runewidth.StringWidth(msg))/2, y+h/2, msg, ui.Style{Faint: true}, w)
		return
	}
	var ways []string
	for i, c := range t.Chats {
		s := serviceIcon(c.Service) + " " + c.Service.Name()
		if i == m.via && len(t.Chats) > 1 {
			s = "› " + s
		}
		ways = append(ways, s)
	}
	title := t.Title
	if m.favs[t.Key] {
		title = tabIcon(0) + " " + title
	}
	m.panel(cv, x, y, w, h, title, strings.Join(ways, "  "), m.focus == paneConv && !m.writing)
	ix, iw := x+1, w-2
	top := y + 1
	inputY := y + h - 4 // the box to write in: three rows at the bottom
	area := inputY - top
	if m.replyTo != nil {
		area--
	}
	m.convW = iw
	lines := m.layout(t, iw)
	// The view keeps its place and moves only as far as it must to keep
	// the selected message in sight (see viewEnd). With nothing selected
	// it is at the newest message.
	first, last := -1, -1
	if m.msgSel >= 0 {
		for i, l := range lines {
			if l.msg == m.msgSel {
				if first < 0 {
					first = i
				}
				last = i
			}
		}
	} else {
		m.msgTop = 0
	}
	end := viewEnd(len(lines), area, m.msgTop, first, last)
	m.msgTop = len(lines) - end
	start := max(0, end-area)
	for i := start; i < end; i++ {
		l := lines[i]
		ly := top + (i - start)
		m.drawLine(cv, ix, ly, iw, l)
		if l.msg >= 0 {
			m.addHit(hit{x: ix, y: ly, w: iw, h: 1, kind: hitMessage, index: l.msg, tline: l.tline, tx: ix + l.x + 2})
		}
	}
	if start > 0 {
		cv.TextRight(ix, top, iw-1, "↑ K older", ui.Style{Faint: true})
	}
	if end < len(lines) {
		cv.TextRight(ix, top+area-1, iw-1, "↓ G newest", ui.Style{Faint: true})
	}
	m.drawWriting(cv, ix+1, inputY, iw-2, t)
}

func (m *model) drawLine(cv *ui.Canvas, x, y, w int, l convLine) {
	switch l.style {
	case "":
		return
	case "time":
		label := "  " + l.text + "  "
		lw := runewidth.StringWidth(label)
		side := min(8, max(0, (w-lw)/2-2))
		x += max(0, (w-lw)/2-2-side)
		cv.Text(x+2, y, strings.Repeat("─", side), ui.Style{FG: m.theme.Line()}, side)
		cv.Text(x+2+side, y, label, ui.Style{Faint: true}, lw)
		cv.Text(x+2+side+lw, y, strings.Repeat("─", side), ui.Style{FG: m.theme.Line()}, side)
		return
	case "sender":
		cv.Text(x+l.x+1, y, l.text, ui.Style{FG: senderColor(l.text), Bold: true}, w-l.x)
		return
	case "react", "receipt":
		cv.Text(x+l.x, y, l.text, ui.Style{Faint: l.style == "receipt"}, w-l.x)
		return
	case "via":
		cv.Text(x+l.x, y, l.text, ui.Style{FG: m.theme.mine(l.service), Faint: true}, w-l.x)
		return
	}
	// a message is a rounded box: yours in the service's colour, theirs in
	// the quiet line colour; the selected one in the accent
	frame := ui.Style{FG: m.theme.Line()}
	if l.mine {
		frame = ui.Style{FG: m.theme.mine(l.service)}
	}
	// The selected message keeps its own quiet frame; a thin bar in the
	// accent colour down its left side says which one it is. Lighting the
	// whole box was too bright to read the message in.
	selected := l.msg == m.msgSel && m.focus == paneConv
	bx, bw := x+l.x, l.w
	if selected && bx-1 >= x {
		cv.Set(bx-1, y, '▎', ui.Style{FG: m.theme.Accent()})
	}
	switch l.style {
	case "captop":
		cv.Set(bx, y, '╭', frame)
		cv.Text(bx+1, y, strings.Repeat("─", bw-2), frame, bw-2)
		cv.Set(bx+bw-1, y, '╮', frame)
		if selected {
			cv.Set(bx-2, y+1, '›', ui.Style{FG: m.theme.Accent(), Bold: true})
		}
		return
	case "capbot":
		cv.Set(bx, y, '╰', frame)
		cv.Text(bx+1, y, strings.Repeat("─", bw-2), frame, bw-2)
		cv.Set(bx+bw-1, y, '╯', frame)
		return
	}
	cv.Set(bx, y, '│', frame)
	cv.Set(bx+bw-1, y, '│', frame)
	if l.style == "img" || l.style == "imgrow" {
		if l.style == "img" {
			m.placed = append(m.placed, placed{x: bx + 2, y: y, cols: l.imgCols, rows: l.imgRows, path: l.text, rect: true})
		}
		return
	}
	st := ui.Style{}
	switch l.style {
	case "quote", "deleted", "edited":
		st.Faint, st.Italic = true, true
	case "media", "linktitle":
		st.Bold = true
		st.FG = m.theme.Accent()
	case "linkdesc":
		st.Faint = true
	}
	m.drawWords(cv, bx+2, y, bw-3, l, st)
}

// drawWriting is the box to write in, under the messages: who it goes to
// and by which service, the text, the reply above it.
func (m *model) drawWriting(cv *ui.Canvas, x, y, w int, t people.Thread) {
	via := core.WhatsApp
	if len(t.Chats) > 0 {
		via = t.Chats[min(m.via, len(t.Chats)-1)].Service
	}
	frame := ui.Style{FG: m.theme.Line()}
	if m.writing {
		frame = ui.Style{FG: m.theme.mine(via), Bold: true}
	}
	if m.rec != nil {
		frame = ui.Style{FG: ui.AppleRed, Bold: true}
	}
	cv.Box(x, y, w, 3, frame, ui.Style{})
	cv.Text(x+2, y, " "+serviceIcon(via)+" "+via.Name()+" ", ui.Style{FG: m.theme.mine(via), Bold: true}, w-4)
	if m.replyTo != nil {
		who := firstOf(m.replyTo.From.Name, "them")
		if m.replyTo.FromMe {
			who = "yourself"
		}
		cv.Text(x+1, y-1, "↩ Replying to "+who+": "+summary(*m.replyTo), ui.Style{Faint: true, Italic: true}, w-2)
	}
	ix, iw := x+2, w-4
	if m.rec != nil {
		cv.Text(ix, y+1, fmt.Sprintf("● Recording %s     enter send · esc drop", clock(time.Since(m.rec.started))), ui.Style{FG: ui.AppleRed, Bold: true}, iw)
		return
	}
	val := m.input.Value()
	if !m.writing {
		if val == "" {
			cv.Text(ix, y+1, "Message "+t.Title+"   (i to write, ctrl-r for a voice message)", ui.Style{Faint: true}, iw)
		} else {
			cv.Text(ix, y+1, val, ui.Style{}, iw)
		}
		return
	}
	r := []rune(val)
	pos := min(m.input.Position(), len(r))
	before := string(r[:pos])
	for runewidth.StringWidth(before) > iw-2 && len([]rune(before)) > 0 {
		before = string([]rune(before)[1:])
	}
	k := cv.Text(ix, y+1, before, ui.Style{}, iw-1)
	cur := ' '
	if pos < len(r) {
		cur = r[pos]
	}
	cv.Set(ix+k, y+1, cur, ui.Style{BG: m.theme.Accent(), FG: ui.ReadableOn(m.theme.Accent())})
	if pos+1 < len(r) {
		cv.Text(ix+k+1, y+1, string(r[pos+1:]), ui.Style{}, iw-k-1)
	}
	if val == "" {
		cv.Text(ix+1, y+1, "Message "+t.Title, ui.Style{Faint: true}, iw-1)
	}
}
