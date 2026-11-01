package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"gitlab.com/koushamad/tuikit/ui"

	"gitlab.com/koushamad/msgtui/core"
	"gitlab.com/koushamad/msgtui/people"
)

// ---- the view -----------------------------------------------------------------

func TestViewEnd(t *testing.T) {
	for _, tc := range []struct {
		name                          string
		total, area, top, first, last int
		want                          int
	}{
		{"nothing selected: the newest", 100, 10, 0, -1, -1, 100},
		{"scrolled up, nothing selected: stays", 100, 10, 40, -1, -1, 60},
		{"a selected message in view: no scrolling", 100, 10, 0, 93, 95, 100},
		{"above the view: its first line becomes the top", 100, 10, 0, 20, 23, 30},
		{"below a scrolled view: its last line becomes the bottom", 100, 10, 40, 70, 72, 73},
		{"in a scrolled view: no scrolling", 100, 10, 40, 55, 57, 60},
		{"taller than the view: its beginning", 100, 10, 0, 10, 40, 20},
		{"fewer lines than the view", 4, 10, 0, 1, 2, 4},
		{"the top is clamped to the first screen", 100, 10, 0, 0, 2, 10},
		{"a message at the very end", 100, 10, 0, 98, 99, 100},
		{"no room: nothing to decide", 100, 0, 0, 5, 6, 100},
		{"no lines", 0, 10, 0, -1, -1, 0},
	} {
		if got := viewEnd(tc.total, tc.area, tc.top, tc.first, tc.last); got != tc.want {
			t.Errorf("%s: viewEnd(%d,%d,%d,%d,%d) = %d, want %d", tc.name, tc.total, tc.area, tc.top, tc.first, tc.last, got, tc.want)
		}
	}
}

// longThread is a conversation of n short numbered messages.
func longThread(t *testing.T, n int) (*model, *fake) {
	t.Helper()
	m, wa := world(t)
	sara := wa.chats[0].With
	var msgs []core.Message
	for i := 1; i <= n; i++ {
		msgs = append(msgs, core.Message{Service: core.WhatsApp, ChatID: sara.ID, ID: fmt.Sprintf("n%d", i), From: sara,
			Time: now.Add(-time.Duration(n-i) * time.Second), Kind: core.Text, Text: fmt.Sprintf("line-%03d", i)})
	}
	wa.msgs[sara.ID] = msgs
	m.hub.Load()
	m.refresh()
	keys(m, "enter")
	return m, wa
}

