#!/usr/bin/env bash
# Shared helpers for the verification scripts.
#
# Sourced, not run. It builds the tool into .bin/, starts previews on an
# OS-assigned port (-addr 127.0.0.1:0) and finds the endpoint through
# .mygopreview/session.json — the same contract an editor plugin uses, so a
# project that is already being previewed is reused instead of two hosts
# fighting over one preview.exe.

ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
cd "$ROOT" || exit 1

TOOL="$ROOT/.bin/mygo-preview"
case "$(uname -s)" in
MINGW*|MSYS*|CYGWIN*) TOOL="$TOOL.exe" ;;
esac

SLIB_TMP="$ROOT/.tmp"
mkdir -p "$ROOT/.bin" "$SLIB_TMP"

build_tool() { go build -o "$TOOL" ./cmd/mygo-preview; }

# session_url dir -> the url a preview for dir publishes, if any
session_url() {
	local f="$1/.mygopreview/session.json"
	[ -f "$f" ] || return 1
	sed -n 's/.*"url": *"\([^"]*\)".*/\1/p' "$f" | head -1
}

# alive url -> true when the preview answers. The trailing slash is dropped:
# "//frame.png" makes Go's mux answer 301, which curl does not follow.
alive() { local u=${1%/}; [ "$(curl -s --max-time 3 --connect-timeout 1 -o /dev/null -w '%{http_code}' "$u/frame.png")" = "200" ]; }

# stop_session dir -> stops a preview of dir, if one is running. Uses the
# manager pid recorded in session.json (the tool), falling back to the host.
stop_session() {
	local f="$1/.mygopreview/session.json" url mgr host p
	[ -f "$f" ] || return 0
	url=$(session_url "$1")
	mgr=$(sed -n 's/.*"manager": *\([0-9]*\).*/\1/p' "$f" | head -1)
	host=$(sed -n 's/.*"pid": *\([0-9]*\).*/\1/p' "$f" | head -1)
	# Kill the tool first: killing only the host makes its supervisor rebuild.
	for p in $mgr $host; do
		taskkill //F //PID "$p" >/dev/null 2>&1 || kill -9 "$p" >/dev/null 2>&1
	done
	# Wait until the port really stops answering before the caller starts one.
	if [ -n "$url" ]; then
		for _ in $(seq 1 40); do
			alive "$url" || break
			sleep 0.25
		done
	fi
	rm -f "$f" 2>/dev/null
}

# serve dir [log] [fresh] -> prints the url; starts a preview when none runs.
# fresh=1 stops an existing preview first (for stateful assertions).
# Sets SERVED_PID (empty when an existing preview was reused).
serve() {
	local dir=$1 log=${2:-$SLIB_TMP/serve.log} fresh=${3:-0} url
	SERVED_PID=""
	if [ "$fresh" = "1" ]; then
		stop_session "$dir"
	elif url=$(session_url "$dir") && [ -n "$url" ] && alive "$url"; then
		echo "   reusing    $url" >&2
		printf '%s' "${url%/}"
		return 0
	fi
	"$TOOL" -open=false -addr 127.0.0.1:0 "$dir" >>"$log" 2>&1 &
	SERVED_PID=$!
	# serve runs inside $(…): the pid must survive the subshell.
	echo "$SERVED_PID" >"$SLIB_TMP/served.pid"
	for _ in $(seq 1 240); do
		if url=$(session_url "$dir") && [ -n "$url" ] && alive "$url"; then
			printf '%s' "${url%/}"
			return 0
		fi
		sleep 0.25
	done
	return 1
}

stop_served() {
	local pid=""
	[ -f "$SLIB_TMP/served.pid" ] && pid=$(cat "$SLIB_TMP/served.pid" 2>/dev/null)
	: >"$SLIB_TMP/served.pid"
	[ -n "$pid" ] || return 0
	taskkill //F //PID "$pid" >/dev/null 2>&1 || kill -9 "$pid" >/dev/null 2>&1
	sleep 0.5
}

frame_id() {
	curl -s --max-time 10 -o /dev/null -D "$SLIB_TMP/h.txt" "$1/frame.raw?since=0"
	tr -d '\r' <"$SLIB_TMP/h.txt" | awk 'tolower($1)=="x-frame:"{print $2}'
}
changed() { curl -s --max-time 10 -o /dev/null -w '%{http_code}' "$1/frame.raw?since=$2"; }
frame_bytes() { curl -s --max-time 10 "$1/frame.png" | wc -c; }
texts() { curl -s --max-time 10 "$1/api/texts"; }
stats() { curl -s --max-time 10 "$1/api/stats"; }
press() { curl -s --max-time 10 -X POST -H 'content-type: application/json' -d "{\"kind\":\"$2\",\"x\":$3,\"y\":$4}" "$1/api/input" >/dev/null; }
click_label() {
  local payload
  local py=python
  command -v "$py" >/dev/null 2>&1 || py=python3
  payload=$("$py" -c 'import json,sys; print(json.dumps({"text": sys.argv[1]}))' "$2")
  curl -s --max-time 20 -H 'content-type: application/json' --data "$payload" "$1/api/click"
}
center() {
	local r x y w h
	r=$(curl -s --max-time 10 -G --data-urlencode "text=$2" "$1/api/find")
	x=$(printf '%s' "$r" | sed -n 's/.*"x":\([0-9.]*\).*/\1/p')
	y=$(printf '%s' "$r" | sed -n 's/.*"y":\([0-9.]*\).*/\1/p')
	w=$(printf '%s' "$r" | sed -n 's/.*"w":\([0-9.]*\).*/\1/p')
	h=$(printf '%s' "$r" | sed -n 's/.*"h":\([0-9.]*\).*/\1/p')
	[ -z "$w" ] || [ -z "$h" ] && return 1
	awk -v x="$x" -v y="$y" -v w="$w" -v h="$h" 'BEGIN{printf "%.1f %.1f", x+w/2, y+h/2}'
}

# ok <condition-result 0/1> <label> [detail]
SLIB_FAIL=0
ok() {
	local now=$1 label=$2 detail=${3:-}
	if [ "$now" -eq 0 ]; then
		echo "   ${label}$([ -n "$detail" ] && echo "  $detail")"
	else
		echo "   FAIL: $label$([ -n "$detail" ] && echo "  $detail")"
		SLIB_FAIL=$((SLIB_FAIL + 1))
	fi
}
