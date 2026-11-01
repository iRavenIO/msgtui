package main

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/mattn/go-runewidth"
	"gitlab.com/koushamad/tuikit/clip"
	"gitlab.com/koushamad/tuikit/ui"
)

// What is on screen of a conversation, and which words of a message are
// selected.
//
// The view is a persistent position. It used to be worked out afresh on
// every frame so that the selected message sat at the top, which meant
// going up through the messages and coming back down never returned to
// where you had been: the messages below were left off the screen. Now
// the view scrolls only as far as it must to keep the selected message in
// sight, the way any list does.

// viewEnd is where the visible lines end (one past the last), given how
// many lines there are, how many fit, how far the view is scrolled up
// from the bottom, and the first and last line of the selected message
// (-1 when none is selected).
//
// The view stays where it is while the selected message is in it. When
// the message is above the view, the view moves up just far enough for
// its first line to be the top; when it is below, just far enough for its
// last line to be the bottom. A message taller than the view shows its
// beginning.
func viewEnd(total, area, top, first, last int) int {
	if area <= 0 || total <= 0 {
		return max(total, 0)
	}
	floor := min(area, total) // never fewer than a full screen, or all there is
	end := min(max(total-top, floor), total)
	if first >= 0 && last >= first {
		start := max(0, end-area)
		switch {
		case last-first+1 > area, first < start:
			end = first + area
		case last >= end:
			end = last + 1
		}
	}
	return min(max(end, floor), total)
}

// wrapLine is one line of a wrapped message.
type wrapLine struct {
	text string
	// para: this line begins a new paragraph, so the line break before it
	// was in the message itself and not made by wrapping.
	para bool
}

// wrapText breaks a message into lines of at most w cells, exactly as
// ui.Wrap does (the test compares them), and remembers where the
// message's own line breaks were so that copying a selection gives them
// back.
func wrapText(s string, w int) []wrapLine {
	var out []wrapLine
	for pi, para := range strings.Split(strings.TrimSpace(s), "\n") {
		first := true
		emit := func(l string) {
			out = append(out, wrapLine{text: l, para: first && pi > 0})
			first = false
		}
		line := ""
		for _, word := range strings.Fields(para) {
			for runewidth.StringWidth(word) > w {
				cut := runewidth.Truncate(word, w, "")
				if cut == "" { // a cell too narrow for even one character
					cut = string([]rune(word)[:1])
				}
				if line != "" {
					emit(line)
					line = ""
				}
				emit(cut)
				word = word[len(cut):]
			}
			switch {
			case line == "":
				line = word
			case runewidth.StringWidth(line)+1+runewidth.StringWidth(word) <= w:
				line += " " + word
			default:
				emit(line)
				line = word
			}
		}
		emit(line)
	}
	return out
}

// textPos is a place in a message's words: a wrapped line, and a
// character on it.
type textPos struct{ line, col int }

func (a textPos) after(b textPos) bool {
	return a.line > b.line || a.line == b.line && a.col > b.col
}

// textSel is the words selected in one message. The message is named by
// its id, not its place in the list, because the list changes under it
// (new messages arrive, older ones are asked for).
type textSel struct {
	id           string
	anchor, head textPos
	// set: there is a range to show and to copy. A plain click leaves an
	// anchor and no range, so that a shift-click can stretch from it.
	set bool
	// dragging: the button is down and moving.
	dragging bool
}

// ordered is the selection from its first character to its last.
func (s textSel) ordered() (textPos, textPos) {
	if s.anchor.after(s.head) {
		return s.head, s.anchor
	}
	return s.anchor, s.head
}

// extract is the words from a to b (a before b), with the message's own
// line breaks and wrapping's soft ones turned back into spaces.
func extract(lines []wrapLine, a, b textPos) string {
	if len(lines) == 0 {
		return ""
	}
	a.line = min(max(a.line, 0), len(lines)-1)
	b.line = min(max(b.line, 0), len(lines)-1)
	var sb strings.Builder
	for i := a.line; i <= b.line; i++ {
		r := []rune(lines[i].text)
		from, to := 0, len(r)
		if i == a.line {
			from = min(max(a.col, 0), len(r))
		}
		if i == b.line {
			to = min(max(b.col, 0), len(r))
		}
		if i > a.line {
			if lines[i].para {
				sb.WriteByte('\n')
			} else {
				sb.WriteByte(' ')
			}
		}
		if from < to {
			sb.WriteString(string(r[from:to]))
		}
	}
	return strings.TrimSpace(sb.String())
}

// cellsToCol is the character of text at a cell offset from its left
// edge: before the start is the first, past the end is one after the
// last.
func cellsToCol(text string, cells int) int {
	if cells <= 0 {
		return 0
	}
	at := 0
	for i, r := range []rune(text) {
		w := runewidth.RuneWidth(r)
		if cells < at+w {
			return i
		}
		at += w
	}
	return len([]rune(text))
}

// messageIndex finds a message by id, or -1.
func (m *model) messageIndex(id string) int {
	for i, x := range m.msgs {
		if x.ID == id {
			return i
		}
	}
	return -1
}

