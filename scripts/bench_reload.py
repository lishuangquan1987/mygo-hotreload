"""Benchmarks the edit -> reload latency of a running mygo-preview.

    python scripts/bench_reload.py [project] [text|code|both]

text  a design-time literal edit: runtime value swap, no recompile
code  a structural edit (new statement): must recompile

The latency is read from the tool's own log line ("设计值已热更新" /
"重建完成" / "视图已重建"), stamped against the moment the file was written.
The tool, the edit and the assertion all run inside this one process on
purpose: on Windows the tool must not outlive the command that started it, or
its child builds get refused by the sandbox's job object (see AGENTS.md).
"""
import os
import json
import shutil
import signal
import subprocess
import sys
import tempfile
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
TOOL = ROOT / ".bin" / ("mygo-preview.exe" if os.name == "nt" else "mygo-preview")
SOURCE = Path(sys.argv[1]).resolve() if len(sys.argv) > 1 else ROOT.parent / "mygo-antdesign"
PROJECT = Path(tempfile.gettempdir()) / "mygo-bench-reload-verify"
KIND = sys.argv[2] if len(sys.argv) > 2 else "both"
DEMO = PROJECT / "samples" / "button" / "demo.go"
SOURCE_DEMO = SOURCE / "samples" / "button" / "demo.go"
SESSION = PROJECT / ".mygopreview" / "session.json"
LOG = ROOT / ".tmp" / "bench.log"
MARKERS = ("设计值已热更新", "就地替换", "重建完成", "视图已重建")


def kill_pid(pid):
    if os.name == "nt":
        subprocess.run(["taskkill", "/F", "/PID", str(pid)], capture_output=True)
    else:
        try:
            os.kill(int(pid), signal.SIGKILL)
        except (ProcessLookupError, PermissionError):
            pass
OLD = 'ant.Button("保存", ant.Primary()'
NEW_TEXT = 'ant.Button("储存", ant.Primary()'   # literal edit: runtime value swap
# A structural edit (new declaration before a demo func) forces a compile
# through the normal watch path. Accept the v0 and v1 shapes of that function.
CODE_PROBES = (
    (b"func Basic(c *ui.Context) {", b"var __benchProbe = 1\n\nfunc Basic(c *ui.Context) {"),
    (b"func Basic() {", b"var __benchProbe = 1\n\nfunc Basic() {"),
)


def session_url(timeout=90):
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


def marker_count(log) -> int:
    try:
        return sum(1 for l in log.read_text("utf-8", errors="replace").splitlines()
                   if any(m in l for m in MARKERS))
    except OSError:
        return 0


def main():
    if not TOOL.exists():
        sys.exit("build the tool first: go build -o .bin/mygo-preview.exe ./cmd/mygo-preview")
    if not SOURCE_DEMO.exists():
        sys.exit(f"no sample to edit: {SOURCE_DEMO}")
    # Edit a private copy, never the user's real Gallery project. A killed
    # benchmark can otherwise leave probe declarations or temporary string
    # changes in their working tree.
    if PROJECT.exists():
        shutil.rmtree(PROJECT, ignore_errors=True)
    shutil.copytree(SOURCE, PROJECT, ignore=shutil.ignore_patterns(".mygopreview", ".git", "node_modules"))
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
            since = marker_count(LOG)
            if kind == "text":
                old, new = OLD.encode(), NEW_TEXT.encode()
            else:
                probe = next((p for p in CODE_PROBES if p[0] in original), None)
                if probe is None:
                    sys.exit(f"structural bench anchor not found in {DEMO}")
                old, new = probe
            edited = original.replace(old, new, 1)
            if edited == original:
                sys.exit(f"the edit did not land: {old!r} not found in {DEMO}")
            DEMO.write_bytes(edited)
            if new not in DEMO.read_bytes():
                sys.exit(f"the edit did not land on disk: expected {new!r} in {DEMO}")
            ms, line = wait_marker(LOG, since)
            if ms < 0:
                sys.exit(f"{kind} edit: no rebuild marker within the timeout (the edit was written, see {LOG})")
            print(f"{kind:<16}: {ms:7.0f} ms   {line}")
            # put the source back and let the tool settle before the next round
            DEMO.write_bytes(original)
            since += 1
            wait_marker(LOG, since, 30)
            time.sleep(0.5)
    finally:
        proc.kill()
        proc.wait(timeout=10)
        time.sleep(0.8)
        # The host is a child of the tool and exits with it; sweep the pids
        # this session recorded instead of killing preview.exe system-wide
        # (another window may be running its own preview).
        try:
            s = json.loads(SESSION.read_text("utf-8"))
        except Exception:
            s = {}
        for pid in (s.get("manager"), s.get("pid")):
            if pid:
                kill_pid(pid)
        shutil.rmtree(PROJECT, ignore_errors=True)


if __name__ == "__main__":
    main()
