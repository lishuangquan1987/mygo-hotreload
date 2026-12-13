"""End-to-end test: navigation memory across a rebuild.

1. start the preview
2. click a sidebar label (recorded into the host's nav log)
3. edit a string literal (length-changing, so a recompile happens)
4. after the rebuild, check the tool fetched the log and the new host replayed it
"""
import json, os, subprocess, sys, time, urllib.parse, urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
PROJECT = ROOT.parent / "mygo-antdesign"
TOOL = ROOT / ".bin" / "mygo-preview.exe"
DEMO = PROJECT / "samples" / "button" / "demo.go"
SESSION = PROJECT / ".mygopreview" / "session.json"
NAV = PROJECT / ".mygopreview" / "nav.json"
LOG = ROOT / ".tmp" / "navtest.log"
ERR = ROOT / ".tmp" / "navtest.err"

def api(url, path, method="GET", timeout=60):
    req = urllib.request.Request(url + path, method=method)
    return json.loads(urllib.request.urlopen(req, timeout=timeout).read())

def main():
    LOG.write_text("", encoding="utf-8"); ERR.write_text("", encoding="utf-8")
    for f in (SESSION, NAV):
        Path(f).unlink(missing_ok=True)
    env = dict(os.environ, MYGO_PREVIEW_VERBOSE="1")
    proc = subprocess.Popen([str(TOOL), "-open=false", "-addr", "127.0.0.1:5180", str(PROJECT)],
                            cwd=ROOT, env=env, stdout=open(LOG, "ab"), stderr=open(ERR, "ab"))
    try:
        t0 = time.time(); url = None
        while time.time() - t0 < 90:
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
        r = api(url, "/api/click?text=" + urllib.parse.quote("Button"))
        print("click Button:", r)
        time.sleep(0.8)
        nav = api(url, "/api/navlog")
        print("host navlog:", nav["labels"])
        assert nav["labels"], "host did not record the click"
        # 2. edit (length-changing): forces a recompile
        orig = DEMO.read_bytes()
        a = 'ant.Button(c, "保存", ant.Primary()'.encode()
        b = 'ant.Button(c, "保存了", ant.Primary()'.encode()
        assert a in orig, "pattern not found in demo.go"
        DEMO.write_bytes(orig.replace(a, b))
        assert b in DEMO.read_bytes(), "edit did not land on disk"
        print("edit landed on disk; waiting for the rebuild")
        t2 = time.time()
        rebuilt = False
        while time.time() - t2 < 60:
            lines = LOG.read_text("utf-8", errors="replace").splitlines()
            if sum(1 for l in lines if "重建完成" in l) >= 2:
                rebuilt = True; break
            time.sleep(0.2)
        print("rebuild #2 completed:", rebuilt)
        for l in lines[-6:]:
            if any(k in l for k in ("重建", "视图已", "navlog", "就地")):
                print("  log:", l.strip())
        time.sleep(3)  # let the new host settle and replay
        print("--- navlog fetched by tool ---")
        for l in LOG.read_text("utf-8", errors="replace").splitlines():
            if "navlog" in l: print("  ", l.strip())
        print("--- host replay ---")
        for l in ERR.read_text("utf-8", errors="replace").splitlines():
            if "nav" in l.lower() and "replay" in l.lower(): print("  ", l.strip())
        navfile = NAV.exists()
        print("nav.json still present (should be consumed):", navfile)
        # 3. restore
        DEMO.write_bytes(orig)
        time.sleep(1)
    finally:
        proc.kill(); proc.wait(timeout=10); time.sleep(0.8)
        subprocess.run(["taskkill", "/F", "/IM", "preview.exe"], capture_output=True)

if __name__ == "__main__":
    main()
