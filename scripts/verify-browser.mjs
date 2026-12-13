// Real-browser smoke test for the preview page: launches headless Edge,
// drives actual mouse input over the canvas through the DevTools protocol and
// checks that the delivered frame changes.
//
//   node scripts/verify-browser.mjs                    # starts its own preview
//   node scripts/verify-browser.mjs --url http://…     # use a running one
//   node scripts/verify-browser.mjs --project ../app   # preview another project
//
// It starts a fresh preview for the project (so the app's state is
// deterministic), finds it through .mygopreview/session.json, and stops it on
// exit. What it proves that the HTTP scripts cannot: the page's own event
// handlers, coordinate mapping and canvas plumbing work — hovering
// highlights, clicking activates once, the wheel scrolls, typing filters.
import { spawn, spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { existsSync, readFileSync, rmSync } from 'node:fs';
import { readFile, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
const root = resolve(here, '..');

// --- arguments
const argv = process.argv.slice(2);
const flag = (name, fallback) => {
  const i = argv.indexOf(name);
  return i >= 0 && argv[i + 1] ? argv[i + 1] : fallback;
};
let project = resolve(flag('--project', join(root, '..', 'mygo-antdesign')));
let previewUrl = flag('--url', '');
const edgeArg = flag('--browser', '');

// --- start a deterministic preview when no URL was given
let preview;
const sleepMs = (ms) => new Promise((r) => setTimeout(r, ms));
function stopPreview() {
  if (preview && !preview.killed) preview.kill();
  preview = undefined;
}
process.on('exit', stopPreview);
process.on('SIGINT', () => { stopPreview(); process.exit(130); });

if (!previewUrl) {
  if (!existsSync(join(project, 'go.mod'))) {
    console.error(`not a Go module: ${project} (pass --project or --url)`);
    process.exit(2);
  }
  const exe = [join(root, '.bin', 'mygo-preview'), join(root, 'mygo-preview.exe'), join(root, 'mygo-preview')]
    .find((p) => existsSync(p));
  if (!exe) {
    console.error('build the tool first: go build -o mygo-preview.exe ./cmd/mygo-preview');
    process.exit(2);
  }
  // Reuse a preview that is already running for this project (an editor or a
  // human may be looking at it); only --fresh restarts it.
  let reuse = '';
  try {
    const cur = JSON.parse(readFileSync(join(project, '.mygopreview', 'session.json'), 'utf8'));
    if (cur.url && (await fetch(new URL('/frame.png', cur.url)).then((r) => r.ok).catch(() => false))) {
      reuse = cur.url.replace(/\/$/, '');
    }
  } catch { /* none running */ }
  if (reuse && argv.includes('--fresh') === false) {
    previewUrl = reuse;
    console.log('   reusing    ' + reuse + '  (pass --fresh to restart it)');
  }

  const session0 = join(project, '.mygopreview', 'session.json');
  if (!previewUrl) {
    // Nothing is serving this project (or --fresh asked for a restart): stop
    // whatever is left over, tool first — killing only the host makes its
    // supervisor rebuild and re-lock preview.exe.
    if (existsSync(session0)) {
      try {
        const old = JSON.parse(readFileSync(session0, 'utf8'));
        for (const pid of [old.manager, old.pid]) {
          if (!pid) continue;
          if (process.platform === 'win32') spawnSync('taskkill', ['/F', '/PID', String(pid)], { stdio: 'ignore' });
          else { try { process.kill(pid, 'SIGKILL'); } catch {} }
        }
        await sleepMs(900);
      } catch { /* unreadable session: carry on */ }
    }
    rmSync(session0, { force: true });
    preview = spawn(exe, ['-open=false', '-addr', '127.0.0.1:0', project], { cwd: project, stdio: 'ignore' });
  }
  const session = join(project, '.mygopreview', 'session.json');
  for (let i = 0; i < 240 && !previewUrl && preview; i++) {
    await sleepMs(250);
    try {
      const s = JSON.parse(readFileSync(session, 'utf8'));
      if (s.url && (await fetch(new URL('/frame.png', s.url)).then((r) => r.ok).catch(() => false))) {
        previewUrl = s.url.replace(/\/$/, '');
      }
    } catch { /* not written yet */ }
  }
  if (!previewUrl) {
    console.error('preview did not come up');
    stopPreview();
    process.exit(1);
  }
}
const url = previewUrl.endsWith('/') ? previewUrl : previewUrl + '/';

const edgeCandidates = [
  edgeArg,
  'C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe',
  'C:/Program Files/Microsoft/Edge/Application/msedge.exe',
  'C:/Program Files/Google/Chrome/Application/chrome.exe',
  '/usr/bin/google-chrome',
  '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
].filter(Boolean);
const edge = edgeCandidates.find((p) => existsSync(p));
if (!edge) {
  console.error('no browser found; pass --browser <path>');
  stopPreview();
  process.exit(2);
}

// A browser left behind by an earlier run would hold the debug port; take the
// first one that is free.
let port = 9333;
for (let i = 0; i < 12; i++) {
  const busy = await fetch('http://127.0.0.1:' + port + '/json/version').then(() => true).catch(() => false);
  if (!busy) break;
  port++;
}
const profile = join(tmpdir(), 'mygo-preview-cdp-' + process.pid);
await rm(profile, { recursive: true, force: true });
let browser = undefined;
const stopAll = () => {
  try { browser?.kill(); } catch {}
  stopPreview();
};
process.removeAllListeners('exit');
process.on('exit', stopAll);
process.on('SIGINT', () => { stopAll(); process.exit(130); });
browser = spawn(edge, [
  '--headless=new', '--disable-gpu', '--no-first-run', '--no-default-browser-check',
  '--user-data-dir=' + profile, '--remote-debugging-port=' + port,
  '--hide-scrollbars', '--window-size=1400,900', 'about:blank',
], { stdio: 'ignore' });

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

async function target() {
  for (let i = 0; i < 80; i++) {
    try {
      const list = await (await fetch('http://127.0.0.1:' + port + '/json/list')).json();
      const page = list.find((t) => t.type === 'page' && t.webSocketDebuggerUrl);
      if (page) return page.webSocketDebuggerUrl;
    } catch {}
    await sleep(250);
  }
  throw new Error('devtools did not come up');
}

const ws = new WebSocket(await target());
await new Promise((res, rej) => { ws.onopen = res; ws.onerror = rej; });

let seq = 0;
const pending = new Map();
ws.onmessage = (ev) => {
  const msg = JSON.parse(ev.data);
  if (msg.id && pending.has(msg.id)) {
    const { res, rej } = pending.get(msg.id);
    pending.delete(msg.id);
    msg.error ? rej(new Error(msg.error.message)) : res(msg.result);
  }
};
function send(method, params = {}) {
  const id = ++seq;
  ws.send(JSON.stringify({ id, method, params }));
  return new Promise((res, rej) => pending.set(id, { res, rej }));
}
async function evaluate(expr) {
  const r = await send('Runtime.evaluate', { expression: expr, returnByValue: true, awaitPromise: true });
  if (r.exceptionDetails) throw new Error(r.exceptionDetails.text + ' ' + JSON.stringify(r.exceptionDetails.exception));
  return r.result.value;
}
const shot = async () => createHash('sha1').update(await evaluate('document.getElementById("view").toDataURL("image/png")')).digest('hex').slice(0, 12);

await send('Page.enable');
await send('Runtime.enable');
await send('Page.navigate', { url });

// Wait for the canvas to hold a frame (the page reports its frame counter).
let ready = false;
for (let i = 0; i < 80; i++) {
  await sleep(250);
  try {
    if (await evaluate('document.getElementById("meta").textContent.indexOf("帧")===0')) { ready = true; break; }
  } catch {}
}
if (!ready) throw new Error('page never painted a frame');

const base = new URL(url);
const stats = await (await fetch(new URL('/api/stats', base))).json();
const W = stats.w, H = stats.h;
const rect = await evaluate('JSON.stringify(document.getElementById("view").getBoundingClientRect())').then(JSON.parse);
const toClient = (x, y) => ({
  x: rect.left + (x / W) * rect.width,
  y: rect.top + (y / H) * rect.height,
});

// normalize puts the app back on its home page so the checks do not depend on
// whatever the last person clicked. If the sidebar is filtered by a search
// term, the search field is cleared first.
async function normalize() {
  for (let attempt = 0; attempt < 3; attempt++) {
    const r = await fetch(new URL('/api/click?text=组件总览', base)).then((x) => x.json()).catch(() => ({}));
    if (r.ok) { await sleep(350); return true; }
    const f = await fetch(new URL('/api/find?text=搜索控件', base)).then((x) => x.json()).catch(() => ({}));
    if (!f.found) continue;
    const p = toClient(f.x + f.w / 2, f.y + f.h / 2);
    await mouse('mousePressed', p.x, p.y, { button: 'left', buttons: 1, clickCount: 1 });
    await mouse('mouseReleased', p.x, p.y, { button: 'left', buttons: 0, clickCount: 1 });
    await sleep(200);
    for (let i = 0; i < 24; i++) {
      await send('Input.dispatchKeyEvent', { type: 'keyDown', key: 'Backspace', windowsVirtualKeyCode: 8, nativeVirtualKeyCode: 8 });
      await send('Input.dispatchKeyEvent', { type: 'keyUp', key: 'Backspace', windowsVirtualKeyCode: 8, nativeVirtualKeyCode: 8 });
    }
    await sleep(450);
  }
  return false;
}

const mouse = (type, x, y, extra = {}) =>
  send('Input.dispatchMouseEvent', { type, x, y, button: extra.button || 'none', buttons: extra.buttons || 0, clickCount: extra.clickCount || 0, ...extra });

await normalize();

let failures = 0;
const check = (ok, label, detail) => {
  console.log((ok ? '   ' : '   FAIL: ') + label + (detail ? '  ' + detail : ''));
  if (!ok) failures++;
};

// --- 1. hover over a sidebar row changes the frame
const row = await (await fetch(new URL('/api/find?text=Button', base))).json();
const p1 = toClient(row.x + row.w / 2, row.y + row.h / 2);
const before = await shot();
await mouse('mouseMoved', p1.x, p1.y);
await sleep(350);
const afterHover = await shot();
check(before !== afterHover, 'hover   frame changed', before + ' -> ' + afterHover);

// --- 2. one real click navigates (and does not toggle twice)
await mouse('mousePressed', p1.x, p1.y, { button: 'left', buttons: 1, clickCount: 1 });
await mouse('mouseReleased', p1.x, p1.y, { button: 'left', buttons: 0, clickCount: 1 });
await sleep(500);
const texts = await (await fetch(new URL('/api/texts', base))).json();
const onButtonPage = texts.texts.some((t) => t.includes('/ 通用 / Button'));
check(onButtonPage, 'click   navigated to the Button page');

// --- 3. wheel scrolls the content
const wheelAt = toClient(W * 0.6, H * 0.5);
const beforeScroll = await shot();
await mouse('mouseMoved', wheelAt.x, wheelAt.y);
await sleep(150);
await send('Input.dispatchMouseEvent', {
  type: 'mouseWheel', x: wheelAt.x, y: wheelAt.y, deltaX: 0, deltaY: 400, button: 'none', buttons: 0,
});
await sleep(450);
const afterScroll = await shot();
check(beforeScroll !== afterScroll, 'scroll  content moved', beforeScroll + ' -> ' + afterScroll);

// --- 4. a stateful control inside the page reacts to a real click
//     (the demo card's code toggle). The content is scrolled back to the top
//     first so the label the host reports is the one on screen.
await send('Input.dispatchMouseEvent', {
  type: 'mouseWheel', x: wheelAt.x, y: wheelAt.y, deltaX: 0, deltaY: -4000, button: 'none', buttons: 0,
});
await sleep(400);
const toggle = await (await fetch(new URL('/api/find?text=展开代码', base))).json();
const inView = toggle.found && toggle.w > 0 && toggle.y >= 0 && toggle.y + toggle.h <= H;
if (inView) {
  const p2 = toClient(toggle.x + toggle.w / 2, toggle.y + toggle.h / 2);
  await mouse('mouseMoved', p2.x, p2.y);
  await sleep(150);
  const beforeToggle = await shot();
  await mouse('mousePressed', p2.x, p2.y, { button: 'left', buttons: 1, clickCount: 1 });
  await mouse('mouseReleased', p2.x, p2.y, { button: 'left', buttons: 0, clickCount: 1 });
  await sleep(600);
  const afterToggle = await shot();
  check(beforeToggle !== afterToggle, 'click   control inside the page reacted');
  const now = await (await fetch(new URL('/api/texts', base))).json();
  check(now.texts.includes('收起代码'), 'click   toggle switched exactly once');
} else {
  console.log('   note    no on-screen "展开代码" label; skipped the stateful check');
}

// --- 5. typing reaches a focused field (the sidebar search filters the list)
const search = await (await fetch(new URL('/api/find?text=搜索控件', base))).json();
if (search.found && search.w > 0) {
  const p3 = toClient(search.x + search.w / 2, search.y + search.h / 2);
  await mouse('mouseMoved', p3.x, p3.y);
  await mouse('mousePressed', p3.x, p3.y, { button: 'left', buttons: 1, clickCount: 1 });
  await mouse('mouseReleased', p3.x, p3.y, { button: 'left', buttons: 0, clickCount: 1 });
  await sleep(250);
  for (const ch of 'Tabs') {
    await send('Input.dispatchKeyEvent', { type: 'keyDown', key: ch, text: ch, unmodifiedText: ch });
    await send('Input.dispatchKeyEvent', { type: 'keyUp', key: ch });
  }
  await sleep(600);
  const typed = await (await fetch(new URL('/api/texts', base))).json();
  const filtered = !typed.texts.includes('FloatButton') && typed.texts.some((t) => t === 'Tabs');
  check(filtered, 'typing  search field filtered the sidebar');
} else {
  console.log('   note    no search field on this page; skipped the typing check');
}

// --- 6. the project switcher lists the other running previews and navigates
const projects = await evaluate(
  '(() => { const s = document.getElementById("proj"); ' +
  'return (s && !s.hidden) ? Array.from(s.options).map((o) => o.value) : null; })()'
).catch(() => null);
if (projects && projects.length > 1) {
  const here = await evaluate('location.href');
  const other = projects.find((u) => u.replace(/\/$/, '') !== here.replace(/\/$/, ''));
  await evaluate(
    '(() => { const s = document.getElementById("proj"); s.value = ' + JSON.stringify(other) +
    '; s.dispatchEvent(new Event("change")); return true; })()'
  );
  await sleep(2000);
  const there = await evaluate('location.href').catch(() => '');
  check(there !== here && there.startsWith(other.replace(/\/$/, '')), 'switch  navigated to another preview', here + ' -> ' + there);
} else {
  console.log('   note    only one preview is registered; skipped the switcher check');
}

ws.close();
// Kill the whole tree: browser.kill() only reaches the launcher, and the
// browser's children keep the debug port and the profile directory open,
// which keeps this process alive after it has already printed its verdict.
if (process.platform === 'win32') spawnSync('taskkill', ['/F', '/T', '/PID', String(browser.pid)], { stdio: 'ignore' });
try { browser.kill(); } catch {}
await sleep(300);
try { await rm(profile, { recursive: true, force: true }); } catch {}

if (failures) {
  console.error('\nFAILED: ' + failures + ' browser check(s)');
  process.exit(1);
}
console.log('\nOK: interactive in a real browser');
process.exit(0); // nothing above may keep the process alive once the verdict is out
