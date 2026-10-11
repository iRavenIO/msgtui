package imessage

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Signal on the Mac: the bridge also runs signal-cli (Homebrew's, which has
// what Signal needs for Apple Silicon) as a daemon for a linked account,
// and passes msgtui's requests to it, its events back, and attachments
// both ways. "msgtui signal-link" on the Mac links the account.

// SignalCLI finds signal-cli (Homebrew puts it outside the default PATH).
func SignalCLI() string {
	if p, err := exec.LookPath("signal-cli"); err == nil {
		return p
	}
	for _, p := range []string{"/opt/homebrew/bin/signal-cli", "/usr/local/bin/signal-cli"} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

const signalDaemon = "127.0.0.1:7644"

// StartSignal runs the daemon for account until ctx ends (again when it
// stops).
func (b *Bridge) StartSignal(ctx context.Context, account string) {
	bin := SignalCLI()
	if bin == "" || account == "" {
		return
	}
	b.signal = account
	go func() {
		for ctx.Err() == nil {
			cmd := exec.CommandContext(ctx, bin, "-a", account, "daemon", "--http", signalDaemon, "--send-read-receipts")
			cmd.Env = append(os.Environ(), "PATH=/opt/homebrew/bin:/usr/local/bin:"+os.Getenv("PATH"))
			out, _ := cmd.CombinedOutput()
			if ctx.Err() != nil {
				return
			}
			fmt.Fprintf(os.Stderr, "signal-cli stopped: %s\n", strings.TrimSpace(lastLines(string(out), 3)))
			select {
			case <-ctx.Done():
				return
			case <-time.After(10 * time.Second):
			}
		}
	}()
}

func lastLines(s string, n int) string {
	l := strings.Split(strings.TrimSpace(s), "\n")
	if len(l) > n {
		l = l[len(l)-n:]
	}
	return strings.Join(l, " / ")
}

func (b *Bridge) signalRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/v1/signal/rpc", b.auth(b.signalProxy("/api/v1/rpc")))
	mux.HandleFunc("/v1/signal/events", b.auth(b.signalProxy("/api/v1/events")))
	mux.HandleFunc("/v1/signal/check", b.auth(func(w http.ResponseWriter, r *http.Request) {
		if b.signal == "" {
			http.Error(w, "Signal is not linked on the Mac: msgtui signal-link there", http.StatusServiceUnavailable)
			return
		}
		b.signalProxy("/api/v1/check")(w, r)
	}))
	mux.HandleFunc("/v1/signal/account", b.auth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]string{"account": b.signal})
	}))
	mux.HandleFunc("/v1/signal/attachment", b.auth(func(w http.ResponseWriter, r *http.Request) {
		id := filepath.Base(r.URL.Query().Get("id"))
		home, _ := os.UserHomeDir()
		http.ServeFile(w, r, filepath.Join(home, ".local", "share", "signal-cli", "attachments", id))
	}))
	mux.HandleFunc("/v1/signal/upload", b.auth(func(w http.ResponseWriter, r *http.Request) {
		home, _ := os.UserHomeDir()
		dir := filepath.Join(home, "Library", "Application Support", "msgtui", "signal-out")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			fail(w, err)
			return
		}
		path := filepath.Join(dir, fmt.Sprintf("%d-%s", time.Now().UnixNano(), filepath.Base(r.URL.Query().Get("name"))))
		f, err := os.Create(path)
		if err != nil {
			fail(w, err)
			return
		}
		_, err = io.Copy(f, io.LimitReader(r.Body, 100<<20))
		f.Close()
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, map[string]string{"path": path})
	}))
}

// signalProxy passes a request to the daemon (an event stream too).
func (b *Bridge) signalProxy(path string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if b.signal == "" {
			http.Error(w, "Signal is not linked on the Mac: msgtui signal-link there", http.StatusServiceUnavailable)
			return
		}
		req, err := http.NewRequestWithContext(r.Context(), r.Method, "http://"+signalDaemon+path, r.Body)
		if err != nil {
			fail(w, err)
			return
		}
		req.Header.Set("Content-Type", r.Header.Get("Content-Type"))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			http.Error(w, "signal-cli is not running: "+err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		for k, v := range resp.Header {
			w.Header()[k] = v
		}
		w.WriteHeader(resp.StatusCode)
		fl, _ := w.(http.Flusher)
		buf := make([]byte, 32<<10)
		for {
			n, err := resp.Body.Read(buf)
			if n > 0 {
				if _, werr := w.Write(buf[:n]); werr != nil {
					return
				}
				if fl != nil {
					fl.Flush()
				}
			}
			if err != nil {
				return
			}
		}
	}
}
