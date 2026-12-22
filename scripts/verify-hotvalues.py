"""End-to-end verification of design-time literal hot updates.

    python scripts/verify-hotvalues.py [project-dir]

Works on a temporary copy of testdata/v1app so the fixture is never modified.
Checks:

  1. a longer text label is hot-updated without recompiling (reloads +1,
     no "重建完成", frame changes and the new text is visible);
  2. a colour string and a numeric layout literal are hot-updated too;
  3. a comment-only edit neither recompiles nor reloads the host;
  4. a structural edit (new package-level var) still recompiles;
  5. a compile error surfaces in buildErr while the last good frame keeps
     serving; restoring the good source recovers;
  6. killing the host from outside makes the tool rebuild it.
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
TMP = Path(tempfile.gettempdir()) / "mygo-hotvalues-verify"
FAIL = 0


def kill_pid(pid):
    if os.name == "nt":
        subprocess.run(["taskkill", "/F", "/PID", str(pid)], capture_output=True)
    else:
        try:
            os.kill(int(pid), signal.SIGKILL)
        except (ProcessLookupError, PermissionError):
            pass


def check(name, ok, detail=""):
    global FAIL
    print(("  ok   " if ok else "  FAIL ") + name + (("  (" + detail + ")") if detail else ""))
    if not ok:
        FAIL += 1


def main():
    if not TOOL.exists():
        sys.exit("build the tool first: go build -o .bin/mygo-preview.exe ./cmd/mygo-preview")
    if TMP.exists():
        shutil.rmtree(TMP)
    shutil.copytree(SRC, TMP, ignore=shutil.ignore_patterns(".mygopreview"))
    log = TMP / "tool.log"
    env = dict(os.environ, MYGO_PREVIEW_VERBOSE="1")
    proc = subprocess.Popen(
        [str(TOOL), "-open=false", "-addr", "127.0.0.1:0", str(TMP)],
        stdout=open(log, "wb"), stderr=subprocess.STDOUT, env=env)
    sess = TMP / ".mygopreview" / "session.json"

    def text():
        return log.read_text("utf-8", errors="replace")

    def stats(url):
        return json.loads(urllib.request.urlopen(url + "/api/stats", timeout=10).read())

    def host_pid():
        try:
            return int(json.loads(sess.read_text("utf-8")).get("pid", 0))
        except Exception:
            return 0

    def texts(url):
        return json.loads(urllib.request.urlopen(url + "/api/texts", timeout=10).read())["texts"]

    def frame(url):
        return urllib.request.urlopen(url + "/frame.raw?since=0", timeout=10).read()

    def wait_for(deadline, fn):
        t = time.time()
        while time.time() - t < deadline:
            try:
                v = fn()
                if v:
                    return v, round((time.time() - t) * 1000)
            except Exception:
                pass
            time.sleep(0.03)
        return None, None

    try:
        t0 = time.time()
        url = None
        while time.time() - t0 < 180:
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
            print(text()[-2000:])
            check("preview came up", False)
            return
        print("  endpoint", url, "cold %.1fs" % (time.time() - t0))
        time.sleep(0.8)
        f = TMP / "main.go"
        orig = f.read_text("utf-8")
        s0 = stats(url)
        check("initial build clean", s0["buildErr"] == "", repr(s0["buildErr"])[:120])
        check("fixture shows 'click me'", "click me" in texts(url))
        b0 = frame(url)
        recompiled = lambda: text().count("重建完成")
        rebuilt = recompiled()

        # 1. longer label
        f.write_text(orig.replace('"click me"', '"click me now lorem ipsum"', 1), "utf-8")
        s1, ms = wait_for(10, lambda: (
            (lambda s: s if s["reloads"] > s0["reloads"] and "click me now lorem ipsum" in texts(url) else None)(stats(url))))
        check("longer label hot-updated (visible, <1s)", s1 is not None and ms < 1000, "%sms" % ms)
        if s1:
            check("  no recompile for label", recompiled() == rebuilt)
            b1 = frame(url)
            check("  frame changed", b0 != b1)
        else:
            b1 = b0

        # 2. colour and numeric literal
        new2 = orig.replace('"#555555"', '"#22aa66"', 1).replace('"click me"', '"click me now lorem ipsum"', 1)
        f.write_text(new2, "utf-8")
        base = (s1 or s0)["reloads"]
        s2, ms = wait_for(10, lambda: (lambda s: s if s["reloads"] > base and not s["buildErr"] else None)(stats(url)))
        check("colour string hot-updated", s2 is not None, "%sms" % ms)
        time.sleep(0.2)
        b2 = frame(url)
        check("  frame changed after colour", b1 != b2)

        new3 = new2.replace("Width(190)", "Width(260)", 1)
        f.write_text(new3, "utf-8")
        base = (s2 or s1 or s0)["reloads"]
        s3, ms = wait_for(10, lambda: (lambda s: s if s["reloads"] > base and not s["buildErr"] else None)(stats(url)))
        check("numeric layout literal hot-updated", s3 is not None, "%sms" % ms)

        # 3. comment only: no rebuild, no reload
        base = (s3 or s2 or s1 or s0)["reloads"]
        f.write_text("// designer note\n" + new3, "utf-8")
        saw_comment, cms = wait_for(12, lambda: (
            stats(url)["reloads"] == base and "仅注释" in text()))
        s4 = stats(url)
        check("comment-only edit does not reload", saw_comment is not None and s4["reloads"] == base,
              "reloads %d -> %d" % (base, s4["reloads"]))
        check("  log says comment-only", saw_comment is not None, "%sms" % cms if cms else "")

        # 4. structural edit: new package-level var must recompile
        structural = new3.replace("var pages = []string", "var __probe = 7\n\nvar pages = []string", 1)
        f.write_text("// designer note\n" + structural, "utf-8")
        before_done = recompiled()
        before_pid = host_pid()
        _, ms = wait_for(90, lambda: text().count("重建完成") > before_done and host_pid() not in (0, before_pid))
        s5 = None
        if ms is not None:
            # The new host needs a moment to answer on the same address.
            for _ in range(50):
                try:
                    s5 = stats(url)
                    break
                except Exception:
                    time.sleep(0.1)
        check("structural edit recompiles and swaps host", s5 is not None and s5["buildErr"] == "", "%sms" % ms if ms else "")

        # 5. compile error keeps old frame serving
        # A semantic error (still parses) is what a designer sees: the old
        # build must keep serving the last good frame.
        good_pid = host_pid()
        bad = new3.replace("func (a *App) View() {", "func (a *App) View() {\n\t_ = undefinedSymbol", 1)
        f.write_text(bad, "utf-8")
        s6, ms = wait_for(90, lambda: (lambda s: s if s["buildErr"] else None)(stats(url)))
        check("compile error surfaced", s6 is not None, "%sms" % ms)
        check("  old host keeps serving a frame", len(frame(url)) > 0)
        check("  no host swap on failed build", host_pid() == good_pid)
        f.write_text("// designer note\n" + structural, "utf-8")
        s7, ms = wait_for(90, lambda: (
            (lambda s: s if s["buildErr"] == "" and len(frame(url)) > 0 else None)(stats(url))))
        check("restoring good source clears the error", s7 is not None, "%sms" % ms)

        # 6. host killed from outside is rebuilt
        pid = host_pid()
        kill_pid(pid)
        s8, ms = wait_for(120, lambda: (
            host_pid() not in (0, pid) and len(frame(url)) > 0))
        check("killed host is rebuilt automatically", s8 is not None, "%sms" % ms)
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
                kill_pid(pid)
        shutil.rmtree(TMP, ignore_errors=True)
    print()
    if FAIL:
        print("FAILED: %d check(s)" % FAIL)
        sys.exit(1)
    print("OK: design-time values hot-update without recompiling")


if __name__ == "__main__":
    main()
