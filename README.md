# msgtui

Messages in the terminal: one messenger for every service, looking and
working like Apple's Messages, with vim's keys. WhatsApp, Telegram, Slack and Signal (through signal-cli).

- A conversation is a person, not an account: someone's chats on every
  service are one conversation, joined through your contacts (contui).
- Photos, videos, voice messages and files show as cards; nothing
  downloads until you ask (`d`), then `o` opens, `p` plays, `S` saves.
- Send photos, videos and files (`:photo PATH`, with completion) and voice
  messages (`ctrl-r` records).
- Replies, reactions, read ticks, edits and deleted messages.
- Four tabs: Favourites, People, Groups, Channels (`1`-`4`, `f` marks a
  favourite). `H` hides a conversation and `I` ignores it; `gh` and `gi`
  show them. Hidden and ignored conversations are never told to an
  assistant and never listed for one.
- Rounded panels, each message in its own box, profile pictures where the
  terminal draws them (foot, WezTerm, iTerm2), colours from the Omarchy
  theme. Photo previews only with `pictures = on`.
- A link shows the preview the sender's app made (title, description,
  site), as WhatsApp and Telegram carry it; nothing is fetched from the web.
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
msgtui message SERVICE:ID [--json]   one message: its media, its link preview
msgtui media SERVICE:ID         download a message's media (never for an assistant)
msgtui login telegram|slack|signal   link another service (WhatsApp links in the window)
msgtui config [KEY [VALUE]]     notify (off, susu, a command), notify_scope (people),
                                country (31), avatars (on), pictures (off)
```

In the window, `?` shows every key and `:` opens the command line.

With `--json`, `unread`, `chats` and `read` give each conversation as
`key`, `name`, `services`, `unread`, `last`, `group` (when true), and
these optional keys, left out when they do not apply:

- `kind`: `person`, `group` or `channel` (the same rule as `chat_kind`).
- `muted`: `true` when the conversation is muted on its service. `unread`
  skips muted conversations; `chats` lists them with their unread count.
- `favourite`: `true` when it is in the Favourites tab.
- `avatar`: the path of its profile picture, when that file is on disk
  already. Asking never starts a download.

A conversation can be named by its `key` (exact, tried first), a chat id,
its name, or part of its name. Names are not unique; keys are.

Each message has `id`, `service`, `from`, `from_me`, `time`, `kind`
(`text`, `photo`, `video`, `voice`, `audio`, `file`, `sticker`, ...),
`text`, `media` (a label), `unread`, and optionally `file_name`,
`file_size` (bytes), `reply_to` (the id of the message it answers),
`edited` and `deleted`. No file content and no thumbnail is in a list;
`message REF` and `media REF` are unchanged.

## Events

With `notify` on, each new message is handed over as a JSON list of
events (tuikit's notify format: `source`, `kind`, `id`, `title`, `short`,
`detail`, `account`, `sender`, `known`, `personal`, `at`, `expires`) with
two more optional keys:

- `chat_kind`: `person`, `group` or `channel`, from the service's own
  conversation type. WhatsApp: a group JID is a group, a newsletter is a
  channel. Telegram: a basic group and a supergroup are groups, a
  broadcast channel is a channel. Slack: a direct message is a person, a
  group DM is a group, a channel is a channel. Signal: a group is a group.
- `favourite`: `true` when the conversation is in the Favourites tab (left
  out when it is not).

A reader that does not know these keys reads the event as before. Hidden
and ignored conversations never produce an event.

`notify_scope` says which conversations get one at all:

- `favourites`: only conversations in the Favourites tab, person, group or
  channel alike. If the Favourites list cannot be read, nothing is told
  and msgtui says so once on stderr.
- `people` (default): every person-to-person conversation, plus favourite
  groups and channels. While nothing is starred at all, groups and
  channels are told too.
- `all`: everything that is not hidden or ignored.

## Build

```
git clone https://gitlab.com/koushamad/msgtui.git
cd msgtui
CGO_ENABLED=0 go build -o msgtui .
```

One static file; voice messages need ffmpeg (and pw-record on Linux),
playing needs mpv or ffplay, Signal needs signal-cli.

## License

MIT

## Installing

```sh
./scripts/install.sh
```

It builds with the Telegram app injected from Vault
(`kv/platform/msgtui-telegram`) and **refuses to install a binary that
does not carry it**. A plain `go build` produces something that looks
fine, runs fine, and cannot link Telegram; installing one of those over
a working binary breaks nothing until the next time the app is needed.
The script checks the built binary before replacing anything, and keeps
the previous one at `msgtui.previous` so a rollback is one `mv`.

The credential is read into a variable and passed to the linker. It is
never printed and never written to a file.
