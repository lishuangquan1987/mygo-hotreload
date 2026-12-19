"""Runs a bash verification script through Git for Windows' bash.

    python scripts/sh.py scripts/verify-compat.sh

The repo's acceptance scripts are bash. On Windows without bash on PATH this
locates the one shipped with Git and runs the script with a UTF-8 locale.
"""
import os
import shutil
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
if len(sys.argv) < 2:
    sys.exit("usage: python scripts/sh.py <script.sh> [args...]")

bash = shutil.which("bash")
if not bash:
    # No bash on PATH: try Git for Windows' install locations, including the
    # registry-detected per-user install root and a portable Git checkout.
    candidates = []
    for var in ("ProgramW6432", "ProgramFiles(x86)", "ProgramFiles"):
        base = os.environ.get(var)
        if base:
            candidates.append(Path(base) / "Git" / "bin" / "bash.exe")
    local = os.environ.get("LOCALAPPDATA")
    if local:
        candidates.append(Path(local) / "Programs" / "Git" / "bin" / "bash.exe")
    # `where git` finds the git.exe on PATH (...\cmd\git.exe); bash sits two
    # directories up in ...\bin\bash.exe. Covers custom install drives.
    for d in os.environ.get("PATH", "").split(os.pathsep):
        g = Path(d) / "git.exe"
        if g.exists():
            candidates.append(g.parent.parent / "bin" / "bash.exe")
            break
    found = next((b for b in candidates if b.exists()), None)
    if not found:
        sys.exit("bash not found on PATH or in a default Git for Windows location (install Git for Windows)")
    bash = str(found)
env = dict(os.environ, LANG="C.UTF-8", LC_ALL="C.UTF-8")
script = (ROOT / sys.argv[1]).resolve()
sys.exit(subprocess.run([str(bash), str(script), *sys.argv[2:]], cwd=ROOT, env=env).returncode)
