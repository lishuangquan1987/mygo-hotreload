#!/usr/bin/env bash
# Verifies that the preview is actually interactive — the complaints this
# guards against:
#
#   * hovering a control changes nothing (stale frame served)
#   * one click activating twice (press+release+click) so toggles look dead
#   * the frame being scaled to a wrong size, so clicks land elsewhere
#   * wheel not reaching the app
#
# Usage: scripts/verify-interact.sh [gallery-dir]
set -uo pipefail

source "$(cd "$(dirname "$0")" && pwd)/lib.sh"
build_tool || exit 1

LOG="$SLIB_TMP/verify-interact.log"
: >"$LOG"

echo
echo "== mygo v0.x (context view)"
if url=$(serve "$ROOT/testdata/v0app" "$LOG"); then
	echo "   endpoint   $url"
	geom=$(stats "$url")
	w=$(printf '%s' "$geom" | sed -n 's/.*"w":\([0-9.]*\).*/\1/p')
	h=$(printf '%s' "$geom" | sed -n 's/.*"h":\([0-9.]*\).*/\1/p')
	if [ -n "$w" ] && [ -n "$h" ]; then
		ok 0 "geometry   ok" "($w x $h DIP)"
	else
		ok 1 "/api/stats does not report w/h"
	fi

	if read=$(center "$url" "click me"); then
		before=$(texts "$url" | tr ',' '\n' | grep -o 'clicks [0-9]*' | head -1 | tr -dc '0-9')
		press "$url" pressedown ${read% *} ${read#* }
		press "$url" pressup ${read% *} ${read#* }
		sleep 0.3
		after=$(texts "$url" | tr ',' '\n' | grep -o 'clicks [0-9]*' | head -1 | tr -dc '0-9')
		[ "$after" = "$((before + 1))" ]; ok $? "click      ok" "one press+release: $before -> $after"
	else
		ok 1 "no 'click me' label"
	fi

	# Hover a control that has a hover look, not empty space: park the pointer
	# away first, so the move onto it must repaint.
	press "$url" move 2 2
	sleep 0.15
	id=$(frame_id "$url")
	if btn=$(center "$url" "click me"); then
		press "$url" move ${btn% *} ${btn#* }
	else
		press "$url" move "$(awk -v w="$w" 'BEGIN{printf "%.0f", w*0.5}')" "$(awk -v h="$h" 'BEGIN{printf "%.0f", h*0.5}')"
	fi
	sleep 0.25
	[ "$(changed "$url" "$id")" = "200" ]; ok $? "hover      ok" "frame changed"

	id=$(frame_id "$url")
	[ "$(changed "$url" "$id")" = "204" ]; ok $? "idle       ok" "no redundant frames"
	stop_served
else
	echo "   FAIL: preview did not come up"
	tail -20 "$LOG"
	SLIB_FAIL=$((SLIB_FAIL + 1))
	stop_served
fi

GALLERY=${1:-$ROOT/../mygo-antdesign}
echo
if [ -d "$GALLERY/gallery" ]; then
	echo "== mygo-antdesign Gallery (scroll)"
	if url=$(serve "$GALLERY" "$LOG"); then
		echo "   endpoint   $url"
		id=$(frame_id "$url")
		curl -s --max-time 10 -X POST -H 'content-type: application/json' \
			-d '{"kind":"scroll","x":700,"y":400,"dy":400}' "$url/api/input" >/dev/null
		sleep 0.25
		[ "$(changed "$url" "$id")" = "200" ]; ok $? "scroll     ok" "content moved"
		stop_served
	else
		echo "   FAIL: gallery did not come up"
		tail -20 "$LOG"
		SLIB_FAIL=$((SLIB_FAIL + 1))
		stop_served
	fi
else
	echo "== scroll: skipped ($GALLERY not found)"
fi

echo
if [ "$SLIB_FAIL" -ne 0 ]; then
	echo "FAILED: $SLIB_FAIL check(s)"
	exit 1
fi
echo "OK: interactive as a real window"
