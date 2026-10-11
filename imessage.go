package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/zalando/go-keyring"

	"gitlab.com/koushamad/msgtui/connectors/imessage"
)

// iMessage lives on the Mac. "msgtui imessage-bridge" runs there (once
// with --install, then by itself at login); "msgtui login imessage" here
// links to it with the address and the token it shows.

const bridgePort = "7643"

func bridgeDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "Application Support", "msgtui")
}

func bridgeCmd(args []string) error {
	fs := flag.NewFlagSet("imessage-bridge", flag.ContinueOnError)
	install := fs.Bool("install", false, "")
	port := fs.String("port", bridgePort, "")
	fs.SetOutput(io.Discard)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if runtime.GOOS != "darwin" {
		return errors.New("the iMessage bridge runs on the Mac (Messages is there)")
	}
	if err := os.MkdirAll(bridgeDir(), 0o700); err != nil {
		return err
	}
	tokenFile := filepath.Join(bridgeDir(), "bridge.token")
	token := ""
	if b, err := os.ReadFile(tokenFile); err == nil {
		token = strings.TrimSpace(string(b))
	}
	if token == "" {
		b := make([]byte, 16)
		_, _ = rand.Read(b)
		token = hex.EncodeToString(b)
		if err := os.WriteFile(tokenFile, []byte(token+"\n"), 0o600); err != nil {
			return err
		}
	}
	home, _ := os.UserHomeDir()
	br := &imessage.Bridge{DB: filepath.Join(home, "Library", "Messages", "chat.db"), Token: token}
	if *install {
		return installBridge(token, *port)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if b, err := os.ReadFile(filepath.Join(bridgeDir(), "signal.account")); err == nil {
		br.StartSignal(ctx, strings.TrimSpace(string(b)))
	}
	// on the tailnet only, when there is one (it is encrypted there)
	addr := ":" + *port
	if a := firstOr(macAddresses(), ""); strings.HasPrefix(a, "100.") {
		addr = a + ":" + *port
	}
	fmt.Fprintln(os.Stderr, "msgtui imessage-bridge: serving Messages on", addr)
	return br.Serve(ctx, addr)
}

// installBridge makes it start at login (a LaunchAgent) and shows how to
// link.
func installBridge(token, port string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	home, _ := os.UserHomeDir()
	// a stable place for the program, which Full Disk Access is given to
	bin := filepath.Join(bridgeDir(), "msgtui")
	if self != bin {
		data, err := os.ReadFile(self)
		if err != nil {
			return err
		}
		if err := os.WriteFile(bin, data, 0o755); err != nil {
			return err
		}
	}
	plist := filepath.Join(home, "Library", "LaunchAgents", "io.iraven.msgtui.bridge.plist")
	content := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>Label</key><string>io.iraven.msgtui.bridge</string>
  <key>ProgramArguments</key><array><string>` + bin + `</string><string>imessage-bridge</string><string>--port</string><string>` + port + `</string></array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>StandardErrorPath</key><string>` + filepath.Join(bridgeDir(), "bridge.log") + `</string>
</dict></plist>
`
	if err := os.MkdirAll(filepath.Dir(plist), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(plist, []byte(content), 0o644); err != nil {
		return err
	}
	uid := fmt.Sprint(os.Getuid())
	_ = exec.Command("launchctl", "bootout", "gui/"+uid, plist).Run()
	if out, err := exec.Command("launchctl", "bootstrap", "gui/"+uid, plist).CombinedOutput(); err != nil {
		return fmt.Errorf("launchctl: %v %s", err, out)
	}
	_ = exec.Command("sh", "-c", "printf %s "+token+" | pbcopy").Run()
	fmt.Println("The iMessage bridge is installed and starts at every login.")
	fmt.Println()
	fmt.Println("Two permissions, once (System Settings > Privacy & Security):")
	fmt.Println("  1. Full Disk Access: press +, then Cmd-Shift-G, and add")
	fmt.Println("       " + bin)
	fmt.Println("  2. Automation: when it first sends, allow it to control Messages.")
	fmt.Println()
	fmt.Println("Then on the Linux computer run:  msgtui login imessage")
	fmt.Println("  address: http://" + firstOr(macAddresses(), "THIS-MAC") + ":" + port)
	fmt.Println("  token:   on this Mac's clipboard now (it is also in " + filepath.Join(bridgeDir(), "bridge.token") + ")")
	return nil
}

// macAddresses: the tailnet address first.
func macAddresses() []string {
	var ts, other []string
	ifs, _ := net.InterfaceAddrs()
	for _, a := range ifs {
		ip, _, err := net.ParseCIDR(a.String())
		if err != nil || ip.IsLoopback() || ip.To4() == nil {
			continue
		}
		if strings.HasPrefix(ip.String(), "100.") {
			ts = append(ts, ip.String())
		} else {
			other = append(other, ip.String())
		}
	}
	return append(ts, other...)
}

func firstOr(list []string, def string) string {
	if len(list) > 0 {
		return list[0]
	}
	return def
}

// --- this side ---------------------------------------------------------------

func imessageTokenKey(url string) string { return "imessage:" + url }

func imessageToken(url string) string {
	if url == "" {
		return ""
	}
	if t, err := keyring.Get("tui", imessageTokenKey(url)); err == nil {
		return t
	}
	if b, err := os.ReadFile(filepath.Join(configDir(), "imessage.token")); err == nil {
		return strings.TrimSpace(string(b))
	}
	return ""
}

func loginIMessage() error {
	cfg, _ := loadConfig()
	def := cfg.IMessage
	if def == "" {
		def = "http://" + guessMac() + ":" + bridgePort
	}
	fmt.Println("Link iMessage (through the Mac's bridge: msgtui imessage-bridge --install on the Mac)")
	fmt.Printf("The Mac's bridge address [%s]: ", def)
	line, _ := readLine()
	addr := strings.TrimSpace(line)
	if addr == "" {
		addr = def
	}
	if !strings.HasPrefix(addr, "http") {
		addr = "http://" + addr
	}
	if !strings.Contains(strings.TrimPrefix(strings.TrimPrefix(addr, "http://"), "https://"), ":") {
		addr += ":" + bridgePort
	}
	fmt.Print("The token (from the Mac's clipboard; hidden): ")
	token, err := readSecret()
	fmt.Println()
	if err != nil {
		return err
	}
	c := imessage.New(dataDir(), addr, token)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := c.Ping(ctx); err != nil {
		return fmt.Errorf("the bridge did not answer at %s: %v", addr, err)
	}
	if err := keyring.Set("tui", imessageTokenKey(addr), token); err != nil {
		if err := os.MkdirAll(configDir(), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(configDir(), "imessage.token"), []byte(token+"\n"), 0o600); err != nil {
			return err
		}
	}
	if err := setConfigValue("imessage", addr); err != nil {
		return err
	}
	fmt.Println("Linked iMessage. msgtui shows its chats now (restart msgtui serve if it runs).")
	return nil
}

// guessMac: a Mac on the tailnet.
func guessMac() string {
	out, err := exec.Command("tailscale", "status").Output()
	if err == nil {
		for _, line := range strings.Split(string(out), "\n") {
			f := strings.Fields(line)
			if len(f) >= 4 && f[3] == "macOS" {
				return f[0]
			}
		}
	}
	return "MAC-ADDRESS"
}

// signalLinkCmd is "msgtui signal-link" on the Mac: signal-cli links as a
// device of the phone's Signal (a code to scan), and the bridge serves it.
func signalLinkCmd() error {
	if runtime.GOOS != "darwin" {
		return errors.New("Signal links on the Mac: run msgtui signal-link there (after brew install signal-cli)")
	}
	bin := imessage.SignalCLI()
	if bin == "" {
		return errors.New("signal-cli is not installed: brew install signal-cli")
	}
	if err := os.MkdirAll(bridgeDir(), 0o700); err != nil {
		return err
	}
	cmd := exec.Command(bin, "link", "-n", "msgtui")
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	fmt.Println("On the phone: Signal > Settings > Linked devices > Link new device, and scan:")
	buf := make([]byte, 4096)
	var all strings.Builder
	shown := false
	for {
		n, rerr := out.Read(buf)
		all.Write(buf[:n])
		if !shown && strings.Contains(all.String(), "sgnl://") {
			line := all.String()[strings.Index(all.String(), "sgnl://"):]
			if i := strings.IndexAny(line, "\r\n"); i > 0 {
				fmt.Print(qrText(line[:i]))
				shown = true
			}
		}
		if rerr != nil {
			break
		}
	}
	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("Signal was not linked: %v", err)
	}
	account := ""
	if i := strings.Index(all.String(), "Associated with: "); i >= 0 {
		account = strings.Fields(all.String()[i+len("Associated with: "):])[0]
	}
	if account == "" {
		fmt.Print("Your Signal phone number (+31...): ")
		l, _ := readLine()
		account = strings.TrimSpace(l)
	}
	if err := os.WriteFile(filepath.Join(bridgeDir(), "signal.account"), []byte(account+"\n"), 0o600); err != nil {
		return err
	}
	uid := fmt.Sprint(os.Getuid())
	_ = exec.Command("launchctl", "kickstart", "-k", "gui/"+uid+"/io.iraven.msgtui.bridge").Run()
	fmt.Println("Linked Signal (" + account + "). The bridge serves it now; msgtui shows it after its next start.")
	return nil
}
