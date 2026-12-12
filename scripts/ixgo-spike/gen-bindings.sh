#!/usr/bin/env bash
# Regenerates the native-package bindings the ixgo spike needs.
#
# yaegi/ixgo can only call *native* code that has been registered; qexp turns a
# compiled package into such a registration (`init(){ ixgo.RegisterPackage(…) }`).
# The set below is "every third-party package the app's own view code imports
# by name" — the app's own packages stay interpreted.
#
#   bash scripts/ixgo-spike/gen-bindings.sh ../mygo-antdesign
#
# Generation is one-time per dependency set: 15–25 s per package here. Re-run it
# after a mygo / ant upgrade, because the bindings embed the compiled symbols.
set -uo pipefail

PROJECT=${1:-../mygo-antdesign}
OUT=${2:-reg}
IXGO_VERSION=v1.2.11

cd "$(dirname "$0")"
mkdir -p "$OUT"

# Third-party packages the view code imports (computed from the project):
#   go list -f '{{join .Imports "\n"}}' ./gallery ./samples/... ./ant \
#     | grep -v "^github.com/lishuangquan1987/mygo-antdesign" | grep "\." | sort -u
PKGS=(
	github.com/egoist/mygo
	github.com/egoist/mygo/locales/zh-Hans
	github.com/egoist/mygo/transfer
	github.com/egoist/mygo/ui
	github.com/egoist/mygo/ui/chart
	github.com/egoist/mygo/ui/editor
	github.com/egoist/mygo/ui/markdown
	github.com/egoist/mygo/ui/markdown/parser
	github.com/egoist/mygo/ui/netimage
	github.com/egoist/mygo/ui/richtext
	github.com/egoist/mygo/ui/video
	github.com/lishuangquan1987/mygo-antdesign/ant
)

for p in "${PKGS[@]}"; do
	short=$(printf '%s' "$p" | sed 's#github.com/[^/]*/##; s#/#_#g')
	mkdir -p "$OUT/$short"
	if timeout 300 go run github.com/goplus/ixgo/cmd/qexp -filename export "$p" \
		> "$OUT/$short/export.go" 2> "$OUT/$short/qexp.log"; then
		if [ -s "$OUT/$short/export.go" ]; then
			printf '  ok    %-46s %5s lines\n' "$p" "$(wc -l < "$OUT/$short/export.go")"
			continue
		fi
	fi
	printf '  FAIL  %s (see %s/qexp.log)\n' "$p" "$OUT/$short"
	rm -rf "$OUT/$short"
done

cat <<'EOF'

Next: blank-import the generated directories from main.go, e.g.

	_ "spike/reg/ui"
	_ "spike/reg/ant"

Then `go run .` and compare with the compiled twin.
Note: qexp *skips generic functions and types*, it prints
"skip typeparam …" for each one. That is the wall documented in
docs/ixgo-engine.md.
EOF
