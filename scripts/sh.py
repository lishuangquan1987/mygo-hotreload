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

bash = None
if os.name == "nt":
    # Prefer Git for Windows: the `bash` found first on PATH can be the WSL
    # shim (%LOCALAPPDATA%\Microsoft\WindowsApps\bash.exe), which cannot open
    # a Windows path like E:\repo\script.sh. Git's bash understands it.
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
    if found:
        bash = str(found)
    else:
        on_path = shutil.which("bash")
        if on_path and "windowsapps" not in on_path.lower() and "system32" not in on_path.lower():
            bash = on_path
    if not bash:
        sys.exit("bash not found in Git for Windows or a usable PATH location (install Git for Windows)")
else:
    bash = shutil.which("bash")
    if not bash:
        sys.exit("bash not found on PATH")
env = dict(os.environ, LANG="C.UTF-8", LC_ALL="C.UTF-8")
script = (ROOT / sys.argv[1]).resolve()
sys.exit(subprocess.run([str(bash), str(script), *sys.argv[2:]], cwd=ROOT, env=env).returncode)
