package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// Reading words aloud. msgtui does not speak: Susu does, in a voice it
// already has, one message at a time, with its own pause and stop. This
// only asks it, through `susu-omarchy read`, which leaves a request for
// the background service that holds the sound card.
//
// What this window starts it also ends. A reading carries the id msgtui
// gave it, so closing the window (or opening another conversation) stops
// that reading and nothing else: a message the owner started elsewhere is
// not this window's to cut off.

// voice is Susu's voice, as far as this window needs it.
type voice interface {
	// Read reads the text aloud and returns once it has begun, or why it
	// could not. id names the reading.
	Read(id, text string) error
	// Toggle holds the reading where it is, or carries on; it says which.
	Toggle() (string, error)
	// Stop ends the reading named by id, or whatever is being read when
	// id is empty.
	Stop(id string) error
}

// susuVoice talks to Susu through the susu-omarchy command.
type susuVoice struct{}

func newSusuVoice() voice { return susuVoice{} }

// bin finds the command, or says what is missing.
func (susuVoice) bin() (string, error) {
	p, err := exec.LookPath("susu-omarchy")
	if err != nil {
		return "", errors.New("reading aloud needs susu-omarchy, which is not installed")
	}
	return p, nil
}

func (v susuVoice) run(timeout time.Duration, stdin string, args ...string) (string, error) {
	bin, err := v.bin()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, append([]string{"read"}, args...)...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		// Its own words, which say what is wrong ("quiet: nothing is
		// said", "not started; is the service running?").
		if msg := lastLine(errOut.String()); msg != "" {
			return "", errors.New(strings.TrimPrefix(msg, "susu-omarchy read: "))
		}
		return "", fmt.Errorf("susu-omarchy read: %v", err)
	}
	return strings.TrimSpace(out.String()), nil
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

func (v susuVoice) Read(id, text string) error {
	_, err := v.run(20*time.Second, text, "--id", id)
	return err
}

func (v susuVoice) Toggle() (string, error) { return v.run(5*time.Second, "", "toggle") }

func (v susuVoice) Stop(id string) error {
	args := []string{"stop"}
	if id != "" {
		args = append(args, "--id", id)
	}
	_, err := v.run(5*time.Second, "", args...)
	return err
}

// readAloud reads the selected words, or the whole selected message when
// no words are selected.
func (m *model) readAloud() tea.Cmd {
	text, part, ok := m.wordsToUse()
	if !ok {
		m.setStatus("Nothing to read: this message has no words", true)
		return nil
	}
	if m.voice == nil {
		return nil
	}
	id := fmt.Sprintf("msgtui:%d", time.Now().UnixNano())
	m.readID = id
	if part {
		m.setStatus("Asking Susu to read the selection…", false)
	} else {
		m.setStatus("Asking Susu to read the message…", false)
	}
	v := m.voice
	return func() tea.Msg { return readMsg{id: id, err: v.Read(id, text)} }
}

// pauseReading holds the reading, or carries on.
func (m *model) pauseReading() tea.Cmd {
	if m.voice == nil {
		return nil
	}
	v := m.voice
	return func() tea.Msg {
		state, err := v.Toggle()
		if err != nil {
			return doneMsg{err: err}
		}
		return doneMsg{note: "Reading " + state}
	}
}

// stopReadingNow is the owner's stop: whatever is being read.
func (m *model) stopReadingNow() tea.Cmd {
	if m.voice == nil {
		return nil
	}
	m.readID = ""
	v := m.voice
	return func() tea.Msg {
		if err := v.Stop(""); err != nil {
			return doneMsg{err: err}
		}
		return doneMsg{note: "Stopped reading"}
	}
}

// stopReading ends the reading this window started, if it is still going.
// It is the window's own cleanup, so it does not wait for the answer to
// show it anywhere: the window may be closing.
func (m *model) stopReading() {
	if m.readID == "" || m.voice == nil {
		return
	}
	id := m.readID
	m.readID = ""
	m.voice.Stop(id) // an error means it had already ended
}
