package main

import (
	"bufio"
	"context"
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
	cmd := exec.Command(bin, "link", "-n", "msgtui")
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	fmt.Println("Link Signal")
	fmt.Println()
	fmt.Println("On the phone: Signal > Settings > Linked devices > Link new device, and scan:")
	var all strings.Builder
	shown := false
	buf := make([]byte, 4096)
	for {
		n, rerr := out.Read(buf)
		all.Write(buf[:n])
		if text := all.String(); !shown && strings.Contains(text, "sgnl://") {
			line := text[strings.Index(text, "sgnl://"):]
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
		if f := strings.Fields(all.String()[i+len("Associated with: "):]); len(f) > 0 {
			account = f[0]
		}
	}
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
