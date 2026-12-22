"""Design-time hot values on the Gallery, across rebuilds.

    python scripts/verify-hotvalues-gallery.py [source-project]

The hot-value path compares a token stream with the manifest written by the
last instrumentation round. Instrumentation caches its type-checks, so
three cases must all keep working after saves:

  A. plain            a literal edit with nothing else going on
  B. cached package   a structural edit elsewhere rebuilt the host; the
                      edited package's check came from the cache
  C. re-checked       a structural edit in the same package: its sites were
                      collected again from source

Each case must hot-update the label without recompiling, and the host must
still be on the Button page after every rebuild (navigation memory).

Edits a private copy of the project; never the user's working tree.
"""
import json
import os
import shutil
import subprocess
import sys
import tempfile
import time
import urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
TOOL = ROOT / ".bin" / ("mygo-preview.exe" if os.name == "nt" else "mygo-preview")
SOURCE = Path(sys.argv[1]).resolve() if len(sys.argv) > 1 else ROOT.parent / "mygo-antdesign"
PROJECT = Path(tempfile.gettempdir()) / "mygo-hotvalues-gallery"
BUTTON = PROJECT / "samples" / "button" / "demo.go"
TABLE = PROJECT / "samples" / "table" / "demo.go"
SESSION = PROJECT / ".mygopreview" / "session.json"
LOG = PROJECT / "tool.log"
OLD, NEW = 'ant.Button("保存", ant.Primary()', 'ant.Button("储存", ant.Primary()'

ok = True


def check(name, cond, detail=""):
    global ok
    print(("  ok   " if cond else "  FAIL ") + name + (("  " + detail) if detail else ""))
    ok = ok and bool(cond)


def main():
    if not TOOL.exists():
        sys.exit("build the tool first: go build -o .bin/mygo-preview.exe ./cmd/mygo-preview")
    demo = SOURCE / "samples" / "button" / "demo.go"
    if not demo.exists() or OLD.encode() not in demo.read_bytes():
        sys.exit(f"no sample with {OLD!r} to edit: {demo}")
    if PROJECT.exists():
        shutil.rmtree(PROJECT, ignore_errors=True)
    shutil.copytree(SOURCE, PROJECT, ignore=shutil.ignore_patterns(".mygopreview", ".git", "node_modules"))
    proc = subprocess.Popen([str(TOOL), "-open=false", "-addr", "127.0.0.1:0", str(PROJECT)], cwd=ROOT,
                            stdout=open(LOG, "ab"), stderr=subprocess.STDOUT)
    url = None

    def text():
        return LOG.read_text("utf-8", errors="replace")

    def api(path, body=None):
        if body is None:
            return json.loads(urllib.request.urlopen(url + path, timeout=30).read())
        req = urllib.request.Request(url + path, data=json.dumps(body).encode(),
                                     headers={"content-type": "application/json"})
        return json.loads(urllib.request.urlopen(req, timeout=60).read())

    def wait(pred, seconds, step=0.05):
        t = time.time()
        while time.time() - t < seconds:
            try:
                v = pred()
                if v:
                    return v
            except Exception:
                pass
            time.sleep(step)
        return None

    def hot_round(tag, orig):
        """Edit the button label, expect a hot update (no recompile), restore."""
        base_build = text().count("重建完成")
        base_hot = text().count("设计值已热更新")
        BUTTON.write_bytes(orig.replace(OLD.encode(), NEW.encode(), 1))
        got = wait(lambda: text().count("设计值已热更新") > base_hot, 20)
        texts = api("/api/texts")["texts"]
        check(f"{tag}: literal hot-updated", got is not None)
        check(f"{tag}: new label is on screen", any("储存" in t for t in texts),
              "" if any("储存" in t for t in texts) else f"view={api('/api/stats').get('view')!r}")
        check(f"{tag}: no recompile", text().count("重建完成") == base_build)
        hot = text().count("设计值已热更新")
        BUTTON.write_bytes(orig)
        wait(lambda: text().count("设计值已热更新") > hot, 20)
        return base_build

    try:
        t0 = time.time()
        while time.time() - t0 < 300:
            try:
                url = json.loads(SESSION.read_text("utf-8"))["url"].rstrip("/")
                api("/api/stats")
                break
            except Exception:
                url = None
                time.sleep(0.2)
        if not url:
            sys.exit(f"preview did not publish a session; see {LOG}")
        time.sleep(1)
        orig_button, orig_table = BUTTON.read_bytes(), TABLE.read_bytes()
        api("/api/click", {"text": "Button"})
        time.sleep(0.8)
        check("Button page shows the label", any("保存" in t for t in api("/api/texts")["texts"]))

        base = hot_round("A. plain", orig_button)

        # B. a structural edit elsewhere rebuilds the host; samples/button is
        # answered from the check cache on the next rounds.
        anchor = b"func Demo() samples.WidgetDemo {"
        if anchor not in orig_table:
            sys.exit(f"structural anchor not found in {TABLE}")
        TABLE.write_bytes(orig_table.replace(anchor, b"var __probe = 1\n\n" + anchor, 1))
        check("B. structural rebuild elsewhere", wait(lambda: text().count("重建完成") > base, 240) is not None)
        time.sleep(1.5)
        check("B. back on the Button page after the rebuild", any("保存" in t for t in api("/api/texts")["texts"]))
        base = hot_round("B. cached package", orig_button)

        # C. a structural edit in samples/button itself: checked from source again.
        fn = b"func Basic() {"
        BUTTON.write_bytes(orig_button.replace(fn, b"var __probe = 1\n\n" + fn, 1))
        check("C. structural rebuild in the edited package", wait(lambda: text().count("重建完成") > base, 240) is not None)
        time.sleep(1.5)
        check("C. back on the Button page after the rebuild", any("保存" in t for t in api("/api/texts")["texts"]))
        hot_round("C. re-checked package", BUTTON.read_bytes())
    finally:
        proc.kill()
        proc.wait(timeout=10)
        try:
            s = json.loads(SESSION.read_text("utf-8"))
        except Exception:
            s = {}
        for pid in (s.get("manager"), s.get("pid")):
            if pid:
                if os.name == "nt":
                    subprocess.run(["taskkill", "/F", "/PID", str(pid)], capture_output=True)
                else:
                    try:
                        os.kill(int(pid), 9)
                    except OSError:
                        pass
        shutil.rmtree(PROJECT, ignore_errors=True)
    print("OK: Gallery hot values survive rebuilds (cached and re-checked packages)" if ok
          else "FAILED: Gallery hot values")
    sys.exit(0 if ok else 1)


if __name__ == "__main__":
    main()
