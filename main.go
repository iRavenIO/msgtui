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

	"gitlab.com/koushamad/tuikit/approve"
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
  msgtui reply SERVICE:ID TEXT [--file PATH]
                                  answer one message, in its own conversation (the
                                  conversation and the service come from the message)
  msgtui ignore list [--json]     the ignored conversations (never told to susu)
  msgtui ignore add NAME [--service whatsapp]      put a conversation on the ignore list
  msgtui ignore remove NAME [--service whatsapp]   take it off again
                                  (msgtui ignore NAME and msgtui unignore NAME still work)
  msgtui message SERVICE:ID [--json]   one message (as its notify event names it) and what it carries
  msgtui media SERVICE:ID         download that message's media; prints the file (never for an assistant)
  msgtui config [KEY [VALUE]]     notify (off, susu, a command), notify_scope (favourites,
                                  people, all), desktop (on, off), country (31)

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
	case "unread", "chats", "read", "send", "reply", "ignore", "unignore":
		return remoteCmd(out, cmd, args)
	case "message", "media":
		return messageCmd(out, cmd, args)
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
		fmt.Fprintf(out, "  %-12s %-10s %s\n", "notify", notifyName(cfg), configKeys["notify"])
		fmt.Fprintf(out, "  %-12s %-10s %s\n", "notify_scope", notifyScope(cfg), configKeys["notify_scope"])
		fmt.Fprintf(out, "  %-12s %-10s %s\n", "desktop", onOff(cfg.Desktop), configKeys["desktop"])
		fmt.Fprintf(out, "  %-12s %-10s %s\n", "country", cfg.Country, configKeys["country"])
		fmt.Fprintf(out, "  %-12s %-10s %s\n", "avatars", onOff(cfg.Avatars), configKeys["avatars"])
		fmt.Fprintf(out, "  %-12s %-10s %s\n", "pictures", onOff(cfg.Pictures), configKeys["pictures"])
		if cfg.Signal != "" {
			fmt.Fprintf(out, "  %-12s %-10s %s\n", "signal", "linked", "msgtui login signal links another number")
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
	service := fs.String("service", "", "")
	fs.SetOutput(io.Discard)
	rest, err := cli.ParseArgs(fs, args)
	if err != nil {
		return err
	}
	req := request{Cmd: cmd, All: *all, Via: *service}
	listing := false
	if cmd == "ignore" && len(rest) > 0 {
		switch rest[0] {
		case "list":
			if len(rest) > 1 {
				return errors.New("msgtui ignore list [--json]")
			}
			req.Cmd, listing, rest = "ignorelist", true, nil
		case "add":
			cmd, req.Cmd, rest = "ignore", "ignore", rest[1:]
		case "remove":
			cmd, req.Cmd, rest = "unignore", "unignore", rest[1:]
		}
	}
	switch cmd {
	case "chats":
		req.Query = strings.Join(rest, " ")
	case "ignore", "unignore":
		if len(rest) == 0 && !listing {
			return errors.New("msgtui ignore list | add NAME | remove NAME  [--service SERVICE]")
		}
		req.Chat = strings.Join(rest, " ")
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
	case "reply":
		if err := fillReplyRequest(&req, rest, *file); err != nil {
			return err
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
	if listing && len(resp.Threads) > 0 {
		for _, t := range resp.Threads {
			fmt.Fprintf(out, "%-40s %s\n", t.Name, strings.Join(t.Services, ","))
		}
		return nil
	}
	if !listing && (cmd == "ignore" || cmd == "unignore") && len(resp.Threads) == 1 {
		fmt.Fprintf(out, "%s: %s\n", resp.Threads[0].Name, map[string]string{"ignore": "ignored", "unignore": "back in its tab"}[cmd])
		return nil
	}
	if len(resp.Threads) == 0 {
		fmt.Fprintln(out, map[string]string{"unread": "No unread messages.", "chats": "No conversations.", "ignore": "No ignored conversations."}[cmd])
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
	if cmd == "send" || cmd == "reply" {
		fmt.Fprintln(out, "Sent.")
	}
	return nil
}

// messageCmd is "msgtui message REF [--json]" (one message and what it
// carries) and "msgtui media REF" (downloads its media, prints the file);
// REF is "service:id", as the notify event names the message.
func messageCmd(out io.Writer, cmd string, args []string) error {
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "")
	fs.SetOutput(io.Discard)
	rest, err := cli.ParseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return fmt.Errorf("msgtui %s SERVICE:ID", cmd)
	}
	if cmd == "media" && approve.FromAgent(os.Getpid()) {
		return errAgentMedia // also when no msgtui runs and this process reads itself
	}
	resp, err := ask(request{Cmd: cmd, Ref: rest[0]})
	if err != nil {
		return err
	}
	if resp.Error != "" {
		return errors.New(resp.Error)
	}
	if cmd == "media" {
		fmt.Fprintln(out, resp.Path)
		return nil
	}
	if *asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(resp.Message)
	}
	m := resp.Message
	text := m.Text
	if m.Media != "" {
		text = strings.TrimSpace(m.Media + " " + text)
	}
	fmt.Fprintf(out, "%s  %s %s: %s\n", m.Where, m.Time.Local().Format("15:04"), m.From, text)
	return nil
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

// fillReplyRequest reads "msgtui reply REF TEXT". REF is a message, as
// a notify event names it ("whatsapp:ABC123"); the conversation and the
// service come from that message, so neither is given here and neither
// can be got wrong.
func fillReplyRequest(req *request, rest []string, file string) error {
	if len(rest) < 2 && !(len(rest) == 1 && file != "") {
		return errors.New("msgtui reply REF TEXT [--file PATH]")
	}
	req.Ref = rest[0]
	req.Text = strings.Join(rest[1:], " ")
	if file != "" {
		req.Path = file
	}
	return nil
}
