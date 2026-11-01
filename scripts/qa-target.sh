#!/usr/bin/env bash
# qa-target.sh: an isolated, offline msgtui with synthetic conversations,
# for desktop QA of the window.
#
#   scripts/qa-target.sh start | stop | status | reset
#
# start makes a throwaway root (default /tmp/opencode/qa-msgtui, or
# $QA_TARGET_DIR) with its own HOME, XDG_RUNTIME_DIR (0700),
# XDG_CONFIG_HOME, XDG_DATA_HOME, XDG_STATE_HOME and XDG_CACHE_HOME, seeds
# synthetic Telegram and WhatsApp stores there, and opens one terminal:
#
#   foot --app-id qa.msgtui --title QAMsg  running  <root>/bin/qamsg
#
# qamsg is a copy of ~/.local/bin/msgtui (override with QAMSG_SRC).
#
# Offline by configuration (see docs/qa-target.md for the code it rests on):
#   - Telegram: telegram.session is absent, so the connector says "not
#     linked" and waits without dialling (connectors/telegram Start)
#   - WhatsApp: whatsapp.db is a DIRECTORY, so opening the session fails in
#     sqlstore.New before a client exists; the connector stops with an
#     error and never connects or pairs (connectors/whatsapp Start). Its
#     store whatsapp.json is read before that, so its chats still show.
#   - Signal: no number in the config; Slack: no slack-*.json teams
#   - avatars and pictures are off, notify is off, desktop is off
#   start checks with ss that no started process holds an inet socket and
#   stops everything if one does.
#
# Isolation: separated by environment (env -i, own HOME and XDG dirs), NOT
# sandboxed. qamsg runs as the same user and could open the owner's files
# by absolute path; foot itself inherits the launcher's environment.
#   - qamsg runs without WAYLAND_DISPLAY, DBUS_SESSION_BUS_ADDRESS and the
#     owner's XDG_RUNTIME_DIR: it reaches no PipeWire, no session bus, no
#     owner control socket and no owner session lock
#   - PATH starts with <root>/shim, where pw-record, ffmpeg, xdg-open,
#     notify-send, susu, susu-omarchy and the media players are stubs that
#     only fail, so recording, read aloud, opening and playing do nothing
#   - stop kills only the pids recorded in <root>/pids, after checking each
#     is still the process start started (same executable and start time;
#     foot must also carry --app-id qa.msgtui), and removes the root only if
#     it is a real directory (not a symlink) under /tmp/opencode, or the
#     given $QA_TARGET_DIR, and holds the .qa-target marker start wrote
#
# The QA agent may operate the QAMsg window only. See docs/qa-target.md.
set -euo pipefail

base_default=/tmp/opencode
root=${QA_TARGET_DIR:-$base_default/qa-msgtui}
src=${QAMSG_SRC:-$HOME/.local/bin/msgtui}

app_id=qa.msgtui
title=QAMsg

die() { echo "qa-target: $*" >&2; exit 1; }

# The root must be absolute, normalised, not "/" and not a symlink.
check_root() {
	case $root in
	/*) ;;
	*) die "QA_TARGET_DIR must be an absolute path: $root" ;;
	esac
	case $root in
	*/../* | */.. | */./* | */. | *//*) die "QA_TARGET_DIR must be a normalised path: $root" ;;
	esac
	[ "$root" != / ] || die "refusing / as the root"
	if [ -z "${QA_TARGET_DIR:-}" ]; then
		case $root in
		"$base_default"/?*) ;;
		*) die "root $root is not under $base_default" ;;
		esac
	fi
	if [ -L "$root" ]; then die "root $root is a symlink"; fi
	if [ -e "$root" ] && [ ! -d "$root" ]; then die "root $root is not a directory"; fi
	return 0
}

home=$root/home
run=$root/run
cfg=$home/.config
data=$home/.local/share
bin=$root/bin
shim=$root/shim
pids=$root/pids
marker=$root/.qa-target