// shown is the message texts on screen, in order.
func shown(m *model) []string {
	var out []string
	for _, l := range strings.Split(m.View(), "\n") {
		if i := strings.Index(l, "line-"); i >= 0 {
			out = append(out, l[i:i+8])
		}
	}
	return out
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

// The bug: going up through the messages and back down left the ones
// below out of view, because every frame put the selected message at the
// top. Now the view only moves when it has to.
func TestScrollingUpAndBackDownKeepsTheSelectedMessageInViewWithoutJumping(t *testing.T) {
	m, _ := longThread(t, 80)
	if got := shown(m); !contains(got, "line-080") {
		t.Fatalf("the newest message is not in view at the start: %v", got)
	}
	for i := 0; i < 45; i++ {
		keys(m, "k")
		x, _ := m.selectedMsg()
		if got := shown(m); !contains(got, x.Text) {
			t.Fatalf("after %d steps up %q is selected and not in view: %v", i+1, x.Text, got)
		}
	}
	atTop := shown(m)
	// Moving down inside the view must not scroll it.
	keys(m, "j")
	if got := shown(m); strings.Join(got, ",") != strings.Join(atTop, ",") {
		t.Fatalf("one step down scrolled the view:\nbefore %v\nafter  %v", atTop, got)
	}
	for i := 0; i < 44; i++ {
		keys(m, "j")
		x, _ := m.selectedMsg()
		if got := shown(m); !contains(got, x.Text) {
			t.Fatalf("on the way down %q is selected and not in view: %v", x.Text, got)
		}
	}
	if x, _ := m.selectedMsg(); x.Text != "line-080" {
		t.Fatalf("back at %q, want the newest", x.Text)
	}
	if got := shown(m); !contains(got, "line-080") || strings.Contains(m.View(), "G newest") {
		t.Fatalf("the newest is not in view after coming back down: %v", got)
	}
}

func TestScrolledUpViewSaysHowToGetBackDown(t *testing.T) {
	m, _ := longThread(t, 80)
	for i := 0; i < 40; i++ {
		keys(m, "k")
	}
	if !strings.Contains(m.View(), "↓ G newest") {
		t.Fatal("a view scrolled up does not say how to get back to the newest")
	}
	keys(m, "G")
	if strings.Contains(m.View(), "↓ G newest") || !contains(shown(m), "line-080") {
		t.Fatal("G did not return to the newest")
	}
}

// ---- the highlight --------------------------------------------------------------

func TestTheSelectedMessageHasABarOnItsLeftAndNoOtherBox(t *testing.T) {
	m, _ := longThread(t, 6)
	keys(m, "k", "k") // line-005
	lines := strings.Split(m.View(), "\n")
	bars, at := 0, ""
	for _, l := range lines {
		if strings.Contains(l, "▎") && !strings.Contains(l, "▎ ") {
			bars++
		}
		if strings.Contains(l, "▎") && strings.Contains(l, "line-") {
			at = l
		}
	}
	if !strings.Contains(at, "line-005") {
		t.Fatalf("the bar is not on the selected message's text: %q", at)
	}
	// top edge, the text, bottom edge
	if bars != 3 {
		t.Errorf("%d rows carry the bar, want the 3 rows of one box", bars)
	}
	if !strings.Contains(m.View(), "›") {
		t.Error("the › marker is gone")
	}
	keys(m, "esc") // nothing selected: no bar anywhere
	if strings.Contains(m.View(), "▎") {
		t.Error("a bar is left with nothing selected")
	}
}

// ---- wrapping and extracting -----------------------------------------------------

func TestWrapTextBreaksWhereUIWrapDoes(t *testing.T) {
	for _, s := range []string{
		"", "one", "alpha beta gamma delta epsilon", "  spaced   out   words  ",
		"a\nb\n\nc", "averyveryverylongwordthatcannotfitinoneline and more",
		"日本語のテキストはセルが二つ分", "mixed 日本語 and english words together here",
		"line one\nline two is a bit longer than the others do",
	} {
		for _, w := range []int{1, 2, 5, 12, 40} {
			if w == 1 && len(s) != len([]rune(s)) {
				// ui.Wrap never ends on a double-width character in one
				// cell (it keeps cutting an empty piece); wrapText must.
				if n := len(wrapText(s, w)); n == 0 {
					t.Errorf("w=1 %q: wrapText gave nothing", s)
				}
				continue
			}
			want := ui.Wrap(s, w)
			var got []string
			for _, l := range wrapText(s, w) {
				got = append(got, l.text)
			}
			if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
				t.Errorf("w=%d %q:\n got %q\nwant %q", w, s, got, want)
			}
		}
	}
	got := wrapText("first\nsecond line wraps here", 12)
	if len(got) < 3 || got[0].para || !got[1].para || got[2].para {
		t.Errorf("paragraph marks wrong: %+v", got)
	}
}

func TestExtractGivesBackTheWordsWithTheirOwnLineBreaks(t *testing.T) {
	lines := wrapText("alpha beta gamma delta\nsecond paragraph here", 12)
	// "alpha beta" / "gamma delta" / "second" / "paragraph here" style wrap
	whole := extract(lines, textPos{0, 0}, textPos{len(lines) - 1, len([]rune(lines[len(lines)-1].text))})
	if whole != "alpha beta gamma delta\nsecond paragraph here" {
		t.Errorf("the whole message came back as %q", whole)
	}
	if got := extract(lines, textPos{0, 6}, textPos{0, 10}); got != "beta" {
		t.Errorf("part of a line: %q", got)
	}
	if got := extract(lines, textPos{0, 6}, textPos{1, 5}); got != "beta gamma" {
		t.Errorf("across a soft wrap the break must be a space: %q", got)
	}
	if got := extract(nil, textPos{}, textPos{}); got != "" {
		t.Errorf("nothing: %q", got)
	}
	// positions outside the text are clamped, not a crash
	if got := extract(lines, textPos{-3, -3}, textPos{99, 99}); got != whole {
		t.Errorf("clamped: %q", got)
	}
}

