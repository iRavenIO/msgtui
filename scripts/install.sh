#!/usr/bin/env bash
# Build and install msgtui WITH the build-time configuration it needs,
# and refuse to replace a working binary with one that lacks it.
#
# Why this exists. msgtui's Telegram app id and hash are injected at
# link time from Vault; a plain `go build` produces a binary that looks
# fine, runs fine, and cannot link or re-link Telegram. Installing one
# of those over a working binary is a silent regression — nothing fails
# until the next time Telegram needs the app. It has happened (to
# mailtui's Google client, in the same way, on the same afternoon).
#
# So: build, CHECK that the result carries what it needs, and only then
# replace the installed binary, keeping the previous one beside it for a
# one-line rollback.
#
# The credentials are read into variables and passed to the linker. They
# are never printed, never written to a file, never committed.
set -euo pipefail

BIN="${BIN:-$HOME/.local/bin}"
NAME=msgtui
cd "$(dirname "$0")/.."

need() { command -v "$1" >/dev/null || { echo "$NAME install: $1 is required" >&2; exit 1; }; }
need go
need vault

VERSION="$(git describe --tags --always --dirty 2>/dev/null || echo dev)"

AID="$(vault kv get -field=api_id kv/platform/msgtui-telegram)"
AH="$(vault kv get -field=api_hash kv/platform/msgtui-telegram)"
MARK="$AH"   # the app hash is what the built binary must contain
if [ -z "$AID" ] || [ -z "$AH" ]; then
  echo "$NAME install: no Telegram app in Vault (kv/platform/msgtui-telegram); refusing to build a binary that cannot link Telegram" >&2
  exit 1
fi

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
go build -trimpath \
  -ldflags "-s -w -X main.version=$VERSION -X main.telegramAppID=$AID -X main.telegramAppHash=$AH" \
  -o "$TMP/$NAME" .
unset AID AH

# The check that makes this script worth having: the built binary must
# actually contain the app hash it was linked with.
#
# The first version of this asked the binary itself — `msgtui login
# telegram` — and a build with no app says so in as many words. But
# while a msgtui window holds the connections it answers "another
# msgtui window holds the connections" FIRST and never reaches that
# message, so the probe passed a credential-less build straight through
# and installed it over the working one. Looking for the value is
# dull and cannot be talked out of it.
#
# Counted rather than `grep -q`: under `set -o pipefail`, grep -q exits
# on its first match and SIGPIPEs the writer, so the pipeline reports
# failure on SUCCESS.
found="$(strings -n 16 "$TMP/$NAME" | grep -cF "$MARK" || true)"
unset MARK
if [ "${found:-0}" -lt 1 ]; then
  echo "$NAME install: the build does not carry its Telegram app; refusing to install it over a working binary" >&2
  exit 1
fi
"$TMP/$NAME" --version >/dev/null

install -d "$BIN"
if [ -x "$BIN/$NAME" ]; then
  cp -p "$BIN/$NAME" "$BIN/$NAME.previous"
fi
install -m755 "$TMP/$NAME" "$BIN/$NAME"
echo "$NAME install: $VERSION -> $BIN/$NAME ($(sha256sum "$BIN/$NAME" | cut -c1-12))"
echo "$NAME install: previous kept at $BIN/$NAME.previous (mv it back to roll back)"
