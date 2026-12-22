"""Renders one Gallery sample two ways and saves both images side by side:
the real UI (ui.Tester through the preview host, after navigating to the
sample) and the live wireframe page.

    python scripts/frame_fidelity.py samples/button/Basic samples/input/Basic
"""
import json, subprocess, sys, time, urllib.parse, urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
G = ROOT.parent / "mygo-antdesign"
SHOTS = ROOT / "shots" / "fidelity"
SHOTS.mkdir(parents=True, exist_ok=True)
EDGE = next((p for p in ("C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe",
                         "C:/Program Files/Microsoft/Edge/Application/msedge.exe") if Path(p).exists()), None)


def host_url() -> str:
    s = G / ".mygopreview" / "session.json"
    if not s.exists():
        sys.exit("start the preview first: .bin/mygo-preview.exe -open=false -addr 127.0.0.1:0 ../mygo-antdesign")
    return json.loads(s.read_text("utf-8"))["url"].rstrip("/")


def click(url, label):
    req = urllib.request.Request(f"{url}/api/click",
                                 data=json.dumps({"text": label}).encode(),
                                 headers={"Content-Type": "application/json"}, method="POST")
    return json.loads(urllib.request.urlopen(req, timeout=20).read()).get("ok", False)


def real_png(url, group_label, sample_title, out: Path) -> bool:
    # Gallery layout: a sidebar of control groups, then a card grid of samples;
    # each sample card opens a detail pane where its view is rendered.
    ok1 = click(url, group_label)
    time.sleep(0.5)
    ok2 = click(url, sample_title)
    time.sleep(0.6)
    with urllib.request.urlopen(f"{url}/frame.png?since=0", timeout=20) as r:
        out.write_bytes(r.read())
    return ok1 and ok2


def wire_png(page, out: Path) -> bool:
    if not EDGE:
        sys.exit("no Edge")
    pages = G / ".mygopreview" / "frame" / "pages"
    suffix = "·".join(page.split("/")) + ".html"
    f = next((p for p in pages.glob("*.html") if p.name.endswith(suffix)), None)
    if not f:
        print(f"   no wireframe page for {page}")
        return False
    try:
        out.unlink(missing_ok=True)
    except OSError:
        pass
    try:
        r = subprocess.run([EDGE, "--headless=new", "--disable-gpu", "--hide-scrollbars", "--window-size=900,420",
                            f"--screenshot={out}", f.as_uri()], capture_output=True, timeout=60)
    except subprocess.TimeoutExpired:
        return False
    # Never accept yesterday's screenshot when this headless run failed.
    return r.returncode == 0 and out.exists() and out.stat().st_size > 0


if __name__ == "__main__":
    url = host_url()
    # (package path, sidebar label, sample title shown on its card)
    wanted = [("samples/button/Basic", "按钮", "基础用法"),
              ("samples/input/Basic", "输入框", "基础用法"),
              ("samples/feedback/NotifyKeyDemo", "反馈", "更新通知")]
    if len(sys.argv) > 1:
        wanted = [(a, "", "") for a in sys.argv[1:]]
    for page, grp, title in wanted:
        stem = page.replace("/", "·")
        r, w = SHOTS / (stem + ".real.png"), SHOTS / (stem + ".wire.png")
        if grp:
            # The built-in table knows the sidebar labels; a real shot is only
            # possible when both clicks land.
            rok = real_png(url, grp, title, r)
        else:
            # CLI-arg mode: no labels known, so the real-UI shot was never
            # attempted — report that distinctly instead of a misleading FAIL.
            print(f"{page:36s} real=skipped (no sidebar labels; pass them via the built-in table)  ", end="")
            rok = None
        wok = wire_png(page, w)
        if rok is None:
            print(f"wire={'ok' if wok else 'FAILED'}")
        else:
            print(f"{page:36s} real={'ok' if rok else 'FAILED'}  wire={'ok' if wok else 'FAILED'}")
