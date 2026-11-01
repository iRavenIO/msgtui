# QA target: an offline msgtui with synthetic data

`scripts/qa-target.sh` runs a second, isolated msgtui so a GUI QA agent can
test the window without touching the owner's WhatsApp, Telegram or message
store.

```
scripts/qa-target.sh start    # make the root, seed, open the window
scripts/qa-target.sh status   # running?, network sockets, paths
scripts/qa-target.sh reset    # stop, then start with fresh data
scripts/qa-target.sh stop     # close the window, remove the root
```

The window is a foot terminal:

| | |
|---|---|
| class (app id) | `qa.msgtui` |
| title | `QAMsg` (foot's `locked-title=yes`, msgtui cannot change it) |
| program | `<root>/bin/qamsg`, a copy of `~/.local/bin/msgtui` (`QAMSG_SRC` overrides) |
| root | `/tmp/opencode/qa-msgtui` (`QA_TARGET_DIR` overrides) |

## Why it is offline

Nothing here connects, and this follows from the configuration, not from a
sandbox:

- **WhatsApp**: `whatsapp.db` is a directory. The connector reads
  `whatsapp.json` first (so its chats show), then fails in
  `sqlstore.New` ("the WhatsApp session cannot be opened ... unable to open
  database file") before it creates a client. It never pairs and never
  connects; no QR code is shown. (`connectors/whatsapp/whatsapp.go`, Start)
- **Telegram**: `telegram.session` does not exist, so the connector reports
  "not linked: msgtui login telegram" and waits. (`connectors/telegram/telegram.go`, Start)
- **Signal**: no `signal` number in the config: "not linked". **Slack**: no
  `slack-*.json`, so no connector at all.
- `avatars = off`, `pictures = off`, `notify = off`, `desktop = off`.

`start` samples `ss -tunap` for the qamsg pid for three seconds and stops
everything if a TCP or UDP socket appears; `status` checks again. The only
socket the process holds is its control socket,
`<root>/run/msgtui/control.sock` (unix).

## What is synthetic

Everything under the root is fake and made by `start`:

| Conversation | Service | Tab | What it holds |
|---|---|---|---|
| QA Person 1 | Telegram | Favourites, People | 2 unread; a three-paragraph message; Persian text; an edited message |
| QA Person 2 | Telegram | People | a very long single line; a photo and a PDF, both NOT downloaded; a failed message |
| QA Person 3 | Telegram | People | a reply with a quote; reactions; a deleted message; a forwarded one (yesterday) |
| QA Group | Telegram | Favourites, Groups | three senders; a voice note NOT downloaded; 1 unread |
| QA Channel | Telegram | Channels | two posts, one with a link preview (nothing is fetched) |
| QA Hidden Person | Telegram | Hidden (`gh`) | one message |
| QA Ignored Person | Telegram | Ignored (`gi`) | one message |
| QA Person 4 | WhatsApp | People | a video NOT downloaded |
| QA WhatsApp Group | WhatsApp | Groups | two messages |

Files: `telegram.json`, `whatsapp.json`, `favourites.json`, `lists.json` and
`config` in the root's `XDG_DATA_HOME/msgtui` and `XDG_CONFIG_HOME/msgtui`,
in the formats the connectors save. Times are relative to `start`, so the
list shows today, yesterday and a weekday. Read them back with the app
itself while the window runs (the CLI goes through the window's control
socket):

```
R=/tmp/opencode/qa-msgtui H=$R/home
env -i HOME=$H PATH=$R/shim:/usr/bin:/bin LANG=C.UTF-8 XDG_RUNTIME_DIR=$R/run \
  XDG_CONFIG_HOME=$H/.config XDG_DATA_HOME=$H/.local/share $R/bin/qamsg chats --all
```

### Not seeded (stays empty)

- **Profile pictures and photo previews**: avatars and pictures are off;
  avatars come only from a connected service. Every row shows a monogram.
- **Merged people**: a person with handles on several services needs
  contui's contacts snapshot; there is none, so every person has one service
  and `t` / ctrl+t / `:via` have nothing to switch between.
- **WhatsApp pairing QR** and the **live updates** (new messages arriving):
  both need a connection.
- **Signal and Slack** conversations.
- **Downloaded media**: nothing is downloaded, so `o`, `p` and `S` have no
  file; `d` fails because no service is connected.
- **Older history** (`K`): fails, no connection.

## Expected failures (correct behaviour here)

Sending, replying, reactions, `d`, `K` and read receipts fail with an error
in the status line, because no service is connected. The status line also
shows WhatsApp as stopped with the "cannot be opened" error.

## What is NOT isolated

- Separated by environment (`env -i`, own HOME and XDG dirs), not
  sandboxed: qamsg runs as the same user and could open the owner's files by
  absolute path.
- foot inherits the launcher's environment; only qamsg runs under `env -i`
  (no `WAYLAND_DISPLAY`, no session bus, no owner `XDG_RUNTIME_DIR`).
- `PATH` starts with `<root>/shim`, where `pw-record`, `ffmpeg`, `xdg-open`,
  `notify-send`, `susu`, `susu-omarchy`, `wl-copy`, `xclip` and the media
  players are stubs that exit 1. So ctrl+r cannot record, `R` cannot read
  aloud, `o` cannot open, and `y` cannot use wl-copy.
- The window is on the owner's desktop, like any other.

## Rules for a QA agent

May:

- operate the `QAMsg` window (class `qa.msgtui`) only: tabs, lists, find,
  help, `:` line, favourite, hide, ignore, `:set`, selection, scrolling,
  resizing;
- run `scripts/qa-target.sh` and the read-only qamsg CLI shown above.

Must not:

- send anything: no Enter in the write box with intent to deliver, no `r`
  reply, no `+` reaction, no `:photo`/`:video`/`:file`/`:audio`/`:voice`;
  they fail here, but the habit must not carry over to a real instance;
- download or open media (`d`, `o`, `p`, `S`) or ask for older messages
  (`K`);
- run `qamsg login ...` or `qamsg serve`, or put a session file in the root;
- touch the owner's real msgtui: its window, `~/.local/bin/msgtui`, the
  `msgtui-serve` systemd user service, `~/.config/msgtui` and
  `~/.local/share/msgtui` (the real WhatsApp and Telegram sessions);
- kill any process the script did not start (`stop` checks pid, executable
  and start time itself).
