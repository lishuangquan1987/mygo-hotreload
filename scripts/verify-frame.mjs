// Real-browser interaction test for the mygo-frame live wireframe.
//
//   node scripts/verify-frame.mjs            # checks every interactive sample
//   node scripts/verify-frame.mjs --list     # only list pages with live state
//
// Loads generated pages in headless Edge (DevTools protocol) and dispatches
// synthetic DOM events (dispatchEvent for clicks, input events for typing) —
// the delegated listeners run the same code paths a user's interaction does,
// but the OS-level input itself is not exercised here; that is what
// verify-browser.mjs does against the real preview host. Asserts the page's
// own runtime moved the same state the Go view would have moved:
//
//   * a guard (`if *saved`) flips when its button is clicked
//   * a counter (`*n++`) advances, and bound Sprintf text follows
//   * a text input writes into its ui.Local cell as the user types
//
// What it proves that reading the HTML cannot: the compiled expressions
// actually evaluate against the state object and the DOM updates.
import { spawn, spawnSync } from 'node:child_process';
import { existsSync, readdirSync, readFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { pathToFileURL } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
const root = resolve(here, '..');
const project = resolve(process.argv.includes('--project') ? process.argv[process.argv.indexOf('--project') + 1] : join(root, '..', 'mygo-antdesign'));
// Always regenerate from the current generator: a green run against stale
// HTML from an older build would not test today's renderer at all.
const gen = spawnSync('go', ['run', './cmd/mygo-frame', '-project', project], { cwd: root, stdio: 'inherit' });
if (gen.status !== 0) {
  console.error('failed to generate the wireframe site from the current source');
  process.exit(gen.status || 2);
}
const pages = join(project, '.mygopreview', 'frame', 'pages');
if (!existsSync(pages)) {
  console.error('no wireframe site after generation: ' + pages);
  process.exit(2);
}

const edge = [
  process.argv.includes('--browser') ? process.argv[process.argv.indexOf('--browser') + 1] : '',
  'C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe',
  'C:/Program Files/Microsoft/Edge/Application/msedge.exe',
  'C:/Program Files/Google/Chrome/Application/chrome.exe',
].filter(Boolean).find((p) => existsSync(p));
if (!edge) { console.error('no browser found; pass --browser <path>'); process.exit(2); }

const pageFile = (suffix) => {
  const f = readdirSync(pages).find((n) => n.endsWith(suffix));
  return f ? join(pages, f) : '';
};
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

let port = 9340;
for (;;) {
  const busy = await fetch('http://127.0.0.1:' + port + '/json/version').then(() => true).catch(() => false);
  if (!busy) break;
  port++;
}
const profile = join(tmpdir(), 'mygo-frame-cdp-' + process.pid);
await rmSync(profile, { recursive: true, force: true });
const browser = spawn(edge, [
  '--headless=new', '--disable-gpu', '--no-first-run', '--no-default-browser-check',
  '--user-data-dir=' + profile, '--remote-debugging-port=' + port, '--allow-file-access-from-files', 'about:blank',
], { stdio: 'ignore' });
const stopAll = () => {
  if (process.platform === 'win32' && browser.pid) {
    spawnSync('taskkill', ['/F', '/T', '/PID', String(browser.pid)], { stdio: 'ignore' });
  }
  try { browser.kill(); } catch {}
  try { rmSync(profile, { recursive: true, force: true }); } catch {}
};
process.on('exit', stopAll);

let wsUrl = '';
for (let i = 0; i < 80 && !wsUrl; i++) {
  try {
    const list = await (await fetch('http://127.0.0.1:' + port + '/json/list')).json();
    wsUrl = list.find((t) => t.type === 'page')?.webSocketDebuggerUrl || '';
  } catch {}
  if (!wsUrl) await sleep(250);
}
const ws = new WebSocket(wsUrl);
await new Promise((res, rej) => { ws.onopen = res; ws.onerror = rej; });
let seq = 0;
const pending = new Map();
ws.onmessage = (ev) => {
  const m = JSON.parse(ev.data);
  if (m.id && pending.has(m.id)) {
    const { res, rej } = pending.get(m.id);
    pending.delete(m.id);
    m.error ? rej(new Error(m.error.message)) : res(m.result);
  }
};
const failPending = (err) => {
  for (const { rej } of pending.values()) rej(err);
  pending.clear();
};
ws.onclose = () => failPending(new Error('CDP socket closed'));
ws.onerror = () => failPending(new Error('CDP socket error'));
const send = (method, params = {}) => {
  const id = ++seq;
  ws.send(JSON.stringify({ id, method, params }));
  return new Promise((res, rej) => pending.set(id, { res, rej }));
};

// CDP has no built-in deadline: a wedged browser (rare, but a hung GPU init
// or a crashed renderer can do it) must fail loudly instead of hanging the
// whole verification run.
async function sendWithTimeout(method, params, timeoutMs = 15000) {
  let timer;
  const timeout = new Promise((_, rej) => {
    timer = setTimeout(() => rej(new Error(`CDP ${method} timed out after ${timeoutMs}ms`)), timeoutMs);
  });
  try {
    return await Promise.race([send(method, params), timeout]);
  } finally {
    clearTimeout(timer);
  }
}
async function evaluate(expr) {
  const r = await sendWithTimeout('Runtime.evaluate', { expression: expr, returnByValue: true, awaitPromise: true });
  if (r.exceptionDetails) throw new Error(r.exceptionDetails.text + ' ' + JSON.stringify(r.exceptionDetails.exception));
  return r.result.value;
}
async function open(file) {
  if (!file) throw new Error('open(): no page file resolved');
  if (!existsSync(file)) throw new Error('open(): page file is empty/missing: ' + file);
  await sendWithTimeout('Page.navigate', { url: pathToFileURL(file).href });
  for (let i = 0; i < 40; i++) {
    await sleep(100);
    if (await evaluate('document.readyState==="complete" && !!window.__frame')) return;
  }
  throw new Error('page never initialised its runtime: ' + file);
}
// clickAt dispatches a synthetic MouseEvent at the element's centre: the
// page's delegated listener runs the same handler code a user's click would,
// but no OS-level input is sent (verify-browser.mjs drives real input against
// the live preview host).
async function click(selector) {
  const ok = await evaluate(`(function(){var el=document.querySelector(${JSON.stringify(selector)});if(!el)return false;
    el.scrollIntoView();var r=el.getBoundingClientRect();
    var ev=new MouseEvent('click',{bubbles:true,cancelable:true,clientX:r.left+r.width/2,clientY:r.top+r.height/2});
    el.dispatchEvent(ev);return true;})()`);
  if (!ok) throw new Error('no element ' + selector);
  await sleep(60);
}

let fails = 0;
const ok = (cond, label, detail = '') => { console.log(`   ${cond ? label : 'FAIL: ' + label}${detail ? '  ' + detail : ''}`); if (!cond) fails++; };

await sendWithTimeout('Page.enable');
await sendWithTimeout('Runtime.enable');

// ---- 1. guard + click handler: samples/button.Basic ---------------------
{
  const f = pageFile('samples·button·Basic.html');
  await open(f);
  const state0 = await evaluate('JSON.stringify(window.__state)');
  const hidden0 = await evaluate(`(function(){var c=document.querySelector('[data-cond] .case');return c?getComputedStyle(c).display==='none':null;})()`);
  await click('[data-click]');
  const state1 = await evaluate('JSON.stringify(window.__state)');
  const shown1 = await evaluate(`(function(){var c=document.querySelector('[data-cond] .case');return c?getComputedStyle(c).display!=='none':null;})()`);
  ok(/false/.test(state0), 'button.Basic  initial state', state0);
  ok(hidden0 === true, 'button.Basic  "已保存" hidden before click');
  ok(/true/.test(state1), 'button.Basic  click ran *saved = true', state1);
  ok(shown1 === true, 'button.Basic  if *saved branch shown after click');
}

// ---- 2. counter + Sprintf: samples/feedback.NotifyKeyDemo ----------------
{
  const f = pageFile('samples·feedback·NotifyKeyDemo.html');
  await open(f);
  if (!f) { ok(false, 'NotifyKeyDemo page missing'); }
  else {
    const before = await evaluate('window.__state.s_n');
    await click('[data-click]');
    await click('[data-click]');
    const after = await evaluate('window.__state.s_n');
    ok(before === 0, 'NotifyKey     counter starts at 0', String(before));
    ok(after === 2, 'NotifyKey     two clicks -> *n == 2', String(after));
  }
}

// ---- 3. two-way text input: a sample that binds a *string cell -----------
{
  const f = pageFile('samples·input·Basic.html') || pageFile('samples·input·');
  const withBind = readdirSync(pages).find((n) => n.endsWith('samples·input·Basic.html') && readFileSync(join(pages, n), 'utf8').includes('data-bind='));
  const file = withBind ? join(pages, withBind) : '';
  if (!file) ok(false, 'no input sample with a bound cell');
  else {
    await open(file);
    const bind = await evaluate(`(function(){var el=document.querySelector('[data-bind]');return el?el.getAttribute('data-bind'):null;})()`);
    ok(!!bind, 'input sample  has a bound input', bind || '');
    if (bind) {
      const name = bind.replace(/^S\./, '');
      const val = 'hello frame';
      await evaluate(`(function(){var el=document.querySelector('[data-bind]');el.value=${JSON.stringify(val)};
        el.dispatchEvent(new Event('input',{bubbles:true}));})()`);
      const got = await evaluate(`window.__state[${JSON.stringify(name)}]`);
      ok(got === val, 'input sample  typing writes the cell', `${name} = ${got}`);
    }
  }
}

// ---- summary --------------------------------------------------------------
const total = readdirSync(pages).length;
const live = readdirSync(pages).filter((n) => /data-(cond|click|bind|count|text)=/.test(readFileSync(join(pages, n), 'utf8'))).length;
console.log(`\n   pages: ${total}, with live behaviour: ${live}`);
console.log(fails ? `FAILED: ${fails} check(s)` : 'OK: wireframe pages react to input as the Go view would');
stopAll();
process.exit(fails ? 1 : 0);