func TestCellsToColCountsWideCharactersAsTwoCells(t *testing.T) {
	for _, tc := range []struct {
		text  string
		cells int
		want  int
	}{
		{"hello", 0, 0}, {"hello", 3, 3}, {"hello", 99, 5}, {"hello", -4, 0},
		{"日本語", 1, 0}, {"日本語", 2, 1}, {"日本語", 3, 1}, {"日本語", 4, 2}, {"日本語", 6, 3},
		{"a日b", 1, 1}, {"a日b", 2, 1}, {"a日b", 3, 2},
	} {
		if got := cellsToCol(tc.text, tc.cells); got != tc.want {
			t.Errorf("cellsToCol(%q, %d) = %d, want %d", tc.text, tc.cells, got, tc.want)
		}
	}
}

// ---- selecting with the mouse ---------------------------------------------------

// wordsWorld is a conversation whose newest message is a single known
// sentence, drawn once so its lines can be clicked.
func wordsWorld(t *testing.T) (*model, *fake, hit) {
	t.Helper()
	m, wa := world(t)
	var copied []string
	old := copyToClipboard
	copyToClipboard = func(s string) error { copied = append(copied, s); return nil }
	t.Cleanup(func() { copyToClipboard = old })
	t.Cleanup(func() { _ = copied })
	sara := wa.chats[0].With
	wa.msgs[sara.ID] = append(wa.msgs[sara.ID], core.Message{Service: core.WhatsApp, ChatID: sara.ID, ID: "w1", From: sara,
		Time: now, Kind: core.Text, Text: "alpha beta gamma delta"})
	m.hub.Load()
	m.refresh()
	keys(m, "enter")
	m.View()
	h := wordsHit(t, m, "w1")
	return m, wa, h
}

// wordsHit is the hit of the first words line of a message.
func wordsHit(t *testing.T, m *model, id string) hit {
	t.Helper()
	i := m.messageIndex(id)
	for _, h := range *m.hits {
		if h.kind == hitMessage && h.index == i && h.tline == 1 {
			return h
		}
	}
	t.Fatalf("no words line for %s among %d hits", id, len(*m.hits))
	return hit{}
}

func mouse(m *model, action tea.MouseAction, x, y int, shift bool) {
	run(m, tea.MouseMsg{X: x, Y: y, Button: tea.MouseButtonLeft, Action: action, Shift: shift})
}

func TestDraggingOverWordsSelectsThemAndYCopiesOnlyThose(t *testing.T) {
	m, _, h := wordsWorld(t)
	var copied []string
	copyToClipboard = func(s string) error { copied = append(copied, s); return nil }

	mouse(m, tea.MouseActionPress, h.tx+6, h.y, false)
	mouse(m, tea.MouseActionMotion, h.tx+8, h.y, false)
	mouse(m, tea.MouseActionMotion, h.tx+10, h.y, false)
	mouse(m, tea.MouseActionRelease, h.tx+10, h.y, false)
	if got, ok := m.selectedWords(); !ok || got != "beta" {
		t.Fatalf("selected %q (%v), want beta", got, ok)
	}
	keys(m, "y")
	if len(copied) != 1 || copied[0] != "beta" {
		t.Fatalf("copied %q, want only the selected word", copied)
	}
	if !strings.Contains(m.status, "selection") {
		t.Errorf("status %q does not say the selection was copied", m.status)
	}
}

func TestDraggingBackwardsSelectsTheSameWords(t *testing.T) {
	m, _, h := wordsWorld(t)
	mouse(m, tea.MouseActionPress, h.tx+16, h.y, false)
	mouse(m, tea.MouseActionMotion, h.tx+6, h.y, false)
	mouse(m, tea.MouseActionRelease, h.tx+6, h.y, false)
	if got, _ := m.selectedWords(); got != "beta gamma" {
		t.Fatalf("selected %q, want %q", got, "beta gamma")
	}
}

func TestShiftClickStretchesTheSelectionFromTheLastClick(t *testing.T) {
	m, _, h := wordsWorld(t)
	mouse(m, tea.MouseActionPress, h.tx+0, h.y, false)
	mouse(m, tea.MouseActionRelease, h.tx+0, h.y, false)
	if _, ok := m.selectedWords(); ok {
		t.Fatal("a plain click selected words")
	}
	mouse(m, tea.MouseActionPress, h.tx+5, h.y, true)
	mouse(m, tea.MouseActionRelease, h.tx+5, h.y, true)
	if got, _ := m.selectedWords(); got != "alpha" {
		t.Fatalf("shift-click selected %q, want alpha", got)
	}
	// and again, further on
	mouse(m, tea.MouseActionPress, h.tx+10, h.y, true)
	if got, _ := m.selectedWords(); got != "alpha beta" {
		t.Fatalf("shift-click again selected %q, want %q", got, "alpha beta")
	}
}