check_root

iso=(env -i HOME="$home" PATH="$shim:/usr/bin:/bin" USER="${USER:-qa}" LANG=C.UTF-8
	XDG_RUNTIME_DIR="$run" XDG_CONFIG_HOME="$cfg" XDG_DATA_HOME="$data"
	XDG_STATE_HOME="$home/.local/state" XDG_CACHE_HOME="$home/.cache")

# starttime PID: field 22 of /proc/PID/stat (clock ticks since boot).
# The comm field may hold spaces and parens, so count from the last ')'.
starttime() {
	local s f
	s=$(cat "/proc/$1/stat" 2>/dev/null) || return 1
	s=${s##*)}
	read -r -a f <<<"$s"
	[[ ${f[19]:-} =~ ^[0-9]+$ ]] || return 1
	printf '%s\n' "${f[19]}"
}

# record NAME PID EXE. Line format: NAME PID START EXE.
record() {
	local t
	t=$(starttime "$2") || t=-
	printf '%s %s %s %s\n' "$1" "$2" "$t" "$(realpath "$3")" >>"$pids"
}

# alive NAME PID START EXE: true only if the pid still is the process
# start started.
alive() {
	local name=$1 pid=$2 start=$3 exe=$4 now
	[[ $pid =~ ^[0-9]+$ && $start =~ ^[0-9]+$ ]] || return 1
	[ -n "$exe" ] || return 1
	[ -d "/proc/$pid" ] || return 1
	[ "$(readlink "/proc/$pid/exe" 2>/dev/null)" = "$exe" ] || return 1
	now=$(starttime "$pid") || return 1
	[ "$now" = "$start" ] || return 1
	if [ "$name" = foot ]; then
		tr '\0' '\n' 2>/dev/null <"/proc/$pid/cmdline" |
			awk -v id="$app_id" 'p && $0 == id { f = 1 } { p = ($0 == "--app-id") } END { exit !f }' ||
			return 1
	fi
	return 0
}

pid_of() { [ -f "$pids" ] && awk -v n="$1" '$1 == n { print $2; exit }' "$pids"; }

running() {
	[ -f "$pids" ] || return 1
	local name pid start exe
	while read -r name pid start exe; do
		if [ "$name" = qamsg ] && alive "$name" "$pid" "$start" "$exe"; then return 0; fi
	done <"$pids"
	return 1
}

# inet_sockets: the TCP/UDP sockets held by the recorded live pids, if any.
inet_sockets() {
	local name pid start exe
	[ -f "$pids" ] || return 0
	while read -r name pid start exe; do
		[ "$name" = qamsg ] || continue
		alive "$name" "$pid" "$start" "$exe" || continue
		ss -tunapH 2>/dev/null | grep -F "pid=$pid," || true
	done <"$pids"
}

make_shims() {
	mkdir -p "$shim"
	local p
	for p in pw-record parecord arecord ffmpeg xdg-open open notify-send susu susu-omarchy \
		mpv ffplay vlc cvlc paplay pw-play aplay wl-copy xclip; do
		printf '#!/bin/sh\necho "qa-target: %s is disabled here" >&2\nexit 1\n' "$p" >"$shim/$p"
		chmod 0755 "$shim/$p"
	done
}

seed() {
	mkdir -p "$data/msgtui" "$cfg/msgtui"
	cat >"$cfg/msgtui/config" <<'EOF'
notify = off
desktop = off
avatars = off
pictures = off
EOF
	# The WhatsApp session path is a directory: the connector cannot open
	# it and stops before it makes a client (no pairing, no connection).
	mkdir -p "$data/msgtui/whatsapp.db"
	python3 -I - "$data/msgtui" <<'EOF'
import json, os, sys
from datetime import datetime, timedelta, timezone

d = sys.argv[1]
now = datetime.now(timezone.utc).replace(microsecond=0)
def t(minutes_ago):
    return (now - timedelta(minutes=minutes_ago)).strftime("%Y-%m-%dT%H:%M:%SZ")

def write(name, obj):
    p = os.path.join(d, name)
    with open(p + ".tmp", "w", encoding="utf-8") as f:
        json.dump(obj, f, ensure_ascii=False, indent=1)
    os.chmod(p + ".tmp", 0o600)
    os.rename(p + ".tmp", p)

# --- Telegram (telegram.json, connectors/telegram storeFile) ---------------
TG = "telegram"
def h(uid, name):
    return {"service": TG, "id": uid, "name": name}
ME = h("u1", "QA Me")
msgs, chats, n = {}, {}, [100]
def m(chat, frm, ago, text="", kind="text", **kw):
    n[0] += 1
    x = {"service": TG, "chat": chat, "id": str(n[0]), "from": frm, "time": t(ago),
         "kind": kind, "tgid": n[0]}
    if text:
        x["text"] = text
    if frm["id"] == "u1":
        x["from_me"] = True
        x.setdefault("status", 3)
    x.update(kw)
    msgs.setdefault(chat, []).append(x)
    return x
def chat(cid, name, ago, unread=0, **kw):
    c = {"service": TG, "id": cid, "name": name, "last": t(ago)}
    if unread:
        c["unread"] = unread
    c.update(kw)
    chats[cid] = c

p1, p2, p3 = h("u101", "QA Person 1"), h("u102", "QA Person 2"), h("u103", "QA Person 3")
p5, p6 = h("u105", "QA Hidden Person"), h("u106", "QA Ignored Person")

long_para = ("Synthetic paragraph one. This is a fake message written for interface testing. "
             "It has several sentences so that it wraps over more than one line in a normal window.\n\n"
             "Synthetic paragraph two. It follows an empty line, so the bubble must keep the gap "
             "between the two paragraphs and wrap each of them on its own.\n\n"
             "Synthetic paragraph three, the last one. Nothing here is real.")
persian = "سلام! این یک پیام آزمایشی است. QA Person 1 این را برای آزمون رابط نوشته است."
long_line = "Synthetic-long-line:" + "-".join("segment%02d" % i for i in range(1, 61)) + ":end"

chat("u101", "QA Person 1", 2, unread=2, **{"with": p1})
m("u101", p1, 120, "Synthetic hello from QA Person 1.")
m("u101", ME, 110, "Synthetic reply from me.")
m("u101", p1, 100, long_para)
m("u101", ME, 90, "Another synthetic line from me, edited once.", edited=True)
m("u101", p1, 3, persian, unread=True)
m("u101", p1, 2, "Synthetic unread message: please read me.", unread=True)

chat("u102", "QA Person 2", 30, **{"with": p2})
m("u102", p2, 50, long_line)
m("u102", ME, 45, "Synthetic answer to the long line.")
m("u102", p2, 40, "Synthetic photo, not downloaded.", kind="photo",
  media={"mime": "image/jpeg", "name": "qa-photo.jpg", "size": 123456, "width": 800, "height": 600})
m("u102", p2, 35, "", kind="file",
  media={"mime": "application/pdf", "name": "qa-document.pdf", "size": 2048000})
m("u102", ME, 30, "Synthetic message that failed to send.", status=4)

chat("u103", "QA Person 3", 60 * 26, **{"with": p3})
first = m("u103", p3, 60 * 27, "Synthetic question: does the reply quote show?")
m("u103", ME, 60 * 26 + 30, "Synthetic answer quoting the question.",
  reply={"id": first["id"], "from": "QA Person 3", "text": first["text"]})
m("u103", p3, 60 * 26, "Synthetic message with reactions.",
  reactions={"u1": "👍", "u103": "❤️"})
m("u103", p3, 60 * 26 - 1, "", deleted=True)
m("u103", p3, 60 * 26 - 2, "Synthetic forwarded message.", forwarded=True)

chat("c201", "QA Group", 15, unread=1, group=True)
m("c201", p1, 70, "Synthetic group message from QA Person 1.")
m("c201", p2, 65, "Synthetic group message from QA Person 2.")
m("c201", ME, 60, "Synthetic group message from me.")
m("c201", p3, 20, "", kind="voice",
  media={"mime": "audio/ogg", "name": "qa-voice.ogg", "size": 20480, "duration": 7000000000})
m("c201", p1, 15, "Synthetic unread group message.", unread=True)

chat("ch301", "QA Channel", 60 * 50, group=True, channel=True)
chn = h("ch301", "QA Channel")
m("ch301", chn, 60 * 52, "Synthetic channel post one.")
m("ch301", chn, 60 * 50, "Synthetic channel post with a link: https://example.invalid/qa",
  link={"url": "https://example.invalid/qa", "title": "QA Example (synthetic)",
        "description": "A fake link preview; nothing is fetched.", "site": "example.invalid"})

chat("u105", "QA Hidden Person", 300, **{"with": p5})
m("u105", p5, 300, "Synthetic message in a hidden conversation.")
chat("u106", "QA Ignored Person", 400, **{"with": p6})
m("u106", p6, 400, "Synthetic message in an ignored conversation.")

def peer(kind, i):
    return {"k": kind, "id": i, "h": 0}
peers = {"u101": peer("user", 101), "u102": peer("user", 102), "u103": peer("user", 103),
         "u105": peer("user", 105), "u106": peer("user", 106),
         "c201": peer("chat", 201), "ch301": peer("channel", 301)}
users = {}
write("telegram.json", {"version": 1, "self": 1, "chats": chats, "peers": peers,
                        "users": users, "messages": msgs})

# --- WhatsApp (whatsapp.json, connectors/whatsapp storeFile) ---------------
WA = "whatsapp"
p4 = {"service": WA, "id": "999000000004@s.whatsapp.net", "name": "QA Person 4"}
wme = {"service": WA, "id": "999000000001@s.whatsapp.net", "name": "QA Me"}
gid = "999000000001-1700000000@g.us"
wmsgs = {}
def w(chat, frm, ago, text="", kind="text", **kw):
    n[0] += 1
    x = {"service": WA, "chat": chat, "id": "QA%06d" % n[0], "from": frm, "time": t(ago), "kind": kind}
    if text:
        x["text"] = text
    if frm is wme:
        x["from_me"] = True
        x.setdefault("status", 2)
    x.update(kw)
    wmsgs.setdefault(chat, []).append(x)
wchats = {
    p4["id"]: {"service": WA, "id": p4["id"], "name": "QA Person 4", "with": p4, "last": t(8)},
    gid: {"service": WA, "id": gid, "name": "QA WhatsApp Group", "group": True, "last": t(60 * 6)},
}
w(p4["id"], p4, 12, "Synthetic WhatsApp message from QA Person 4.")
w(p4["id"], wme, 10, "Synthetic WhatsApp reply from me.")
w(p4["id"], p4, 8, "Synthetic video, not downloaded.", kind="video",
  media={"mime": "video/mp4", "name": "qa-video.mp4", "size": 5242880, "duration": 15000000000,
         "width": 640, "height": 360})
w(gid, p4, 60 * 7, "Synthetic message in the WhatsApp group.")
w(gid, wme, 60 * 6, "Synthetic answer in the WhatsApp group.")
write("whatsapp.json", {"version": 1, "chats": wchats, "messages": wmsgs,
                        "names": {p4["id"]: "QA Person 4"}})

# --- favourites and lists (thread keys, people.Threads) --------------------
write("favourites.json", ["handle:telegram:u101", "group:telegram:c201"])
write("lists.json", {"hidden": ["handle:telegram:u105"], "ignored": ["handle:telegram:u106"]})
EOF
}

cmd_start() {
	if running; then die "already running (scripts/qa-target.sh status)"; fi
	if [ -e "$root" ]; then die "$root exists from an earlier run: scripts/qa-target.sh stop first"; fi
	command -v foot >/dev/null || die "foot is not installed"
	command -v ss >/dev/null || die "ss is not installed (needed to check the target is offline)"
	[ -x "$src" ] || die "missing $src (set QAMSG_SRC)"

	umask 077
	mkdir -p "$root"
	: >"$marker"
	mkdir -p "$home" "$cfg" "$data" "$bin" "$home/.local/state" "$home/.cache"
	mkdir -p -m 0700 "$run"
	chmod 0700 "$run"
	: >"$pids"

	cp "$src" "$bin/qamsg"
	make_shims
	seed

	# foot keeps the title (locked-title): msgtui cannot rename the window.
	foot --app-id "$app_id" --title "$title" -o locked-title=yes \
		"${iso[@]}" TERM=foot COLORTERM=truecolor \
		"$bin/qamsg" >"$root/foot.log" 2>&1 </dev/null &
	record foot $! "$(command -v foot)"
	local i q=""
	for i in $(seq 1 100); do
		q=$(pgrep -P "$(pid_of foot)" -x qamsg | head -n1 || true)
		[ -n "$q" ] && break
		sleep 0.05
	done
	[ -n "$q" ] || { cat "$root/foot.log" >&2 || true; cmd_stop; die "qamsg did not start"; }
	record qamsg "$q" "$bin/qamsg"

	# Offline check: give the connectors time to start, then look.
	local s
	for i in 1 2 3 4 5 6; do
		sleep 0.5
		s=$(inet_sockets)
		if [ -n "$s" ]; then
			echo "$s" >&2
			cmd_stop
			die "qamsg opened a network socket: stopped"
		fi
	done
	cmd_status
}

cmd_stop() {
	local name n pid start exe
	if [ -f "$pids" ]; then
		for name in qamsg foot; do
			while read -r n pid start exe; do
				[ "$n" = "$name" ] || continue
				if alive "$n" "$pid" "$start" "$exe"; then kill -TERM "$pid" 2>/dev/null || true; fi
			done <"$pids"
		done
		local i any
		for i in $(seq 1 100); do
			any=0
			while read -r n pid start exe; do
				if alive "$n" "$pid" "$start" "$exe"; then any=1; fi
			done <"$pids"
			[ $any = 0 ] && break
			sleep 0.05
		done
		while read -r n pid start exe; do
			if alive "$n" "$pid" "$start" "$exe"; then kill -KILL "$pid" 2>/dev/null || true; fi
			if ! [[ $start =~ ^[0-9]+$ ]]; then
				echo "qa-target: warning: no start time recorded for $n (pid $pid): not killed; check it by hand" >&2
			fi
		done <"$pids"
	fi
	if [ -e "$root" ]; then
		check_root
		[ -f "$marker" ] || die "$root has no $marker: not removing a directory this script did not make"
		rm -rf -- "$root"
	fi
	echo "qa-target: stopped; $root removed"
}

cmd_status() {
	local s
	if running; then
		echo "running:   yes (qamsg pid $(pid_of qamsg), foot pid $(pid_of foot))"
		s=$(inet_sockets)
		if [ -n "$s" ]; then echo "network:   SOCKETS OPEN:"; echo "$s"; else echo "network:   no TCP/UDP sockets (ss -tunap)"; fi
	else
		echo "running:   no"
	fi
	echo "root:      $root"
	echo "window:    class $app_id, title $title, program $bin/qamsg"
	echo "isolated:  own HOME/XDG dirs under $root; separated by environment, not sandboxed"
}

case ${1:-} in
start) cmd_start ;;
stop) cmd_stop ;;
status) cmd_status ;;
reset)
	cmd_stop
	cmd_start
	;;
*)
	echo "usage: $0 start|stop|status|reset" >&2
	exit 2
	;;
esac
