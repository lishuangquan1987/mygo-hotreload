"""End-to-end test: navigation memory across a rebuild.

1. start the preview
2. click a sidebar label (recorded into the host's nav log)
3. make a structural edit (new package-level var, so a recompile happens)
4. after the rebuild, assert the new host actually returned to the original
   view (via /api/stats), with the tool's navlog/replay log lines as diagnostics
"""
import json, os, re, shutil, signal, subprocess, sys, tempfile, time, urllib.parse, urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
SOURCE = Path(sys.argv[1]).resolve() if len(sys.argv) > 1 else ROOT.parent / "mygo-antdesign"
TMP = Path(tempfile.gettempdir()) / "mygo-nav-verify"
PROJECT = TMP
TOOL = ROOT / ".bin" / ("mygo-preview.exe" if os.name == "nt" else "mygo-preview")
DEMO = PROJECT / "samples" / "button" / "demo.go"
SESSION = PROJECT / ".mygopreview" / "session.json"
NAV = PROJECT / ".mygopreview" / "nav.json"
LOG = ROOT / ".tmp" / "navtest.log"
ERR = ROOT / ".tmp" / "navtest.err"
OUT = ROOT / ".tmp"
OUT.mkdir(parents=True, exist_ok=True)

def api(url, path, method="GET", timeout=60):
    req = urllib.request.Request(url + path, method=method)
    return json.loads(urllib.request.urlopen(req, timeout=timeout).read())


def kill_pid(pid):
    if os.name == "nt":
        subprocess.run(["taskkill", "/F", "/PID", str(pid)], capture_output=True)
    else:
        try:
            os.kill(int(pid), signal.SIGKILL)
        except (ProcessLookupError, PermissionError):
            pass


def kill_session():
    # Kill by pid (manager=tool, pid=host) instead of `taskkill /IM preview.exe`,
    # which would take down every preview on the machine.
    try:
        s = json.loads(SESSION.read_text("utf-8"))
    except Exception:
        s = {}
    for pid in (s.get("manager"), s.get("pid")):
        if pid:
            kill_pid(pid)

def main():
    if TMP.exists():
        shutil.rmtree(TMP, ignore_errors=True)
    shutil.copytree(SOURCE, PROJECT, ignore=shutil.ignore_patterns(".mygopreview", ".git", "node_modules"))
    LOG.write_text("", encoding="utf-8"); ERR.write_text("", encoding="utf-8")
    for f in (SESSION, NAV):
        Path(f).unlink(missing_ok=True)
    env = dict(os.environ, MYGO_PREVIEW_VERBOSE="1")
    # Port 0 lets the OS pick a free port: 5180 can be inside a Windows
    # excluded-port range on machines with Hyper-V/WSL enabled, and the URL
    # is read back from session.json anyway.
    orig = DEMO.read_bytes()
    a = b'func Demo() samples.WidgetDemo {'
    b = b'var __navMemoryProbe = 1\n\nfunc Demo() samples.WidgetDemo {'
    assert a in orig, "pattern not found in demo.go"
    proc = subprocess.Popen([str(TOOL), "-open=false", "-addr", "127.0.0.1:0", str(PROJECT)],
                            cwd=ROOT, env=env, stdout=open(LOG, "ab"), stderr=open(ERR, "ab"))
    try:
        t0 = time.time(); url = None
        while time.time() - t0 < 180:
            if SESSION.exists():
                try: url = json.loads(SESSION.read_text("utf-8"))["url"].rstrip("/")
                except Exception: pass
                if url: break
            time.sleep(0.3)
        assert url, "preview did not come up"
        t1 = time.time()
        while time.time() - t1 < 60:
            try:
                urllib.request.urlopen(url + "/frame.png", timeout=2); break
            except Exception: time.sleep(0.3)
        # 1. navigate: the click lands in the host's nav log
        req = urllib.request.Request(url + "/api/click",
                                     data=json.dumps({"text": "Button"}).encode(),
                                     headers={"Content-Type": "application/json"}, method="POST")
        r = json.loads(urllib.request.urlopen(req, timeout=60).read())
        print("click Button:", r)
        time.sleep(0.8)
        nav = api(url, "/api/navlog")
        print("host navlog:", nav["labels"])
        assert nav["labels"], "host did not record the click"
        before_view = api(url, "/api/stats").get("view", "")
        print("view before the edit:", repr(before_view))
        # 2. structural edit: forces a recompile. (A changed string literal
        #    is now a design-value hot update and does NOT recompile, which
        #    would never exercise the nav-log hand-over this test checks.)
        since = sum(1 for l in LOG.read_text("utf-8", errors="replace").splitlines()
                    if "重建完成" in l)
        DEMO.write_bytes(orig.replace(a, b, 1))
        assert b in DEMO.read_bytes(), "edit did not land on disk"
        print("edit landed on disk; waiting for the rebuild")
        # Since-edit counter (like bench_reload): markers printed before the
        # edit (the cold build) must not count toward the rebuild, or an
        # earlier stray rebuild would satisfy the check instantly.
        t2 = time.time()
        rebuilt = False
        lines = []
        while time.time() - t2 < 60:
            lines = LOG.read_text("utf-8", errors="replace").splitlines()
            if sum(1 for l in lines if "重建完成" in l) > since:
                rebuilt = True; break
            time.sleep(0.2)
        print("rebuild #2 completed:", rebuilt)
        assert rebuilt, "no second rebuild marker within 60s after the edit"
        for l in lines[-6:]:
            if any(k in l for k in ("重建", "视图已", "navlog", "就地")):
                print("  log:", l.strip())
        time.sleep(3)  # let the new host settle and replay
        print("--- navlog fetched by tool ---")
        for l in LOG.read_text("utf-8", errors="replace").splitlines():
            if "navlog" in l: print("  ", l.strip())
        print("--- host replay ---")
        replayed = 0
        for l in (LOG.read_text("utf-8", errors="replace") + "\n" + ERR.read_text("utf-8", errors="replace")).splitlines():
            m = re.search(r"back on the view you were editing: replayed (\d+) click", l)
            if m:
                print("  ", l.strip())
                replayed = max(replayed, int(m.group(1)))
        navfile = NAV.exists()
        print("nav.json still present (should be consumed):", navfile)
        assert rebuilt, "structural edit did not rebuild (recompile path not exercised)"
        assert not navfile, "nav.json was not consumed by the new host"
        # The point of the whole test: the new host is back on the view the
        # click navigated to. /api/stats.view is the exact path (named-view
        # restore); the label replay logs "back on the view you were editing".
        after = api(url, "/api/stats")
        after_view = after.get("view", "")
        print("view after the rebuild:", repr(after_view))
        if before_view:
            assert after_view == before_view, (
                f"rebuild lost the view: was {before_view!r}, now {after_view!r}")
        else:
            # /api/stats.view tracks named views only; label navigation leaves
            # it empty. The host's success line with N>0 is the real evidence.
            assert replayed > 0, "new host did not successfully replay any navigation step"
            print(f"label-replay path: host replayed {replayed} step(s)")
        print("OK: navigation memory survived the rebuild")
    finally:
        proc.kill(); proc.wait(timeout=10); time.sleep(0.8)
        kill_session()
        # The run edited only its private copy; the real project is untouched.
        shutil.rmtree(TMP, ignore_errors=True)

if __name__ == "__main__":
    main()
