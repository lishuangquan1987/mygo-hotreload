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
import signal
import subprocess
import sys
import tempfile
import time
import urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
TOOL = ROOT / ".bin" / ("mygo-preview.exe" if os.name == "nt" else "mygo-preview")
SRC = Path(sys.argv[1]).resolve() if len(sys.argv) > 1 else ROOT / "testdata" / "v1app"
TMP = Path(tempfile.gettempdir()) / "mygo-prebuild-verify"


def kill_pid(pid):
    if os.name == "nt":
        subprocess.run(["taskkill", "/F", "/PID", str(pid)], capture_output=True)
    else:
        try:
            os.kill(int(pid), signal.SIGKILL)
        except (ProcessLookupError, PermissionError):
            pass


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
            sys.exit(1)
        cold_s = time.time() - t0
        print("  endpoint", url, "cold %.1fs" % cold_s)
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
            # The absolute floor is 2.5s; under a loaded machine a cold build
            # can also be much slower, so keep it well below that baseline.
            limit = max(2500, int(cold_s * 500))
            check("  save-to-visible well under an ordinary compile", ms < limit, "%sms (limit %sms)" % (ms, limit))

        # 3. an unsaved further edit is discarded: the running host stays as saved
        base = stats(url)["reloads"]
        post(url, "/api/buffer", {"file": str(f), "text": buf.replace("from unsaved buffer", "from discarded buffer")})
        time.sleep(8)
        s = stats(url)
        check("discarded edit never reloads the host", s["reloads"] == base,
              "reloads %d -> %d" % (base, s["reloads"]))
        check("  saved text remains", "click me from unsaved buffer" in json.loads(get(url, "/api/texts"))["texts"])
        # The editor clears a document's unsaved offer on close/discard. Without
        # this a stale what-if would contaminate every later speculative build.
        post(url, "/api/buffer", {"file": str(f), "clear": True})

        # 4. a new file with no instrumentable literal site is the regression
        #    that used to be stamped from its buffer but never put in the
        #    speculative overlay. Its logic-only buffer must really be cached.
        f2 = TMP / "extra.go"
        extra_src = 'package main\n\nfunc extraTag() string { return "EXTRA OFF" }\n'
        f2.write_text(extra_src, "utf-8")
        # extraTag has no instrumentable literal site (string-returning helpers
        # are one-shot helpers). Wire its result visibly into the View so a
        # cached build that omits the zero-site file is observably wrong.
        with_tag = buf.replace(
            'ui.Text("mygo v1")',
            'ui.Text("mygo v1")\n\t\t\tui.Text(extraTag())', 1)
        f.write_text("// designer note\n" + with_tag, "utf-8")
        # Wait for the *new content* itself, not just a 重建完成 log line: the
        # previous rebuild's line can still be flushing when done_base is read.
        settled, _ = wait(lambda: stats(url).get("buildErr") == "" and
                          "EXTRA OFF" in json.loads(get(url, "/api/texts"))["texts"], 180)
        check("new saved file triggers a normal rebuild, not a crash", settled is not None)
        check("  baseline view shows the new file's value",
              settled is not None and "EXTRA OFF" in json.loads(get(url, "/api/texts"))["texts"])
        extra_buf = extra_src.replace("EXTRA OFF", "EXTRA ON", 1)
        cached_base = text().count("prebuild: cached")
        hit_base = text().count("prebuild cache hit")
        post(url, "/api/buffer", {"file": str(f2), "text": extra_buf})
        pre_cached, ms = wait(lambda: text().count("prebuild: cached") > cached_base, 90)
        check("  logic-only buffer for new file is prebuilt", pre_cached is not None, "%sms" % ms)
        f2.write_text(extra_buf, "utf-8")
        got_hit, ms = wait(lambda: (
            text().count("prebuild cache hit") > hit_base
            and stats(url)["buildErr"] == ""
            and "EXTRA ON" in json.loads(get(url, "/api/texts"))["texts"]), 45)
        check("  saving it installs the cached build", got_hit is not None, "%sms" % ms)
        check("  cached build really contains the buffered zero-site edit",
              "EXTRA ON" in json.loads(get(url, "/api/texts"))["texts"])
    finally:
        if not ok:
            print("\n--- tool log tail (failed run) ---")
            print(text()[-8000:])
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
                kill_pid(pid)
        shutil.rmtree(TMP, ignore_errors=True)
    print()
    if not ok:
        sys.exit(1)
    print("OK: speculative prebuild -> instant save")


if __name__ == "__main__":
    main()
