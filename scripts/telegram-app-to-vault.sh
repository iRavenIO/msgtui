#!/usr/bin/env bash
# Keeps msgtui's Telegram app (from my.telegram.org/apps) in Vault, for the
# builds. The values are typed here, never shown.
set -euo pipefail
read -rp "api_id (the number): " id
read -rsp "api_hash (hidden): " hash; echo
[[ "$id" =~ ^[0-9]+$ ]] || { echo "api_id is a number"; exit 1; }
[[ "$hash" =~ ^[0-9a-f]{32}$ ]] || { echo "api_hash is 32 letters and digits (0-9, a-f)"; exit 1; }
printf '%s' "$hash" | vault kv put kv/platform/msgtui-telegram api_id="$id" api_hash=- >/dev/null
echo "Saved in Vault: kv/platform/msgtui-telegram"