func TestShiftClickWithNothingToStretchFromStartsAtTheBeginning(t *testing.T) {
	m, _, h := wordsWorld(t)
	mouse(m, tea.MouseActionPress, h.tx+10, h.y, true)
	if got, _ := m.selectedWords(); got != "alpha beta" {
		t.Fatalf("selected %q", got)
	}
}

func TestADragPastTheMessageSelectsToItsEnd(t *testing.T) {
	m, _, h := wordsWorld(t)
	mouse(m, tea.MouseActionPress, h.tx+11, h.y, false)
	// down into the empty space under it (no hit): nothing changes
	mouse(m, tea.MouseActionMotion, h.tx+11, h.y+9, false)
	// along the line to the pane's last column, well past the last word
	mouse(m, tea.MouseActionMotion, h.x+h.w-1, h.y, false)
	if got, _ := m.selectedWords(); got != "gamma delta" {
		t.Fatalf("selected %q, want %q", got, "gamma delta")
	}
}

func TestCopyingWithNothingSelectedCopiesTheWholeMessage(t *testing.T) {
	m, _, _ := wordsWorld(t)
	var copied []string
	copyToClipboard = func(s string) error { copied = append(copied, s); return nil }
	keys(m, "k") // the newest message is selected
	keys(m, "y")
	if len(copied) != 1 || copied[0] != "alpha beta gamma delta" {
		t.Fatalf("copied %q", copied)
	}
	if strings.Contains(m.status, "selection") {
		t.Errorf("status %q", m.status)
	}
}

func TestACopyThatFailsSaysSo(t *testing.T) {
	m, _, _ := wordsWorld(t)
	copyToClipboard = func(string) error { return errors.New("no clipboard here") }
	keys(m, "k", "y")
	if !m.bad || !strings.Contains(m.status, "no clipboard") {
		t.Fatalf("status %q bad=%v", m.status, m.bad)
	}
}

func TestSelectedWordsAreDroppedByEscAndByMovingOn(t *testing.T) {
	m, _, h := wordsWorld(t)
	sel := func() bool { _, ok := m.selectedWords(); return ok }
	pick := func() {
		mouse(m, tea.MouseActionPress, h.tx+6, h.y, false)
		mouse(m, tea.MouseActionMotion, h.tx+10, h.y, false)
		mouse(m, tea.MouseActionRelease, h.tx+10, h.y, false)
	}
	pick()
	if !sel() {
		t.Fatal("nothing selected")
	}
	keys(m, "esc")
	if sel() {
		t.Fatal("esc kept the selected words")
	}
	if m.msgSel < 0 {
		t.Fatal("esc also dropped the selected message; the words go first")
	}
	pick()
	keys(m, "k") // another message
	if sel() {
		t.Fatal("the words stayed selected after moving to another message")
	}
	keys(m, "esc")
	if m.msgSel >= 0 {
		t.Fatal("a second esc did not drop the message")
	}
}

func TestClickingAFrameOrALabelClearsTheWords(t *testing.T) {
	m, _, h := wordsWorld(t)
	mouse(m, tea.MouseActionPress, h.tx+6, h.y, false)
	mouse(m, tea.MouseActionMotion, h.tx+10, h.y, false)
	mouse(m, tea.MouseActionRelease, h.tx+10, h.y, false)
	// the top edge of the same message: a hit with no words
	var edge hit
	for _, c := range *m.hits {
		if c.kind == hitMessage && c.index == h.index && c.tline == 0 {
			edge = c
			break
		}
	}
	mouse(m, tea.MouseActionPress, edge.x+edge.w/2, edge.y, false)
	if _, ok := m.selectedWords(); ok {
		t.Fatal("clicking the frame kept the words selected")
	}
}

// ---- reading aloud -----------------------------------------------------------------

type fakeVoice struct {
	reads    [][2]string // id, text
	toggles  int
	stops    []string
	readErr  error
	toggleTo string
	stopErr  error
}

func (f *fakeVoice) Read(id, text string) error {
	f.reads = append(f.reads, [2]string{id, text})
	return f.readErr
}
func (f *fakeVoice) Toggle() (string, error) {
	f.toggles++
	return f.toggleTo, nil
}
func (f *fakeVoice) Stop(id string) error {
	f.stops = append(f.stops, id)
	return f.stopErr
}

