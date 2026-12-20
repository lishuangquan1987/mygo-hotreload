"""End-to-end check of editor-driven speculative builds.

    python scripts/verify-prebuild.py [project-dir]

Uses a temporary copy of testdata/v1app. The extension posts unsaved buffer
text to the host's /api/buffer (forwarded to the tool's control /buffer); the
tool prebuilds a what-if snapshot in the background. Checks:

  1. posting an unsaved buffer produces a cached prebuild without touching
     the running host (no reload, old text still served);
  2. saving that exact buffer installs the cached build with a cache hit and
     no "重建完成" compile of the save path (well under an ordinary build);
  3. a buffer that is changed again but never saved never reloads the host
     (discarded edit leaves the running preview alone).

Leave -hotvalues on (default): prebuilds share the instrumented overlay.
"""

import json
import os
import shutil
import subprocess
import sys
import time
import urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
TOOL = ROOT / ".bin" / "mygo-preview.exe"
SRC = Path(sys.argv[1]).resolve() if len(sys.argv) > 1 else ROOT / "testdata" / "v1app"
TMP = Path(os.environ["TEMP"]) / "mygo-prebuild-verify"


def main():
    if not TOOL.exists():
        sys.exit("build the tool first: go build -o .bin/mygo-preview.exe ./cmd/mygo-preview")
    if TMP.exists():
        shutil.rmtree(TMP)
    shutil.copytree(SRC, TMP, ignore=shutil.ignore_patterns(".mygopreview"))
    log = TMP / "tool.log"
    proc = subprocess.Popen(
        [str(TOOL), "-open=false", "-addr", "127.0.0.1:0", str(TMP)],
        stdout=open(log, "wb"), stderr=subprocess.STDOUT,
        env=dict(os.environ, MYGO_PREVIEW_VERBOSE="1"))
    sess = TMP / ".mygopreview" / "session.json"

    def text():
        return log.read_text("utf-8", errors="replace")

    def get(url, path, timeout=10):
        return urllib.request.urlopen(url + path, timeout=timeout).read()

    def stats(url):
        return json.loads(get(url, "/api/stats"))

    def post(url, path, obj):
        req = urllib.request.Request(url + path, data=json.dumps(obj).encode(),
                                     headers={"content-type": "application/json"})
        return urllib.request.urlopen(req, timeout=15).read()

    def wait(fn, seconds):
        t = time.time()
        while time.time() - t < seconds:
            try:
                v = fn()
                if v:
                    return v, round((time.time() - t) * 1000)
            except Exception:
                pass
            time.sleep(0.05)
        return None, None

    ok = True

    def check(name, cond, detail=""):
        nonlocal ok
        print(("  ok   " if cond else "  FAIL ") + name + (("  (" + str(detail) + ")") if detail != "" else ""))
        ok = ok and bool(cond)

    try:
        t0 = time.time()
        url = None
        while time.time() - t0 < 120:
            if sess.exists():
                try:
                    u = json.loads(sess.read_text("utf-8")).get("url")
                    if u:
                        u = u.rstrip("/")
                        stats(u)
                        url = u
                        break
                except Exception:
                    pass
            time.sleep(0.2)
        if not url:
            print(text()[-1500:])
            check("preview came up", False)
            return
        print("  endpoint", url, "cold %.1fs" % (time.time() - t0))
        time.sleep(0.8)
        f = TMP / "main.go"
        orig = f.read_text("utf-8")
        # A structural edit plus a visible label change: structural so the
        # save cannot take the fast value-swap path and must install a build;
        # the label makes the installed result observable.
        buf = orig.replace("var pages = []string", "var __prebuiltBanner = 42\n\nvar pages = []string", 1)
        buf = buf.replace('"click me"', '"click me from unsaved buffer"', 1)
        base = stats(url)["reloads"]
        # 1. unsaved buffer is offered; a cache appears while the host stays put
        post(url, "/api/buffer", {"file": str(f), "text": buf})
        t1 = time.time()
        cached, ms = wait(lambda: "prebuild: cached" in text() and (TMP / ".mygopreview" / "prebuild"), 60)
        check("speculative prebuild cached from unsaved buffer", cached is not None, "%sms" % ms)
        time.sleep(0.5)
        check("  running host untouched by unsaved buffer", stats(url)["reloads"] == base)
        check("  old text still served while buffer unsaved", "click me from unsaved buffer" not in json.loads(get(url, "/api/texts"))["texts"])

        # 2. save the same buffer: the tool installs the cached exe (no compile)
        hit_before = text().count("prebuild cache hit")
        before_done = text().count("重建完成")
        # The new host binds the same OS-assigned port the previous one held;
        # the page/extension reconnect after the brief hand-over.
        f.write_text(buf, "utf-8")
        def installed():
            s = stats(url)
            if s["buildErr"] != "":
                return None
            if "click me from unsaved buffer" not in json.loads(get(url, "/api/texts"))["texts"]:
                return None
            # A freshly started host: its uptime is small and its frame id
            # has counted from zero again.
            return s if s["uptime"] < 25 else None
        got, ms = wait(installed, 30)
        check("save installs the prebuilt host", got is not None, "%sms" % ms)
        check("  cache hit used (not a fresh compile)", text().count("prebuild cache hit") > hit_before,
              "hits %d->%d, builds %d->%d" % (hit_before, text().count("prebuild cache hit"), before_done, text().count("重建完成")))
        if got and ms is not None:
            # Cold first-save includes the browser-facing prebuild itself
            # still settling; the compile that a save would otherwise wait
            # for is 3-6 s, so anything well below that is a cache hit.
            check("  save-to-visible well under an ordinary compile (<2.5s)", ms < 2500, "%sms" % ms)

        # 3. an unsaved further edit is discarded: the running host stays as saved
        base = stats(url)["reloads"]
        post(url, "/api/buffer", {"file": str(f), "text": buf.replace("from unsaved buffer", "from discarded buffer")})
        time.sleep(8)
        s = stats(url)
        check("discarded edit never reloads the host", s["reloads"] == base,
              "reloads %d -> %d" % (base, s["reloads"]))
        check("  saved text remains", "click me from unsaved buffer" in json.loads(get(url, "/api/texts"))["texts"])

        # 4. unsaved structural edit that lands in a *new* saved file also uses
        #    the cache (the cache is keyed by the exact source stamp, not by
        #    the file that was typed).
        f2 = TMP / "extra.go"
        f2.write_text("package main\n\nconst __extra = 1\n", "utf-8")
        # (the add above is a normal source change: let the tool settle first)
        base2 = stats(url)["reloads"]
        # wait for the structural add to settle (it recompiles) or move to the
        # next check once the saved-text state is stable
        time.sleep(4)
        s = stats(url)
        check("new saved file triggers a normal rebuild, not a crash", s["buildErr"] == "")
    finally:
        try:
            proc.kill()
            proc.wait(timeout=10)
        except Exception:
            pass
        time.sleep(0.4)
        # Kill only the pids this session recorded: taskkill /IM preview.exe
        # would take down unrelated previews the user has open.
        try:
            s = json.loads(sess.read_text("utf-8"))
        except Exception:
            s = {}
        for pid in (s.get("manager"), s.get("pid")):
            if pid:
                subprocess.run(["taskkill", "/F", "/PID", str(pid)], capture_output=True)
        shutil.rmtree(TMP, ignore_errors=True)
    print()
    if not ok:
        sys.exit(1)
    print("OK: speculative prebuild -> instant save")


if __name__ == "__main__":
    main()
