"""Extracts the registered view names from the tool's -list output.

The registration keys the host accepts: cross-package views register as
<dir-stem>.<Func>, same-package methods as <Recv>.<Name>, same-package
functions as <Name>. Output: .tmp/view-names.json (a JSON array).

Run: python scripts/view_names.py [project]
"""
import json
import os
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
TOOL = ROOT / ".bin" / "mygo-preview.exe"
OUT_DIR = ROOT / ".tmp"
OUT = OUT_DIR / "view-names.json"

PROJECT = Path(sys.argv[1]).resolve() if len(sys.argv) > 1 else ROOT.parent / "mygo-antdesign"
OUT_DIR.mkdir(parents=True, exist_ok=True)
if not TOOL.exists():
    sys.exit(f"tool not built: {TOOL} (run: go build -o .bin/mygo-preview.exe ./cmd/mygo-preview)")
if not PROJECT.exists():
    sys.exit(f"project not found: {PROJECT}")
run = subprocess.run([str(TOOL), "-list", str(PROJECT)], capture_output=True, text=True)
if run.returncode != 0:
    sys.exit(f"-list failed (exit {run.returncode}): {run.stderr.strip() or run.stdout.strip()}")
try:
    entries = json.loads(run.stdout)
except ValueError as e:
    sys.exit(f"-list printed no usable JSON (exit {run.returncode}): {e}\n--- stdout ---\n{run.stdout[:500]}")
names = []
seen = set()
for e in entries:
    tail = e["name"].rsplit("/", 1)[-1]          # e.g. "samples/button.Basic"
    func = tail.split(".")[-1]
    if e["kind"] == "method":
        # Recv.Func: the receiver is the second-to-last segment
        parts = tail.split(".")
        key = f"{parts[-2]}.{parts[-1]}"
    else:
        pkg = tail.split(".")[0] if "." in tail else ""
        key = f"{pkg}.{func}" if pkg else func
    if key not in seen:
        seen.add(key)
        names.append(key)
OUT.write_text(json.dumps(names), "utf-8")
print(f"{len(names)} view names -> {OUT}")
