package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"gitlab.com/koushamad/tuikit/cli"
)

var version = "dev"

const usage = `msgtui: Messages in the terminal, for WhatsApp, Telegram, Slack and Signal

  msgtui                          the window (the first time: link WhatsApp with its code)
  msgtui login telegram           link Telegram (a code to scan with the phone)
  msgtui login slack              link a Slack workspace (again for more)
  msgtui login signal             link Signal (needs signal-cli; a code to scan with the phone)
  msgtui serve                    stay connected in the background (the window takes over)
  msgtui unread [--json]          conversations with unread messages, and those messages
  msgtui chats [QUERY] [--json]   conversations, newest first
  msgtui read NAME [N] [--json]   the newest N messages (20) of a conversation
  msgtui send NAME TEXT [--via whatsapp] [--file PATH]
  msgtui config [KEY [VALUE]]     notify (off, susu, a command), country (31)

A conversation is a person (with every service they are on) or a group;
NAME is its name, or a part of one. Hidden and ignored conversations are
left out unless --all (and never told to susu).
`

func main() {
	cmd, args := "", []string(nil)
	if len(os.Args) > 1 {
		cmd, args = os.Args[1], os.Args[2:]
	}
	if err := dispatch(cmd, args, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "msgtui:", err)
		os.Exit(1)
	}
}

func dispatch(cmd string, args []string, out io.Writer) error {
	switch cmd {
	case "":
		return runWindow()
	case "-h", "--help", "help":
		fmt.Fprint(out, usage)
		return nil
	case "-v", "--version", "version":
		fmt.Fprintln(out, "msgtui", version)
		return nil
	case "serve":
		return serve()
	case "login":
		return loginCmd(args)
	case "config":
		return configCmd(out, args)
	case "unread", "chats", "read", "send":
		return remoteCmd(out, cmd, args)
	}
	return fmt.Errorf("unknown command %q; see msgtui help", cmd)
}

func configCmd(out io.Writer, args []string) error {
	if len(args) == 0 {
		cfg, err := loadConfig()
		if err != nil {
			return err
		}
		fmt.Fprintln(out, "Settings in", configPath()+":")
		fmt.Fprintf(out, "  %-8s %-10s %s\n", "notify", notifyName(cfg), configKeys["notify"])
		fmt.Fprintf(out, "  %-8s %-10s %s\n", "country", cfg.Country, configKeys["country"])
		fmt.Fprintf(out, "  %-8s %-10s %s\n", "avatars", onOff(cfg.Avatars), configKeys["avatars"])
		fmt.Fprintf(out, "  %-8s %-10s %s\n", "pictures", onOff(cfg.Pictures), configKeys["pictures"])
		if cfg.Signal != "" {
			fmt.Fprintf(out, "  %-8s %-10s %s\n", "signal", "linked", "msgtui login signal links another number")
		}
		return nil
	}
	if len(args) == 1 {
		return errors.New("msgtui config KEY VALUE")
	}
	return setConfigValue(args[0], strings.Join(args[1:], " "))
}

func remoteCmd(out io.Writer, cmd string, args []string) error {
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "")
	via := fs.String("via", "", "")
	file := fs.String("file", "", "")
	all := fs.Bool("all", false, "")
	fs.SetOutput(io.Discard)
	rest, err := cli.ParseArgs(fs, args)
	if err != nil {
		return err
	}
	req := request{Cmd: cmd, All: *all}
	switch cmd {
	case "chats":
		req.Query = strings.Join(rest, " ")
	case "read":
		if len(rest) == 0 {
			return errors.New("msgtui read NAME [N]")
		}
		if n, err := fmt.Sscanf(rest[len(rest)-1], "%d", &req.N); err == nil && n == 1 && len(rest) > 1 {
			rest = rest[:len(rest)-1]
		}
		req.Chat = strings.Join(rest, " ")
	case "send":
		if len(rest) < 2 && !(len(rest) == 1 && *file != "") {
			return errors.New("msgtui send NAME TEXT [--file PATH] [--via SERVICE]")
		}
		req.Chat, req.Via = rest[0], *via
		req.Text = strings.Join(rest[1:], " ")
		if *file != "" {
			req.Path = *file
		}
	}
	resp, err := ask(req)
	if err != nil {
		return err
	}
	if resp.Error != "" {
		return errors.New(resp.Error)
	}
	if *asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if resp.Threads == nil {
			resp.Threads = []threadOut{}
		}
		return enc.Encode(resp.Threads)
	}
	if len(resp.Threads) == 0 {
		fmt.Fprintln(out, map[string]string{"unread": "No unread messages.", "chats": "No conversations."}[cmd])
		return nil
	}
	now := time.Now()
	for _, t := range resp.Threads {
		line := t.Name
		if t.Unread > 0 {
			line += fmt.Sprintf("  (%d unread)", t.Unread)
		}
		fmt.Fprintf(out, "%-40s %s  %s\n", line, strings.Join(t.Services, ","), whenLabel(t.Last, now))
		for _, m := range t.Messages {
			text := m.Text
			if m.Media != "" {
				text = strings.TrimSpace(m.Media + " " + text)
			}
			fmt.Fprintf(out, "  %s %s: %s\n", m.Time.Local().Format("15:04"), m.From, text)
		}
	}
	if cmd == "send" {
		fmt.Fprintln(out, "Sent.")
	}
	return nil
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}
