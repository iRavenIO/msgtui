package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	signalc "gitlab.com/koushamad/msgtui/connectors/signal"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	qrcode "github.com/skip2/go-qrcode"
	"golang.org/x/term"

	"gitlab.com/koushamad/msgtui/connectors/telegram"
)

// The Telegram application (my.telegram.org) is put in at build time; the
// environment can give another.
var (
	telegramAppID   = ""
	telegramAppHash = ""
)

func telegramApp() telegram.App {
	id, hash := telegramAppID, telegramAppHash
	if v := os.Getenv("MSGTUI_TELEGRAM_API_ID"); v != "" {
		id, hash = v, os.Getenv("MSGTUI_TELEGRAM_API_HASH")
	}
	n, _ := strconv.Atoi(id)
	return telegram.App{ID: n, Hash: hash}
}

// loginCmd is "msgtui login telegram": a code to scan with the phone.
// (WhatsApp links in the window, from its own code.)
func loginCmd(args []string) error {
	which := "telegram"
	if len(args) > 0 {
		which = strings.ToLower(args[0])
	}
	switch which {
	case "slack":
		return loginSlack()
	case "signal":
		return loginSignal()
	case "telegram":
	default:
		return errors.New("msgtui login telegram|slack|signal (WhatsApp links in the window: open msgtui and scan its code)")
	}
	lock, err := sessionForWindow() // the background steps aside meanwhile
	if err != nil {
		return err
	}
	defer lock.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	c := telegram.New(dataDir(), telegramApp())
	fmt.Println("Link Telegram")
	fmt.Println()
	fmt.Println("On the phone: Telegram > Settings > Devices > Link Desktop Device, and scan:")
	name, err := c.Login(ctx, func(url string) {
		fmt.Print(qrText(url))
		fmt.Println("(a new code comes when this one expires; ctrl-c gives up)")
	}, func() (string, error) {
		fmt.Print("Your Telegram password (two-step verification): ")
		pw, err := readSecret()
		fmt.Println()
		return pw, err
	})
	if err != nil {
		return err
	}
	fmt.Printf("\nLinked Telegram%s. msgtui shows its chats now.\n", strings.TrimRight(" ("+strings.TrimSpace(name)+")", " ()"))
	return nil
}

// stdin is read through one reader, so answers piped in together are not
// lost between questions.
var stdin = bufio.NewReader(os.Stdin)

func readLine() (string, error) {
	return stdin.ReadString('\n')
}

func readSecret() (string, error) {
	if term.IsTerminal(int(os.Stdin.Fd())) {
		b, err := term.ReadPassword(int(os.Stdin.Fd()))
		return strings.TrimSpace(string(b)), err
	}
	line, err := stdin.ReadString('\n')
	return strings.TrimSpace(line), err
}

// qrText draws a QR code with half blocks, for a dark terminal.
func qrText(s string) string {
	q, err := qrcode.New(s, qrcode.Low)
	if err != nil {
		return s + "\n"
	}
	bm := q.Bitmap()
	var b strings.Builder
	for y := 0; y < len(bm); y += 2 {
		b.WriteString("  ")
		for x := range bm[y] {
			top := bm[y][x]
			bot := y+1 < len(bm) && bm[y+1][x]
			switch {
			case top && bot:
				b.WriteRune(' ')
			case top:
				b.WriteRune('▄')
			case bot:
				b.WriteRune('▀')
			default:
				b.WriteRune('█')
			}
		}
		b.WriteRune('\n')
	}
	return b.String()
}

// loginSignal links signal-cli as a device of the phone's Signal.
func loginSignal() error {
	bin := signalc.CLI()
	if bin == "" {
		return errors.New("signal-cli is not installed (Arch: yay -S signal-cli; macOS: brew install signal-cli)")
	}
	lock, err := sessionForWindow() // the background steps aside meanwhile
	if err != nil {
		return err
	}
	defer lock.Close()
	// signal-cli's JSON-RPC on stdin and stdout: startLink gives the code,
	// finishLink waits until the phone has scanned it
	cmd := exec.Command(bin, "jsonRpc")
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	outPipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	defer cmd.Process.Kill()
	answers := bufio.NewScanner(outPipe)
	answers.Buffer(make([]byte, 64<<10), 4<<20)
	call := func(id int, method string, params map[string]any) (map[string]any, error) {
		req, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
		if _, err := in.Write(append(req, '\n')); err != nil {
			return nil, err
		}
		for answers.Scan() {
			var r struct {
				ID     int            `json:"id"`
				Result map[string]any `json:"result"`
				Error  *struct {
					Message string `json:"message"`
				} `json:"error"`
			}
			if json.Unmarshal(answers.Bytes(), &r) != nil || r.ID != id {
				continue
			}
			if r.Error != nil {
				return nil, errors.New(r.Error.Message)
			}
			return r.Result, nil
		}
		return nil, errors.New("signal-cli stopped")
	}
	fmt.Println("Link Signal")
	fmt.Println()
	start, err := call(1, "startLink", map[string]any{})
	if err != nil {
		return fmt.Errorf("Signal: %v", err)
	}
	uri, _ := start["deviceLinkUri"].(string)
	if uri == "" {
		return errors.New("signal-cli gave no code to scan")
	}
	fmt.Println("On the phone: Signal > Settings > Linked devices > Link new device, and scan:")
	fmt.Print(qrText(uri))
	fmt.Println("(waiting for the phone; ctrl-c gives up)")
	done, err := call(2, "finishLink", map[string]any{"deviceLinkUri": uri, "deviceName": "msgtui"})
	if err != nil {
		return fmt.Errorf("Signal was not linked: %v", err)
	}
	account, _ := done["number"].(string)
	if account == "" {
		fmt.Print("Your Signal phone number (+31...): ")
		l, _ := readLine()
		account = strings.TrimSpace(l)
	}
	if err := setConfigValue("signal", account); err != nil {
		return err
	}
	fmt.Println("Linked Signal (" + account + "). msgtui shows it now; messages come from here on (Signal keeps no history).")
	return nil
}
