"""Runs the fit survey across all registered views.

For each view: switch via /api/view, read the fitted window from /api/stats,
and flag views whose window is suspiciously small (smaller than one control —
a sign the fit under-measured and content is clipped).

Run: python '.tmp'/fit_survey.py
"""
import json
import subprocess
import time
import urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
ADDR = "http://127.0.0.1:5180"
NAMES = json.loads((ROOT / "'.tmp'" / "view-names.json").read_text("utf-8"))
OUT = ROOT / "'.tmp'" / "fit-survey.json"


def post(path, body):
    req = urllib.request.Request(ADDR + path, method="POST",
                                 data=json.dumps(body).encode(),
                                 headers={"Content-Type": "application/json"})
    return json.loads(urllib.request.urlopen(req, timeout=30).read())


def get(path):
    return json.loads(urllib.request.urlopen(ADDR + path, timeout=15).read())


results = []
flagged = []
for i, name in enumerate(NAMES):
    try:
        r = post("/api/view", {"name": name})
        if r.get("err"):
            results.append({"name": name, "err": r["err"]})
            continue
        time.sleep(0.12)  # let the last reflow land
        s = get("/api/stats")
        w, h = int(s["w"]), int(s["h"])
        trivial = w < 24 or h < 12
        results.append({"name": name, "w": w, "h": h, "flag": trivial})
        if trivial:
            flagged.append(f"{name}  {w}x{h}")
    except Exception as e:
        results.append({"name": name, "err": str(e)})
    if (i + 1) % 50 == 0:
        print(f"  {i+1}/{len(NAMES)}")

OUT.write_text(json.dumps(results, indent=1), "utf-8")
print(f"\ntotal {len(results)} | flagged {len(flagged)}")
for f in flagged[:20]:
    print("  FLAG:", f)
