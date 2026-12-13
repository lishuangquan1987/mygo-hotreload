"""Benchmarks the edit -> reload latency of a running mygo-preview.

    python scripts/bench_reload.py [project] [text|code|both]

text  same-length literal edit: the in-place image patch path (Windows)
code  a length-changing edit: must recompile

The latency is read from the tool's own log line ("文字已就地替换" /
"重建完成" / "视图已重建"), stamped against the moment the file was written.
The tool, the edit and the assertion all run inside this one process on
purpose: on Windows the tool must not outlive the command that started it, or
its child builds get refused by the sandbox's job object (see AGENTS.md).
"""
import os
import shutil
import subprocess
import sys
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
TOOL = ROOT / ".bin" / "mygo-preview.exe"
PROJECT = Path(sys.argv[1]).resolve() if len(sys.argv) > 1 else ROOT.parent / "mygo-antdesign"
KIND = sys.argv[2] if len(sys.argv) > 2 else "both"
DEMO = PROJECT / "samples" / "button" / "demo.go"
SESSION = PROJECT / ".mygopreview" / "session.json"
LOG = ROOT / ".tmp" / "bench.log"
MARKERS = ("就地替换", "重建完成", "视图已重建")
OLD = 'ant.Button(c, "保存", ant.Primary()'
NEW_TEXT = 'ant.Button(c, "储存", ant.Primary()'   # same byte length: patchable
NEW_CODE = 'ant.Button(c, "保存了", ant.Primary()'  # longer: must recompile


def session_url(timeout=90):
    import json
    t0 = time.time()
    while time.time() - t0 < timeout:
        if SESSION.exists():
            try:
                u = json.loads(SESSION.read_text("utf-8")).get("url")
                if u:
                    return u.rstrip("/"), time.time() - t0
            except Exception:
                pass
        time.sleep(0.1)
    return None, time.time() - t0


def wait_marker(log, since, timeout=60):
    t0 = time.time()
    while time.time() - t0 < timeout:
        try:
            lines = [l for l in log.read_text("utf-8", errors="replace").splitlines()
                     if any(m in l for m in MARKERS)]
        except OSError:
            lines = []
        if len(lines) > since:
            return (time.time() - t0) * 1000, lines[-1].strip()
        time.sleep(0.02)
    return -1, ""


def main():
    if not TOOL.exists():
        sys.exit("build the tool first: go build -o .bin/mygo-preview.exe ./cmd/mygo-preview")
    if not DEMO.exists():
        sys.exit(f"no sample to edit: {DEMO}")
    LOG.parent.mkdir(exist_ok=True)
    LOG.write_text("", encoding="utf-8")
    SESSION.unlink(missing_ok=True)
    original = DEMO.read_bytes()
    env = dict(os.environ, MYGO_PREVIEW_VERBOSE="1")
    proc = subprocess.Popen(
        [str(TOOL), "-open=false", "-addr", "127.0.0.1:0", str(PROJECT)],
        cwd=ROOT, env=env, stdout=open(LOG, "ab"), stderr=subprocess.STDOUT)
    try:
        url, cold = session_url()
        if not url:
            sys.exit("preview did not publish a session")
        print(f"cold start       : {cold:.2f}s   {url}")
        time.sleep(1.5)
        for kind in (["text", "code"] if KIND == "both" else [KIND]):
            since = sum(1 for l in LOG.read_text("utf-8", errors="replace").splitlines()
                        if any(m in l for m in MARKERS))
            DEMO.write_bytes(original.replace(OLD.encode(), (NEW_TEXT if kind == "text" else NEW_CODE).encode()))
            ms, line = wait_marker(LOG, since)
            print(f"{kind:<16}: {ms:7.0f} ms   {line}")
            # put the source back and let the tool settle before the next round
            DEMO.write_bytes(original)
            since += 1
            wait_marker(LOG, since, 30)
            time.sleep(0.5)
    finally:
        DEMO.write_bytes(original)
        proc.kill()
        proc.wait(timeout=10)
        time.sleep(0.8)
        # the host is a child of the tool and exits with it; sweep stragglers
        subprocess.run(["taskkill", "/F", "/IM", "preview.exe"], capture_output=True)


if __name__ == "__main__":
    main()
