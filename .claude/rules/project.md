# msgtui

Shared standard for all our tools (platforms, design, accounts, releases): `../tuikit/.claude/rules/project.md`. Read it before working here.

- One messenger of our own for all services, merged with the contact list. It replaces watui. No Matrix bridges and no Mac bridge.
- Services: WhatsApp and Telegram are linked (Telegram app in Vault `kv/platform/msgtui-telegram`). Slack and
  Signal come next. iMessage is dropped; do not bring it back unless Apple offers an official sign-in.
- watui must not run again on the WhatsApp link. `msgtui-serve` holds it.
- Look: like iMessage, with rounded panels and tabs Favourites, People, Groups, Channels.
- Downloads: profile pictures download by default; photo previews are off by default; video and voice only
  on request.
- Hide and Ignore lists exist. Hidden and ignored conversations are never given to susu.
- Media: nothing downloads by itself except profile pictures. The person can send photos, voice and video.
- The Telegram app ID and hash are injected with `-ldflags -X main.telegramAppID` and `-X main.telegramAppHash`.
- `msgtui-serve` (systemd user) runs with notify = susu. The `?` help must be complete.
