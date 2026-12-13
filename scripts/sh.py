"""Runs a bash verification script through Git for Windows' bash.

    python scripts/sh.py scripts/verify-compat.sh

The repo's acceptance scripts are bash. On Windows without bash on PATH this
locates the one shipped with Git and runs the script with a UTF-8 locale.
"""
import os
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
candidates = [
    Path(r"D:\Install\Git\bin\bash.exe"),
    Path(r"C:\Program Files\Git\bin\bash.exe"),
    Path(r"C:\Program Files (x86)\Git\bin\bash.exe"),
]
bash = next((b for b in candidates if b.exists()), None)
if not bash:
    sys.exit("bash not found (install Git for Windows)")
env = dict(os.environ, LANG="C.UTF-8", LC_ALL="C.UTF-8")
script = (ROOT / sys.argv[1]).resolve()
sys.exit(subprocess.run([str(bash), str(script), *sys.argv[2:]], cwd=ROOT, env=env).returncode)
