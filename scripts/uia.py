"""Desktop automation helpers for driving VSCode as a real user.

Click by screen coordinates, type text, take screenshots — all through
Win32 SendInput / GDI. Importable: `python -c "import sys; sys.path.insert(0,
'scripts'); from uia import *"`.

Coordinate convention: screen pixels (1920x1080 primary display).
"""
import ctypes
import os
import time

user32 = ctypes.windll.user32

MOUSEEVENTF_LEFTDOWN = 0x0002
MOUSEEVENTF_LEFTUP = 0x0004


def click(x, y, settle=0.15):
    user32.SetCursorPos(int(x), int(y))
    time.sleep(settle)
    user32.mouse_event(MOUSEEVENTF_LEFTDOWN, 0, 0, 0, 0)
    time.sleep(0.05)
    user32.mouse_event(MOUSEEVENTF_LEFTUP, 0, 0, 0, 0)
    time.sleep(settle)


def double_click(x, y):
    user32.SetCursorPos(int(x), int(y))
    time.sleep(0.15)
    for _ in range(2):
        user32.mouse_event(MOUSEEVENTF_LEFTDOWN, 0, 0, 0, 0)
        time.sleep(0.03)
        user32.mouse_event(MOUSEEVENTF_LEFTUP, 0, 0, 0, 0)
        time.sleep(0.05)
    time.sleep(0.3)


def screenshot(path, scale=1.0):
    import System  # noqa: F401  (powershell-registered types are NOT available here)
    raise NotImplementedError


def shot(path):
    """Screenshot via PowerShell (GDI is unavailable in plain Python without
    extra deps; the Add-Type lives in the caller)."""
    import subprocess
    safe_path = str(path).replace("'", "''")
    ps = f'''
Add-Type -AssemblyName System.Windows.Forms,System.Drawing
$b = [System.Windows.Forms.Screen]::PrimaryScreen.Bounds
$bmp = New-Object System.Drawing.Bitmap $b.Width, $b.Height
$g = [System.Drawing.Graphics]::FromImage($bmp)
$g.CopyFromScreen($b.Location, [System.Drawing.Point]::Empty, $b.Size)
$bmp.Save('{safe_path}', [System.Drawing.Imaging.ImageFormat]::Png)
$g.Dispose(); $bmp.Dispose()
'''
    subprocess.run(["powershell", "-NoProfile", "-Command", ps], check=True,
                   capture_output=True)


def keys(text):
    """Send keystrokes via WScript.Shell SendKeys (works from Python)."""
    import subprocess
    esc = text.replace('{', '{{').replace('}', '}}')
    for ch in '+^%~()[]':
        esc = esc.replace(ch, '{' + ch + '}')
    # Pass the text through the environment, not through PowerShell source:
    # quotes/$/backticks/newlines in user text must never become PowerShell.
    ps = '$sh = New-Object -ComObject WScript.Shell; $sh.SendKeys($env:MYGO_UIA_TEXT)'
    env = dict(os.environ, MYGO_UIA_TEXT=esc)
    subprocess.run(["powershell", "-NoProfile", "-Command", ps], check=True,
                   capture_output=True, env=env)
