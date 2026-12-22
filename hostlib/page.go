package hostlib

import "html"

// pageHTML is the preview UI served at /. It draws raw RGBA frames into a
// canvas and forwards pointer, wheel and keyboard input to the host, so the
// previewed app behaves as it does in a real window: hover highlights, scrolls
// drag, buttons press. Nothing is simulated in the page itself — the pixels
// and the reactions both come from the app.
func pageHTML(title string) string {
	// The title lands in the HTML head and the header text: escape it, a
	// project name may carry <, & or quotes.
	title = html.EscapeString(title)
	return `<!doctype html>
<html lang="zh"><head><meta charset="utf-8"><title>` + title + `</title>
<style>
:root{color-scheme:dark}
*{box-sizing:border-box}
body{margin:0;background:#0f0f12;color:#e6e6ea;font:13px/1.4 ui-sans-serif,system-ui,-apple-system,"Segoe UI",sans-serif;height:100vh;display:flex;flex-direction:column;overflow:hidden}
header{display:flex;align-items:center;gap:12px;padding:8px 14px;border-bottom:1px solid #26262c;background:#16161a;flex:none}
.brand{font-weight:600;letter-spacing:.2px;white-space:nowrap}
.brand span{color:#7c7c86;font-weight:400}
.spacer{flex:1}
button,select{background:#222228;color:#e6e6ea;border:1px solid #303038;border-radius:7px;padding:5px 9px;font:inherit;cursor:pointer}
button:hover{background:#2b2b33}
button.on{background:#2f6bff;border-color:#2f6bff;color:#fff}
#meta{color:#8b8b95;font-variant-numeric:tabular-nums;white-space:nowrap}
#state{color:#c9a227;white-space:nowrap}
#state.ready{color:#4c9a5a}
#errbar{display:none;background:#3a1418;color:#ff8a8a;border-bottom:1px solid #5d2a2a;padding:7px 14px;font:12px ui-monospace,monospace;white-space:pre-wrap;max-height:110px;overflow:auto;flex:none}
#errbar.on{display:block}
main{flex:1;display:grid;place-items:center;overflow:auto;padding:16px;min-height:0;
background:radial-gradient(circle at 50% 0%,#1a1a20,#0f0f12 70%)}
.frame{position:relative;border-radius:9px;overflow:hidden;
box-shadow:0 18px 60px #000a,0 0 0 1px #2c2c34;background:#000;line-height:0}
canvas{display:block;
/* Fit a canvas wider than the viewport: a narrow editor panel would
   otherwise show only the middle slice of the frame (a centred grid item
   overflows both sides, and the left overflow has no scrollbar to reach
   back to — the preview reads as a blank card). pos() maps input through
   getBoundingClientRect, so a CSS-scaled canvas stays click-accurate.
   A canvas that fits stays untouched: focused views are still 1:1 crisp. */
max-width:100%;height:auto;
image-rendering:auto;-webkit-user-drag:none;user-select:none;touch-action:none}
/* A focused view is a component, not a window: frame it on the theme's page
   colour with symmetric breathing room, at exactly 1:1 — never scaled, so
   the raster stays crisp. The host crops the window to the content, and the
   card's padding is what centres the widget visually.
   The bottom-right grip resizes the app window by dragging: the card follows
   the window, so the designer can make the component's canvas any size —
   the same gesture as a WPF/Avalonia design surface. */
body.focus .frame{background:#fff;border-radius:12px;padding:32px;
box-shadow:0 18px 60px #000a,0 0 0 1px #2c2c34;
display:grid;place-items:center}
body.focus .frame{padding-right:44px} /* room for the grip inside the card */
#grip{position:absolute;right:6px;bottom:6px;width:18px;height:18px;cursor:nwse-resize;
border-radius:4px;opacity:.35;
background:repeating-linear-gradient(135deg,#999 0 2px,transparent 2px 5px)}
#grip:hover{opacity:.8}
#ime{position:fixed;left:-9999px;top:0;width:1px;height:1px;opacity:0;border:0;padding:0;resize:none}
footer{padding:6px 14px;border-top:1px solid #26262c;color:#7c7c86;display:flex;gap:16px;flex:none;background:#16161a}
kbd{background:#23232a;border:1px solid #34343d;border-bottom-width:2px;border-radius:4px;padding:0 4px;font-size:11px}
#hint{color:#5d5d66}
</style></head><body>
<textarea id="ime" autocomplete="off" autocorrect="off" autocapitalize="off" spellcheck="false" aria-label="preview input"></textarea>
<header>
  <div class="brand">` + title + ` <span>· mygo 原生 UI，无窗口预览</span></div>
  <select id="proj" title="切换到另一个正在预览的项目" hidden></select>
  <div class="spacer"></div>
  <select id="size" title="设备预设">
    <option value="app">桌面 1280×800</option>
    <option value="390x844">手机 390×844</option>
  </select>
  <button id="appview" title="预览整个应用程序（应用自己的主视图与尺寸）" hidden>整应用</button>
  <button id="theme" title="切换明暗">暗色</button>
  <button id="reload" title="重新编译并重建界面（r）">重建</button>
  <span id="state"></span>
  <span id="meta">连接中…</span>
</header>
<div id="errbar"></div>
<main><div class="frame"><canvas id="view"></canvas><div id="grip" title="拖动调整画布大小"></div></div></main>
<footer><span>点击 / 拖动 / 滚轮 / 键盘都作用于真实控件</span><span id="hint">按 <kbd>r</kbd> 重建视图</span><span id="px"></span></footer>
<script>
var cvs = document.getElementById('view');
var ctx = cvs.getContext('2d', {alpha:false});
var meta = document.getElementById('meta');
var stateEl = document.getElementById('state');
var errbar = document.getElementById('errbar');
var pxinfo = document.getElementById('px');
var themeBtn = document.getElementById('theme');
var sizeSel = document.getElementById('size');
var projSel = document.getElementById('proj');
var appBtn = document.getElementById('appview');

var W = 0, H = 0;          // app window size in DIPs, from the host
var appW = 0, appH = 0;    // the size the app asked for (the "application default")
var viewName = '';         // the named view being previewed ("" = the whole app)
var frameId = 0;           // last frame we hold
var dark = false;
var inFlight = false, again = false, lastChange = 0, idleMs = 40;
var pollTimer = 0;
var ime = document.getElementById('ime');
var composing = false;
var imeAllowed = true;
function syncIme(active) {
  if (active && imeAllowed) {
    if (document.activeElement !== ime) { try { ime.focus({preventScroll: true}); } catch (e) { ime.focus(); } }
  } else if (document.activeElement === ime) {
    ime.blur();
  }
}
ime.addEventListener('compositionstart', function () { composing = true; });
ime.addEventListener('compositionupdate', function (e) {
  if (e.data) send({kind: 'compose', text: e.data, caret: e.data.length});
});
ime.addEventListener('compositionend', function (e) {
  composing = false;
  if (e.data) send({kind: 'type', text: e.data});
  else send({kind: 'compose', text: '', caret: 0}); // explicit cancel
  ime.value = '';
});

// ---- input queue -----------------------------------------------------------
// Pointer moves are coalesced (only the last position matters); every other
// event is delivered in order. A failed request never wedges the queue.
var queue = [], pumping = false;

function send(ev) {
  if (ev.kind === 'move') {
    for (var i = queue.length - 1; i >= 0; i--) if (queue[i].kind === 'move') queue.splice(i, 1);
  }
  queue.push(ev);
  pump();
}

async function pump() {
  if (pumping) return;
  pumping = true;
  try {
    while (queue.length) {
      var ev = queue.shift();
      var res = await fetch('/api/input', {
        method: 'POST', headers: {'content-type': 'application/json'}, body: JSON.stringify(ev)
      });
      if (res.ok) {
        var j = await res.json();
        if (typeof j.ime === 'boolean') imeAllowed = j.ime;
        if (typeof j.textInput === 'boolean') syncIme(j.textInput);
        if (j.reload) doReload();
      }
      if (ev.kind === 'resize' || ev.kind === 'scale') await syncStats();
    }
  } catch (e) {
    // A transient network failure must not lose a release/keyup or the rest
    // of a typing burst: put the in-flight event back and retry shortly.
    if (typeof ev !== 'undefined') queue.unshift(ev);
    pumping = false;
    setTimeout(pump, 250);
    return;
  }
  pumping = false;
  tick();
}

// ---- frames ----------------------------------------------------------------
// /frame.raw answers 204 when nothing changed since ?since=N, so polling is
// cheap on an idle UI and instant on a hover.
function scheduleTick(ms) {
  if (pollTimer) { clearTimeout(pollTimer); pollTimer = 0; }
  pollTimer = setTimeout(function () { pollTimer = 0; tick(); }, ms);
}
async function tick() {
  // Every entry point (pump, SSE, timer) shares one timer slot. Without this
  // clear, each interaction could leave the previous timer alive and spawn
  // another independent polling chain.
  if (pollTimer) { clearTimeout(pollTimer); pollTimer = 0; }
  if (inFlight) { again = true; return; }
  inFlight = true;
  var t0 = performance.now();
  try {
    var r = await fetch('/frame.raw?since=' + frameId, {cache: 'no-store'});
    var id = Number(r.headers.get('X-Frame') || frameId);
    if (r.status === 200) {
      var buf = await r.arrayBuffer();
      var w = Number(r.headers.get('X-W')), h = Number(r.headers.get('X-H'));
      if (cvs.width !== w || cvs.height !== h) { cvs.width = w; cvs.height = h; }
      ctx.putImageData(new ImageData(new Uint8ClampedArray(buf), w, h), 0, 0);
      cvs.style.cursor = r.headers.get('X-Cursor') || 'default';
      frameId = id;
      lastChange = performance.now();
      meta.textContent = '帧 ' + (performance.now() - t0).toFixed(0) + 'ms · #' + frameId;
      pxinfo.textContent = w + '×' + h + ' px';
      idleMs = 40;
    } else if (r.status === 204) {
      frameId = id || frameId;
      // Back off while nothing moves: 25 fps while interacting, 8 fps idle.
      idleMs = (performance.now() - lastChange > 1200) ? 120 : 40;
    }
  } catch (e) {
    idleMs = 300; // host restarting (rebuild); keep trying, slowly
  }
  inFlight = false;
  if (again || queue.length) { again = false; tick(); }
  else scheduleTick(idleMs);
}

// ---- geometry --------------------------------------------------------------
function syncStats() {
  return fetch('/api/stats', {cache: 'no-store'}).then(function (r) { return r.json(); }).then(function (s) {
    var resized = (W !== s.w || H !== s.h);
    W = s.w; H = s.h;
    // The app's own size comes from the host: the preview may be fitted to a
    // focused view, so the page cannot infer it from the current w/h.
    if (s.appW) { appW = s.appW; appH = s.appH; }
    if (resized) {
      pxinfo.textContent = Math.round(W) + '×' + Math.round(H) + ' px';
    }
    sizeSel.options[0].text = '桌面 ' + Math.round(appW) + '×' + Math.round(appH);
    if (s.buildErr) { errbar.textContent = '编译失败（继续提供上一个可用版本）\n' + s.buildErr; errbar.classList.add('on'); }
    else errbar.classList.remove('on');
    if (s.building) { stateEl.textContent = '编译中…'; stateEl.classList.remove('ready'); }
    else if (s.buildErr) { stateEl.textContent = '有编译错误'; stateEl.classList.remove('ready'); }
    else { stateEl.textContent = '已就绪'; stateEl.classList.add('ready'); }
    viewName = s.view || '';
    if (typeof s.ime === 'boolean') imeAllowed = s.ime;
    if (typeof s.textInput === 'boolean') syncIme(s.textInput);
    // A named view is a component under the designer's cursor: frame it like
    // a widget (white card, centred, readable) and offer the way back to the
    // whole application. The app's own view keeps the window look.
    document.body.classList.toggle('focus', !!viewName);
    appBtn.hidden = !viewName;
    appBtn.textContent = '整应用' + (viewName ? '（' + viewName.split('/').pop() + ' → 应用）' : '');
    return s;
  }).catch(function () {});
}

// Pointer position in the app's DIP coordinates: the canvas may be scaled to
// fit the browser window, so always go through its rect.
function pos(e) {
  var r = cvs.getBoundingClientRect();
  // No clamping: a point outside the canvas means "the pointer left the
  // window", which is what clears a hover or cancels a drag.
  return {
    x: (e.clientX - r.left) / r.width * W,
    y: (e.clientY - r.top) / r.height * H
  };
}
function modsof(e) {
  var m = [];
  if (e.ctrlKey) m.push('ctrl');
  if (e.shiftKey) m.push('shift');
  if (e.altKey) m.push('alt');
  if (e.metaKey) m.push('meta');
  return m;
}

// One physical click is one press + one release: the host turns a release
// inside the control into the activation, so a separate click event would
// activate twice (and make toggles look dead).
cvs.addEventListener('pointerdown', function (e) {
  if (e.button !== 0) return;
  cvs.setPointerCapture(e.pointerId);
  var p = pos(e);
  send({kind: 'pressedown', x: p.x, y: p.y, mods: modsof(e)});
  e.preventDefault();
});
cvs.addEventListener('pointerup', function (e) {
  if (e.button !== 0) return;
  var p = pos(e);
  send({kind: 'pressup', x: p.x, y: p.y, mods: modsof(e)});
  e.preventDefault();
});
cvs.addEventListener('pointercancel', function (e) {
  var p = pos(e);
  send({kind: 'pressup', x: p.x, y: p.y});
});
cvs.addEventListener('pointermove', function (e) {
  var p = pos(e);
  send({kind: 'move', x: p.x, y: p.y});
});
cvs.addEventListener('pointerleave', function () {
  // Park the pointer off-canvas so hover styles clear, as leaving a window does.
  send({kind: 'move', x: -1, y: -1});
});
cvs.addEventListener('wheel', function (e) {
  var p = pos(e);
  // Firefox hands wheel deltas in lines (deltaMode 1), not pixels: one line
  // is about 40 px, the value Chrome reports directly.
  var k = e.deltaMode === 1 ? 40 : 1;
  send({kind: 'scroll', x: p.x, y: p.y, dx: e.deltaX * k, dy: e.deltaY * k});
  e.preventDefault();
}, {passive: false});

// ---- keyboard --------------------------------------------------------------
var NAMED = ['Enter','Escape','Backspace','Delete','Insert','Tab','Home','End','PageUp','PageDown',
             'ArrowLeft','ArrowRight','ArrowUp','ArrowDown',
             'F1','F2','F3','F4','F5','F6','F7','F8','F9','F10','F11','F12'];
var heldKeys = Object.create(null);
window.addEventListener('keydown', function (e) {
  if (e.isComposing || composing || e.keyCode === 229) return; // IME owns these keys
  var altGr = !!(e.getModifierState && e.getModifierState('AltGraph'));
  var m = modsof(e);
  if (e.key.length === 1 && !e.metaKey && (!e.ctrlKey || altGr) && (!e.altKey || altGr)) {
    if (e.key === 'r' || e.key === 'R') {
      if (!altGr) { send({kind: 'reloadOrType', text: e.key}); e.preventDefault(); return; }
    }
    send({kind: 'type', text: e.key});
    e.preventDefault();
    return;
  }
  if (NAMED.indexOf(e.key) >= 0) {
    heldKeys[e.code || e.key] = e.key;
    send({kind: 'keydown', key: e.key, mods: m}); e.preventDefault(); return;
  }
  if ((e.ctrlKey || e.metaKey) && e.key.length === 1 && !altGr) {
    heldKeys[e.code || e.key] = e.key.toUpperCase();
    send({kind: 'keydown', key: e.key.toUpperCase(), mods: m});
    e.preventDefault();
  }
});
window.addEventListener('keyup', function (e) {
  if (e.isComposing || composing || e.keyCode === 229) return;
  var held = heldKeys[e.code || e.key];
  if (held) {
    delete heldKeys[e.code || e.key];
    // Release the key we actually pressed, even if a modifier went up first
    // (Ctrl+A then release Ctrl then A still needs the A keyup).
    send({kind: 'keyup', key: held, mods: modsof(e)});
    e.preventDefault();
    return;
  }
  if (e.key.length === 1 && !e.ctrlKey && !e.altKey && !e.metaKey) return;
  // The chord's release must match its press: a Ctrl+A press goes out as
  // "A" (see keydown), so the release of the same chord is upper-cased too.
  if (NAMED.indexOf(e.key) >= 0) send({kind: 'keyup', key: e.key, mods: modsof(e)});
  else if (e.key.length === 1) send({kind: 'keyup', key: e.key.toUpperCase(), mods: modsof(e)});
});
window.addEventListener('blur', function () {
  // The window may lose focus while a key is held; no DOM keyup will arrive.
  // Release everything the host still considers down, including keys sent
  // via Tester.Key (v0) whose matching keyup would otherwise never come.
  for (var code in heldKeys) {
    send({kind: 'keyup', key: heldKeys[code]});
    delete heldKeys[code];
  }
});

// ---- toolbar ---------------------------------------------------------------
// The reload button (and r) asks the tool to recompile. The tool decides:
// sources unchanged -> in-place rebuild (milliseconds, keeps state); changed ->
// full recompile and swap, which is what actually shows new text in code.
function doReload() {
  stateEl.textContent = '重建中…';
  stateEl.classList.remove('ready');
  fetch('/api/rebuild', {method: 'POST', headers: {'content-type': 'application/json'}}).then(function (r) { return r.json(); }).then(function (j) {
    if (!j.ok) { stateEl.textContent = j.reason || '无法重建'; return; }
    // Poll until the tool clears the building flag.
    var tries = 0;
    if (doReload.timer) clearInterval(doReload.timer);
    doReload.timer = setInterval(function () {
      tries++;
      syncStats().then(function (s) {
        if ((s && !s.building) || tries > 120) {
          clearInterval(doReload.timer);
          doReload.timer = 0;
        }
      });
    }, 250);
  }).catch(function () { stateEl.textContent = '重建请求失败'; });
}
document.getElementById('reload').onclick = doReload;

sizeSel.onchange = function (e) {
  var v = e.target.value;
  if (v === 'app') { send({kind: 'resize', w: appW || W, h: appH || H, cap: true}); return; }
  var p = v.split('x');
  send({kind: 'resize', w: Number(p[0]), h: Number(p[1]), cap: true});
};
// Returning to the whole application resets the size too, so the toolbar's
// size select and the frame agree again.
appBtn.onclick = function () {
  fetch('/api/view', {method: 'POST', headers: {'content-type': 'application/json'},
    body: JSON.stringify({name: '__app__'})}).then(function () { return syncStats(); });
};
themeBtn.onclick = function () {
  dark = !dark;
  themeBtn.textContent = dark ? '亮色' : '暗色';
  themeBtn.classList.toggle('on', dark);
  send({kind: 'dark', dark: dark});
};

// ---- resize grip -----------------------------------------------------------
// Dragging the grip resizes the app window: the pointer delta becomes a
// series of resize events (the same channel the device presets use), so the
// host re-renders at the new size and the card follows the window. Only in
// focus mode — the whole app is a real window, not a design surface.
var grip = document.getElementById('grip');
var dragging = false, dragW = 0, dragH = 0, lastX = 0, lastY = 0;
var resizeReq = null, resizeBusy = false, resizeWaiters = [];
function queueResize(w, h) {
  resizeReq = {w: Math.round(w), h: Math.round(h)};
  if (resizeBusy) return;
  resizeBusy = true;
  (async function () {
    while (resizeReq) {
      var req = resizeReq; resizeReq = null;
      try {
        await fetch('/api/input', {method: 'POST', headers: {'content-type': 'application/json'},
          body: JSON.stringify({kind: 'resize', w: req.w, h: req.h})});
      } catch (e) { /* the next move retries */ }
    }
    resizeBusy = false;
    var ws = resizeWaiters; resizeWaiters = [];
    ws.forEach(function (resolve) { resolve(); });
  })();
}
function resizeIdle() {
  return resizeBusy ? new Promise(function (resolve) { resizeWaiters.push(resolve); }) : Promise.resolve();
}
function gripVisible() { return document.body.classList.contains('focus'); }
grip.addEventListener('pointerdown', function (e) {
  if (!gripVisible()) return;
  dragging = true; dragW = W; dragH = H; lastX = e.clientX; lastY = e.clientY;
  grip.setPointerCapture(e.pointerId);
  e.preventDefault(); e.stopPropagation();
});
grip.addEventListener('pointermove', function (e) {
  if (!dragging) return;
  var dx = e.clientX - lastX, dy = e.clientY - lastY;
  lastX = e.clientX; lastY = e.clientY;
  dragW = Math.max(24, Math.min(1600, dragW + dx));
  dragH = Math.max(24, Math.min(1600, dragH + dy));
  // Serialize resize requests and always send the latest size last: parallel
  // fetches can commit out of order and snap the card back to an old size.
  queueResize(dragW, dragH);
  e.preventDefault(); e.stopPropagation();
});
grip.addEventListener('pointerup', function (e) {
  if (!dragging) return;
  dragging = false;
  grip.releasePointerCapture(e.pointerId);
  queueResize(dragW, dragH);
  resizeIdle().then(function () { return syncStats(); });
  e.preventDefault();
});
grip.addEventListener('dblclick', function () {
  // Double-click returns to the content-fitted size.
  if (!gripVisible()) return;
  resizeIdle().then(function () {
    return fetch('/api/view', {method: 'POST', headers: {'content-type': 'application/json'},
      body: JSON.stringify({name: viewName})});
  }).then(function () { return syncStats(); });
});

// ---- project switcher ------------------------------------------------------
// Every running preview registers itself; this page lists the siblings so a
// workspace of several projects stays one click apart. Switching navigates to
// that preview's own address — each project keeps its own state and build.
var projSig = '';
async function loadProjects() {
  try {
    var j = await (await fetch('/api/workspace', {cache: 'no-store'})).json();
    var list = j.entries || [];
    var sig = list.map(function (e) { return e.id + e.pid; }).join(',');
    if (list.length < 2) { projSel.hidden = true; projSig = sig; return; }
    if (sig === projSig && !projSel.hidden) return;  // nothing changed: keep the open menu
    projSig = sig;
    projSel.innerHTML = '';
    for (var i = 0; i < list.length; i++) {
      var e = list[i];
      var o = document.createElement('option');
      o.value = e.url;
      o.textContent = e.project + (e.current ? '（当前）' : '');
      if (e.current) o.selected = true;
      projSel.appendChild(o);
    }
    projSel.hidden = false;
  } catch (err) { /* registry unavailable: keep the plain title */ }
}
projSel.onchange = function () { if (projSel.value) location.href = projSel.value; };

// ---- boot ------------------------------------------------------------------
// The host pushes a wake on reload / view switch / build errors over one
// server-sent event stream, so the page fetches the new frame immediately
// instead of waiting out its idle poll. EventSource reconnects by itself
// after a host swap; if it is unavailable the polling loop still works.
function connectEvents() {
  if (!window.EventSource) return;
  try {
    var es = new EventSource('/api/events');
    es.addEventListener('frame', function () { tick(); syncStats(); });
    es.addEventListener('wake', function () { syncStats(); tick(); });
    es.onerror = function () { /* browser retries; tick's backoff covers it */ };
  } catch (e) { /* keep polling */ }
}
syncStats().then(function () { tick(); connectEvents(); setInterval(syncStats, 1000); });
loadProjects();
setInterval(loadProjects, 5000);
window.addEventListener('resize', function () { /* CSS keeps it fitted */ });
</script></body></html>`
}