func TestRReadsTheSelectedWordsOrTheWholeMessage(t *testing.T) {
	m, _, h := wordsWorld(t)
	v := &fakeVoice{toggleTo: "paused"}
	m.voice = v

	keys(m, "k", "R") // nothing selected: the whole message
	if len(v.reads) != 1 || v.reads[0][1] != "alpha beta gamma delta" {
		t.Fatalf("read %q, want the whole message", v.reads)
	}
	if !strings.HasPrefix(v.reads[0][0], "msgtui:") || m.readID != v.reads[0][0] {
		t.Errorf("the reading is not named/remembered: %q vs %q", v.reads[0][0], m.readID)
	}
	if !strings.Contains(m.status, "Reading aloud") {
		t.Errorf("status %q", m.status)
	}

	m.View()
	h = wordsHit(t, m, "w1")
	mouse(m, tea.MouseActionPress, h.tx+11, h.y, false)
	mouse(m, tea.MouseActionMotion, h.tx+16, h.y, false)
	mouse(m, tea.MouseActionRelease, h.tx+16, h.y, false)
	keys(m, "R") // selected words: only those
	if len(v.reads) != 2 || v.reads[1][1] != "gamma" {
		t.Fatalf("read %q, want only the selected word", v.reads)
	}
}

func TestReadingAMessageWithNoWordsSaysSoAndAsksNothing(t *testing.T) {
	m, _ := world(t)
	v := &fakeVoice{}
	m.voice = v
	keys(m, "enter", "k") // the voice message: no text
	keys(m, "R")
	if len(v.reads) != 0 || !m.bad || !strings.Contains(m.status, "no words") {
		t.Fatalf("reads %v status %q bad=%v", v.reads, m.status, m.bad)
	}
	if m.readID != "" {
		t.Error("a reading is remembered that was never asked for")
	}
}

func TestSpaceHoldsAndCarriesOnAndXStops(t *testing.T) {
	m, _, _ := wordsWorld(t)
	v := &fakeVoice{toggleTo: "paused"}
	m.voice = v
	keys(m, "k", "R", " ")
	if v.toggles != 1 || !strings.Contains(m.status, "paused") {
		t.Fatalf("toggles %d status %q", v.toggles, m.status)
	}
	keys(m, "X")
	if len(v.stops) != 1 || v.stops[0] != "" {
		t.Fatalf("stops %q; the owner's stop ends whatever is being read", v.stops)
	}
	if m.readID != "" {
		t.Error("the reading is still remembered after the owner stopped it")
	}
	if !strings.Contains(m.status, "Stopped") {
		t.Errorf("status %q", m.status)
	}
}

func TestAReadingThatCouldNotBeginIsNotRememberedAndTheReasonIsShown(t *testing.T) {
	m, _, _ := wordsWorld(t)
	v := &fakeVoice{readErr: errors.New("quiet: nothing is said (Q in the window switches it off)")}
	m.voice = v
	keys(m, "k", "R")
	if m.readID != "" {
		t.Error("a reading that never began is remembered, so closing would stop someone else's")
	}
	if !m.bad || !strings.Contains(m.status, "quiet") {
		t.Fatalf("status %q bad=%v", m.status, m.bad)
	}
	m.stopReading()
	if len(v.stops) != 0 {
		t.Errorf("cleanup stopped %q though nothing was started", v.stops)
	}
}

// The window ends what it started: on closing, and on going to another
// conversation. And only that reading.
func TestWhatTheWindowStartedIsEndedWhenItClosesOrMovesOn(t *testing.T) {
	m, _, _ := wordsWorld(t)
	v := &fakeVoice{}
	m.voice = v
	keys(m, "k", "R")
	id := m.readID
	if id == "" {
		t.Fatal("no reading was started")
	}
	// another conversation: Family is a group, so it is under tab 3
	keys(m, "3")
	run(m, tea.KeyMsg{Type: tea.KeyEnter})
	if len(v.stops) != 1 || v.stops[0] != id {
		t.Fatalf("moving to another conversation stopped %q, want just %q", v.stops, id)
	}
	if m.readID != "" {
		t.Error("the reading is still remembered")
	}
	// closing: nothing left to stop; and a reading started now is ended
	m.stopReading()
	if len(v.stops) != 1 {
		t.Errorf("stopped again with nothing running: %q", v.stops)
	}
	keys(m, "k", "R")
	id2 := m.readID
	m.stopReading()
	if len(v.stops) != 2 || v.stops[1] != id2 {
		t.Fatalf("closing stopped %q, want %q last", v.stops, id2)
	}
}

