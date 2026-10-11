package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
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
	case "imessage":
		return loginIMessage()
	case "slack":
		return loginSlack()
	case "telegram":
	default:
		return errors.New("msgtui login telegram|imessage|slack (WhatsApp links in the window: open msgtui and scan its code)")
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
