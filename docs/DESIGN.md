# msgtui

Apple's Messages in the terminal, for every service at once: WhatsApp,
Telegram and Slack. It replaces watui. One list of
conversations, one look for every message, and people instead of
accounts: a person from the contacts (contui) gathers all their
handles, so writing to Sara offers every way to reach her.

## Pieces

- **core**: the one model every service is turned into: `Chat`,
  `Message` (text, photo, video, voice, audio, file, sticker, location,
  contact), `Media` (kind, size, length, a small preview; downloaded only
  when asked), reactions, replies, receipts.
- **connectors**: one per service, all behind the same interface:
  start, chats, history, send (text, reply, file, photo, video, voice),
  download, mark read, the service's own names. Events (a message, an
  edit, a receipt, a chat change) come to the app on one channel.
  - WhatsApp: whatsmeow (from watui, the same linked device and history).
  - Telegram: gotd/td (pure Go, a user account).
  - iMessage: not done. Apple offers no sign-in for other apps, and a
    helper on the Mac reading Messages' database was not safe enough.
  - Slack: Slack's API with a browser sign-in.
  - Signal: signal-cli (linked as a device) run by msgtui as a local daemon.
- **people**: contacts (contui's cache) merged with what each service
  knows. Phone numbers are matched in E.164 form (the country from the
  config for local numbers), emails by address, Telegram and Slack by
  the numbers and emails they give. A handle with no contact is its own
  person, named as the service names it.
- **store**: what has been seen, per service, in the data folder; media
  files only when downloaded.
- **window**: Messages' layout in amtui's rounded panels: conversations
  on the left (tabs Favourites, People, Groups, Channels; a person's
  conversations across services merged, with service icons), the
  conversation on the right, each message a rounded box (theirs on the
  left, yours on the right in the service's colour), a boxed field to
  write at the bottom. Profile pictures are fetched (`avatars`, on);
  photo previews only with `pictures = on`. vim keys, `:` command line,
  `/` search, `?` help.
- **media**: shown as a card in the bubble: photo, video, voice note or
  file, with size and length. Nothing downloads by itself: `d`
  downloads, `o` opens (image viewer, player), `p` plays a voice note.
  Sending: `:photo PATH`, `:video PATH`, `:file PATH` (with path
  completion), and `ctrl-r` records a voice note (again to stop, enter
  sends, esc drops).
- **background**: `msgtui serve`, as watui serve: holds the connections
  with no window, tells new messages (notify = susu), and hands over to
  the window.
- **commands**: `msgtui unread|chats|read|send|people`, with `--json`,
  for susu.

## Phases

1. core, store, people, the WhatsApp connector, the window, media,
   serve, commands; watui retired (its session carried over).
2. Telegram (done). 3. Slack (done). 4. Signal (done). iMessage: dropped.