// words is the selected message's words wrapped as they are drawn.
func (m *model) words(i int) []wrapLine {
	if i < 0 || i >= len(m.msgs) || m.convW <= 0 {
		return nil
	}
	return wrapText(m.msgs[i].Text, m.bubbleW(m.convW)-4)
}

// posAt is the place in the words that a click at screen column x on a
// text line means.
func (m *model) posAt(h *hit, x int) textPos {
	lines := m.words(h.index)
	line := h.tline - 1
	if line < 0 || line >= len(lines) {
		return textPos{}
	}
	return textPos{line: line, col: cellsToCol(lines[line].text, x-h.tx)}
}

// startOf and endOf are the first and last place in a message's words.
func (m *model) startOf(i int) textPos { return textPos{} }

func (m *model) endOf(i int) textPos {
	lines := m.words(i)
	if len(lines) == 0 {
		return textPos{}
	}
	last := len(lines) - 1
	return textPos{line: last, col: len([]rune(lines[last].text))}
}

// selectedWords is what the mouse selected, if anything is.
func (m *model) selectedWords() (string, bool) {
	t := m.tsel
	if t == nil || !t.set {
		return "", false
	}
	i := m.messageIndex(t.id)
	if i < 0 {
		return "", false
	}
	a, b := t.ordered()
	s := extract(m.words(i), a, b)
	return s, s != ""
}

// wordsToUse is what copying or reading acts on: the selected words, or
// the whole message when nothing is selected. part says which it is.
func (m *model) wordsToUse() (text string, part bool, ok bool) {
	if s, has := m.selectedWords(); has {
		return s, true, true
	}
	if x, has := m.selectedMsg(); has {
		if s := strings.TrimSpace(x.Text); s != "" {
			return s, false, true
		}
	}
	return "", false, false
}

// copyToClipboard puts text on the clipboard; tests replace it so they
// never touch the real one.
var copyToClipboard = clip.Copy

// clearWords drops the selection of words.
func (m *model) clearWords() { m.tsel = nil }

// copyWords copies the selected words, or the whole message.
func (m *model) copyWords() {
	text, part, ok := m.wordsToUse()
	if !ok {
		return
	}
	if err := copyToClipboard(text); err != nil {
		m.setStatus(err.Error(), true)
		return
	}
	if part {
		m.setStatus("Copied the selection", false)
	} else {
		m.setStatus("Copied", false)
	}
}

// pressWords is a click on a message's words: it begins a selection, or
// with shift stretches the last one.
func (m *model) pressWords(h *hit, msg tea.MouseMsg) {
	if h.tline == 0 {
		m.clearWords() // a click on the frame, the label or a photo
		return
	}
	id := m.msgs[h.index].ID
	pos := m.posAt(h, msg.X)
	switch {
	case msg.Shift && m.tsel != nil && m.tsel.id == id:
		m.tsel.head, m.tsel.dragging = pos, false
		m.tsel.set = m.tsel.anchor != pos
	case msg.Shift:
		// Nothing to stretch from: from the beginning of the words.
		m.tsel = &textSel{id: id, head: pos, set: pos != textPos{}}
	default:
		m.tsel = &textSel{id: id, anchor: pos, head: pos, dragging: true}
	}
}

// dragWords moves the end of the selection with the mouse button held.
func (m *model) dragWords(h *hit, msg tea.MouseMsg) {
	t := m.tsel
	if t == nil || !t.dragging || h == nil || h.kind != hitMessage {
		return
	}
	at := m.messageIndex(t.id)
	if at < 0 {
		return
	}
	switch {
	case h.index < at:
		t.head = m.startOf(at)
	case h.index > at:
		t.head = m.endOf(at)
	case h.tline > 0:
		t.head = m.posAt(h, msg.X)
	default:
		return
	}
	t.set = t.anchor != t.head
}

// releaseWords ends a drag. The anchor stays, so a shift-click can stretch
// the selection from it.
func (m *model) releaseWords() {
	if m.tsel != nil {
		m.tsel.dragging = false
	}
}

// drawWords draws the words of one line of a message, with the selected
// part lit.
func (m *model) drawWords(cv *ui.Canvas, x, y, w int, l convLine, st ui.Style) {
	t := m.tsel
	if t == nil || !t.set || l.tline == 0 || l.msg < 0 || l.msg >= len(m.msgs) || m.msgs[l.msg].ID != t.id {
		cv.Text(x, y, l.text, st, w)
		return
	}
	a, b := t.ordered()
	line := l.tline - 1
	r := []rune(l.text)
	if line < a.line || line > b.line {
		cv.Text(x, y, l.text, st, w)
		return
	}
	from, to := 0, len(r)
	if line == a.line {
		from = min(max(a.col, 0), len(r))
	}
	if line == b.line {
		to = min(max(b.col, 0), len(r))
	}
	if from >= to {
		cv.Text(x, y, l.text, st, w)
		return
	}
	lit := st
	lit.BG, lit.FG = m.theme.Accent(), ui.ReadableOn(m.theme.Accent())
	k := cv.Text(x, y, string(r[:from]), st, w)
	k += cv.Text(x+k, y, string(r[from:to]), lit, w-k)
	cv.Text(x+k, y, string(r[to:]), st, w-k)
}
