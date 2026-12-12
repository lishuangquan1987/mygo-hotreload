#!/usr/bin/env bash
# Verifies that mygo-preview previews both mygo API generations end to end:
#
#   mygo v0.x (views take *ui.Context)  testdata/v0app
#   mygo v1.x (views take nothing)      testdata/v1app, testdata/v1func
#
# Each case: start the preview, wait for a frame, click a sidebar row (the
# frame must change), click a control (the state must change), then read back
# the build error. Ports come from the OS; the endpoint comes from
# .mygopreview/session.json, so an already-running preview is reused.
set -uo pipefail

source "$(cd "$(dirname "$0")" && pwd)/lib.sh"
build_tool || exit 1

LOG="$SLIB_TMP/verify-compat.log"
: >"$LOG"

run_case() {
	local name=$1 dir=$2 label=$3 url before after click

	echo
	echo "== $name  ($dir)"
	if ! url=$(serve "$ROOT/$dir" "$LOG"); then
		echo "   FAIL: preview did not come up"
		tail -20 "$LOG"
		SLIB_FAIL=$((SLIB_FAIL + 1))
		stop_served
		return
	fi
	echo "   endpoint   $url"

	if [ -n "$label" ]; then
		# Two different pages must look different; the pair also works on a
		# preview that is already showing either of them.
		click_label "$url" "Overview" >/dev/null
		before=$(frame_bytes "$url")
		click=$(click_label "$url" "$label")
		case "$click" in *'"ok":true'*) ok 0 "click      ok" "($label)" ;; *) ok 1 "click $label -> $click" ;; esac
		after=$(frame_bytes "$url")
		[ "$before" != "$after" ]; ok $? "navigate   ok" "($before -> $after B)"
	else
		ok 0 "click      skipped" "(no sidebar on this fixture)"
	fi

	before=$(frame_bytes "$url")
	click=$(click_label "$url" "click me")
	case "$click" in *'"ok":true'*) ok 0 "control    ok" "(click me)" ;; *) ok 1 "click 'click me' -> $click" ;; esac
	after=$(frame_bytes "$url")
	[ "$before" != "$after" ]; ok $? "state      ok" "($before -> $after B)"

	case "$(stats "$url")" in
	*'"buildErr":""'*) ok 0 "buildErr   empty" ;;
	*) ok 1 "build reported an error" ;;
	esac

	stop_served
}

run_case "mygo v0.x (context view)" testdata/v0app "Gallery"
run_case "mygo v1.x (method view)" testdata/v1app "Gallery"
run_case "mygo v1.x (func view)" testdata/v1func ""

echo
if [ "$SLIB_FAIL" -ne 0 ]; then
	echo "FAILED: $SLIB_FAIL check(s)"
	exit 1
fi
echo "OK: all generations previewed"
