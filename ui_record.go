package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"gitlab.com/koushamad/msgtui/core"
)

// Recording a voice message: the microphone to a WAV file while recording,
// then Opus in Ogg (what voice messages are) with ffmpeg.

type recording struct {
	cmd     *exec.Cmd
	wav     string
	started time.Time
}

type recDoneMsg struct {
	path     string
	duration time.Duration
	send     bool
	err      error
}

type recTickMsg struct{}

func (m *model) startRecording() tea.Cmd {
	if _, ok := m.current(); !ok {
		m.setStatus("Open a conversation first", false)
		return nil
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		m.setStatus("Voice messages need ffmpeg", true)
		return nil
	}
	dir, err := os.MkdirTemp("", "msgtui-voice-")
	if err != nil {
		m.setStatus(err.Error(), true)
		return nil
	}
	wav := filepath.Join(dir, "voice.wav")
	var cmd *exec.Cmd
	switch {
	case runtime.GOOS == "darwin":
		cmd = exec.Command("ffmpeg", "-loglevel", "quiet", "-f", "avfoundation", "-i", ":0", "-ac", "1", "-ar", "48000", wav)
	default:
		if _, err := exec.LookPath("pw-record"); err == nil {
			cmd = exec.Command("pw-record", "--rate", "48000", "--channels", "1", wav)
		} else {
			cmd = exec.Command("ffmpeg", "-loglevel", "quiet", "-f", "pulse", "-i", "default", "-ac", "1", "-ar", "48000", wav)
		}
	}
	if err := cmd.Start(); err != nil {
		m.setStatus("The microphone cannot be used: "+err.Error(), true)
		return nil
	}
	m.rec = &recording{cmd: cmd, wav: wav, started: time.Now()}
	m.writing = false
	m.setStatus("", false)
	return recTick()
}

func recTick() tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return recTickMsg{} })
}

func (m *model) recordKey(s string) tea.Cmd {
	switch s {
	case "enter", "ctrl+r", " ":
		return m.stopRecording(true)
	case "esc", "q":
		return m.stopRecording(false)
	}
	return nil
}

// stopRecording ends it; with send, the voice message goes.
func (m *model) stopRecording(send bool) tea.Cmd {
	r := m.rec
	m.rec = nil
	if r == nil {
		return nil
	}
	d := time.Since(r.started)
	if r.cmd.Process != nil {
		_ = r.cmd.Process.Signal(syscall.SIGINT)
	}
	return func() tea.Msg {
		done := make(chan error, 1)
		go func() { done <- r.cmd.Wait() }()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			r.cmd.Process.Kill()
		}
		if !send {
			os.RemoveAll(filepath.Dir(r.wav))
			return recDoneMsg{}
		}
		if d < time.Second {
			os.RemoveAll(filepath.Dir(r.wav))
			return recDoneMsg{err: errors.New("too short to send")}
		}
		ogg := filepath.Join(filepath.Dir(r.wav), "voice.ogg")
		out, err := exec.Command("ffmpeg", "-loglevel", "error", "-y", "-i", r.wav, "-ac", "1", "-c:a", "libopus",
			"-b:a", "32k", "-application", "voip", ogg).CombinedOutput()
		if err != nil {
			return recDoneMsg{err: errors.New("the recording could not be made a voice message: " + string(out))}
		}
		return recDoneMsg{path: ogg, duration: d, send: true}
	}
}

func (m *model) afterRecording(msg recDoneMsg) tea.Cmd {
	if msg.err != nil {
		m.setStatus(msg.err.Error(), true)
		return nil
	}
	if !msg.send {
		m.setStatus("Voice message dropped", false)
		return nil
	}
	return m.send(core.Outgoing{Kind: core.Voice, Path: msg.path, Duration: msg.duration})
}