func TestStayingInTheSameConversationKeepsReading(t *testing.T) {
	m, _, _ := wordsWorld(t)
	v := &fakeVoice{}
	m.voice = v
	keys(m, "k", "R")
	keys(m, "h", "enter") // the list and back to the same conversation
	if len(v.stops) != 0 {
		t.Fatalf("the reading was stopped by reopening the same conversation: %q", v.stops)
	}
}

// ---- the real voice, with a stand-in command ----------------------------------------

func standIn(t *testing.T, script string) (logFile string) {
	t.Helper()
	dir := t.TempDir()
	logFile = filepath.Join(dir, "log")
	body := "#!/bin/sh\necho \"$@\" >> \"" + logFile + "\"\n" + script
	if err := os.WriteFile(filepath.Join(dir, "susu-omarchy"), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	return logFile
}

func TestTheRealVoiceSendsTheTextOnStandardInputAndNamesTheReading(t *testing.T) {
	logFile := standIn(t, "cat > \"$(dirname \"$0\")/stdin\"\necho reading\n")
	v := susuVoice{}
	if err := v.Read("msgtui:9", "Some words, with 'quotes' and $dollars."); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(logFile)
	if strings.TrimSpace(string(b)) != "read --id msgtui:9" {
		t.Errorf("ran %q", b)
	}
	in, _ := os.ReadFile(filepath.Join(filepath.Dir(logFile), "stdin"))
	if string(in) != "Some words, with 'quotes' and $dollars." {
		t.Errorf("standard input was %q; the text must not go through arguments", in)
	}
}

func TestTheRealVoiceReportsItsOwnReason(t *testing.T) {
	standIn(t, "echo 'susu-omarchy read: quiet: nothing is said (Q in the window switches it off)' >&2\nexit 1\n")
	err := susuVoice{}.Read("x", "words")
	if err == nil || err.Error() != "quiet: nothing is said (Q in the window switches it off)" {
		t.Fatalf("error %v", err)
	}
}

func TestTheRealVoiceTogglesAndStopsByName(t *testing.T) {
	logFile := standIn(t, "echo paused\n")
	v := susuVoice{}
	if s, err := v.Toggle(); err != nil || s != "paused" {
		t.Fatalf("toggle: %q %v", s, err)
	}
	if err := v.Stop("msgtui:9"); err != nil {
		t.Fatal(err)
	}
	if err := v.Stop(""); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(logFile)
	got := strings.Split(strings.TrimSpace(string(b)), "\n")
	want := []string{"read toggle", "read stop --id msgtui:9", "read stop"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("ran %q, want %q", got, want)
	}
}

func TestTheRealVoiceSaysWhenSusuIsNotInstalled(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	err := susuVoice{}.Read("x", "words")
	if err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Fatalf("error %v", err)
	}
}

// keep the compiler honest about helpers only some builds use
var _ = people.Thread{}

// The reply box takes every letter while it is open. Clicking a message
// is a click away from it, so the keys that follow (R reads, y copies)
// must reach the message, not the box. This was the bug: R was typed
// into the reply.
func TestClickingAMessageLeavesTheReplyBoxSoItsKeysWork(t *testing.T) {
	m, _, h := wordsWorld(t)
	v := &fakeVoice{}
	m.voice = v
	keys(m, "i")
	if !m.writing {
		t.Fatal("i did not open the reply box")
	}
	keys(m, "h", "i") // a draft that must survive the click
	mouse(m, tea.MouseActionPress, h.tx+1, h.y, false)
	mouse(m, tea.MouseActionRelease, h.tx+1, h.y, false)
	if m.writing {
		t.Fatal("still writing after a click on a message")
	}
	keys(m, "R")
	if got := m.input.Value(); got != "hi" {
		t.Fatalf("the draft is %q, want it kept as hi and R not typed into it", got)
	}
	if m.readID == "" {
		t.Fatal("R did not start a reading")
	}
}

func TestClickingAnotherConversationOrATabAlsoLeavesTheReplyBox(t *testing.T) {
	m, _, _ := wordsWorld(t)
	keys(m, "i")
	hits := *m.hits
	for _, kind := range []hitKind{hitTab, hitThread} {
		keys(m, "i")
		for _, h := range hits {
			if h.kind == kind {
				mouse(m, tea.MouseActionPress, h.x, h.y, false)
				break
			}
		}
		if m.writing {
			t.Errorf("a click on a %v left the reply box open", kind)
		}
	}
}
