"""Runs the fit survey across all registered views.

For each view: switch via /api/view, read the fitted window from /api/stats,
and flag views whose window is suspiciously small (smaller than one control —
a sign the fit under-measured and content is clipped).

Run: python scripts/fit_survey.py   (after scripts/view_names.py)
"""
import json
import subprocess
import sys
import time
import urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
ADDR = "http://127.0.0.1:5180"
OUT_DIR = ROOT / ".tmp"
NAMES_FILE = OUT_DIR / "view-names.json"
OUT = OUT_DIR / "fit-survey.json"

if not NAMES_FILE.exists():
    names_py = Path(__file__).with_name("view_names.py")
    print(f"no {NAMES_FILE.relative_to(ROOT)}; generating it ...")
    r = subprocess.run([sys.executable, str(names_py)], capture_output=True, text=True)
    if r.returncode != 0:
        sys.exit(f"view_names.py failed (exit {r.returncode}): {r.stderr.strip()}")
try:
    NAMES = json.loads(NAMES_FILE.read_text("utf-8"))
except ValueError as e:
    sys.exit(f"{NAMES_FILE} holds no usable JSON: {e}")
if not NAMES:
    sys.exit(f"{NAMES_FILE} is empty; the -list output probably found no views in the project")


def post(path, body):
    req = urllib.request.Request(ADDR + path, method="POST",
                                 data=json.dumps(body).encode(),
                                 headers={"Content-Type": "application/json"})
    return json.loads(urllib.request.urlopen(req, timeout=30).read())


def get(path):
    return json.loads(urllib.request.urlopen(ADDR + path, timeout=15).read())


results = []
flagged = []
failed = []
for i, name in enumerate(NAMES):
    try:
        r = post("/api/view", {"name": name})
        if r.get("err") or r.get("ok") is not True:
            msg = r.get("err") or "view switch was not confirmed (ok is not true)"
            results.append({"name": name, "err": msg})
            failed.append(f"{name}: {msg}")
            continue
        time.sleep(0.12)  # let the last reflow land
        s = get("/api/stats")
        if s.get("view") != name:
            failed.append(f"{name}: stats reports view {s.get('view')!r}")
            results.append({"name": name, "err": "view switch not confirmed", "view": s.get("view")})
            continue
        w, h = int(s["w"]), int(s["h"])
        trivial = w < 24 or h < 12
        results.append({"name": name, "w": w, "h": h, "flag": trivial})
        if trivial:
            flagged.append(f"{name}  {w}x{h}")
    except Exception as e:
        results.append({"name": name, "err": str(e)})
        failed.append(f"{name}: {e}")
    if (i + 1) % 50 == 0:
        print(f"  {i+1}/{len(NAMES)}")

OUT.write_text(json.dumps(results, indent=1), "utf-8")
print(f"\ntotal {len(results)} | flagged {len(flagged)} | failed {len(failed)}")
for f in flagged[:20]:
    print("  FLAG:", f)
for f in failed[:20]:
    print("  ERROR:", f)
if failed:
    sys.exit(1)
