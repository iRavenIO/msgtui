# msgtui

Messages in the terminal: one messenger for every service, looking and
working like Apple's Messages, with vim's keys. WhatsApp works today;
Telegram, iMessage (through a Mac), Slack and Signal come next.

- A conversation is a person, not an account: someone's chats on every
  service are one conversation, joined through your contacts (contui).
- Photos, videos, voice messages and files show as cards; nothing
  downloads until you ask (`d`), then `o` opens, `p` plays, `S` saves.
- Send photos, videos and files (`:photo PATH`, with completion) and voice
  messages (`ctrl-r` records).
- Replies, reactions, read ticks, edits and deleted messages.
- `msgtui serve` stays connected in the background and can tell new
  messages to an assistant (`notify = susu`, or any command).

## Usage

```
msgtui                          the window (the first time: link WhatsApp with its code)
msgtui serve                    stay connected in the background (the window takes over)
msgtui unread [--json]          conversations with unread messages, and those messages
msgtui chats [QUERY] [--json]   conversations, newest first
msgtui read NAME [N] [--json]   the newest N messages (20) of a conversation
msgtui send NAME TEXT [--via whatsapp] [--file PATH]
msgtui config [KEY [VALUE]]     notify (off, susu, a command), country (31)
```

In the window, `?` shows every key and `:` opens the command line.

## Build

```
git clone https://gitlab.com/koushamad/msgtui.git
cd msgtui
CGO_ENABLED=0 go build -o msgtui .
```

One static file; voice messages need ffmpeg (and pw-record on Linux),
playing needs mpv or ffplay.

## License

MIT
