package main

// The preview page. It is served by the supervisor, never by a renderer, so
// reloading code never reloads the page: one EventSource stays open for the
// whole session and the image simply re-fetches when a swap lands.

import (
	"net/http"
	"strconv"
	"strings"
)

func (s *server) handlePage(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	html := strings.NewReplacer(
		"{{VIEW}}", s.cfg.view,
		"{{W}}", strconv.FormatFloat(s.cfg.width, 'f', -1, 64),
		"{{H}}", strconv.FormatFloat(s.cfg.height, 'f', -1, 64),
	).Replace(pageHTML)
	w.Write([]byte(html))
}

const pageHTML = `<!doctype html>
<html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>golive · {{VIEW}}</title>
<style>
:root{
  color-scheme:dark;
  --bg:#0d0d10; --panel:#141418; --line:#26262e; --text:#e8e8ee; --dim:#8b8b96;
  --blue:#3b82f6; --amber:#eab308; --red:#ef4444; --green:#22c55e;
}
*{box-sizing:border-box}
html,body{height:100%}
body{margin:0;background:var(--bg);color:var(--text);display:flex;flex-direction:column;
  font:13px/1.45 ui-sans-serif,system-ui,-apple-system,"Segoe UI","Microsoft YaHei",sans-serif;
  -webkit-font-smoothing:antialiased}
header{display:flex;align-items:center;gap:12px;padding:9px 14px;background:var(--panel);
  border-bottom:1px solid var(--line);flex:none;user-select:none}
.brand{display:flex;align-items:baseline;gap:8px;font-weight:600;letter-spacing:.2px}
.brand b{color:var(--blue);font-weight:700}
.brand span{color:var(--dim);font-weight:400;font-size:12px}
.pill{display:flex;align-items:center;gap:7px;padding:4px 10px;border-radius:999px;
  background:#1c1c22;border:1px solid var(--line);font-size:12px;color:var(--dim);
  transition:background .15s,border-color .15s,color .15s;white-space:nowrap}
.pill .dot{width:7px;height:7px;border-radius:50%;background:#55555f;flex:none}
.pill.building{color:#fde68a;border-color:#4a3c10;background:#221d0c}
.pill.building .dot{background:var(--amber);animation:pulse 1s ease-in-out infinite}
.pill.ready{color:#bfdbfe;border-color:#1e3a8a;background:#0f1a2e}
.pill.ready .dot{background:var(--blue);animation:pulse 1.4s ease-in-out infinite}
.pill.applying{color:#bfdbfe;border-color:#1e3a8a;background:#0f1a2e}
.pill.applying .dot{background:var(--blue);animation:pulse .6s linear infinite}
.pill.failed{color:#fecaca;border-color:#5d2a2a;background:#2a1215}
.pill.failed .dot{background:var(--red)}
.pill.idle .dot{background:var(--green)}
@keyframes pulse{0%,100%{opacity:1}50%{opacity:.25}}
.spacer{flex:1}
.btn{background:#1c1c22;color:var(--text);border:1px solid var(--line);border-radius:7px;
  padding:5px 9px;font:inherit;font-size:12px;cursor:pointer;line-height:1}
.btn:hover{background:#25252d;border-color:#35353f}
.btn.on{background:var(--blue);border-color:var(--blue);color:#fff}
.btn kbd{font:11px ui-monospace,monospace;background:#00000033;border-radius:3px;padding:0 3px;margin-left:4px}
select{background:#1c1c22;color:var(--text);border:1px solid var(--line);border-radius:7px;
  padding:5px 7px;font:inherit;font-size:12px;cursor:pointer}
#err{display:none;flex:none;background:#1d0f11;border-bottom:1px solid #5d2a2a;color:#fca5a5;
  font:11.5px/1.5 ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;white-space:pre-wrap;
  padding:9px 14px;max-height:30vh;overflow:auto}
#err.on{display:block}
#err .head{display:flex;gap:8px;align-items:center;color:#f87171;font-weight:600;
  font-family:inherit;margin-bottom:4px}
#err .head .x{margin-left:auto;cursor:pointer;color:#a1a1aa;font-weight:400}
main{flex:1;display:grid;place-items:center;overflow:auto;padding:28px;
  background:radial-gradient(circle at 50% -10%,#1a1a20,#0d0d10 65%)}
.frame{position:relative;border-radius:12px;overflow:hidden;
  box-shadow:0 24px 70px #000c,0 0 0 1px #2c2c36;background:#000}
img{display:block;image-rendering:auto}
img.stale{opacity:.55;transition:opacity .2s}
footer{flex:none;display:flex;gap:18px;align-items:center;padding:7px 14px;background:var(--panel);
  border-top:1px solid var(--line);color:var(--dim);font-size:11.5px}
footer b{color:#c8c8d2;font-weight:500;font-variant-numeric:tabular-nums}
footer .sep{width:1px;height:12px;background:var(--line)}
.hint{display:flex;gap:6px;align-items:center}
kbd{background:#23232b;border:1px solid #35353f;border-bottom-width:2px;border-radius:4px;
  padding:0 4px;font:11px ui-monospace,monospace;color:#d4d4d8}
</style></head><body>

<header>
  <div class="brand"><b>golive</b><span>{{VIEW}}</span></div>
  <div class="pill idle" id="pill"><span class="dot"></span><span id="pilltext">connecting</span></div>
  <div class="spacer"></div>
  <select id="view" title="screen"></select>
  <select id="size" title="window size">
    <option value="900x620">900×620</option>
    <option value="1280x800">1280×800</option>
    <option value="820x1180">820×1180</option>
    <option value="390x844">390×844</option>
  </select>
  <button class="btn" id="theme" title="toggle dark mode">Dark</button>
  <button class="btn" id="scale" title="render scale">1×</button>
  <button class="btn" id="auto" title="apply builds automatically on save">Auto</button>
  <button class="btn" id="apply" title="apply the last build">Apply <kbd>r</kbd></button>
</header>

<div id="err"><div class="head"><span>build failed — last good build still serving</span><span class="x" id="errx">dismiss ✕</span></div><div id="errbody"></div></div>

<main><div class="frame"><img id="shot" alt="preview"></div></main>

<footer>
  <span class="hint"><kbd>r</kbd> apply build</span>
  <span class="hint"><kbd>ctrl</kbd><kbd>r</kbd> force rebuild</span>
  <span class="hint"><kbd>esc</kbd>+<kbd>r</kbd> type r into the app</span>
  <div class="sep"></div>
  <span>build <b id="mbuild">–</b></span>
  <span>swap <b id="mswap">–</b></span>
  <span>theme <b id="mtheme">–</b></span>
  <span>frame <b id="mframe">–</b></span>
  <div class="spacer" style="flex:1"></div>
  <span id="conn" style="color:#8b8b96">live</span>
</footer>

<script>
(function(){
var shot=document.getElementById('shot'), pill=document.getElementById('pill'),
    pilltext=document.getElementById('pilltext'), err=document.getElementById('err'),
    errbody=document.getElementById('errbody'),
    mbuild=document.getElementById('mbuild'), mswap=document.getElementById('mswap'),
    mtheme=document.getElementById('mtheme'), mframe=document.getElementById('mframe'),
    conn=document.getElementById('conn');

var W={{W}}, H={{H}}, scale=1, dark=false, state='boot', pending=false;
var escArmed=false;
var viewsel=document.getElementById('view'), viewsReady=false;

function fmt(x){ return (x==null||x===0) ? '–' : (x<10? x.toFixed(1) : Math.round(x)) + 'ms'; }

function setPill(st, d, errText){
  state = st;
  pill.className = 'pill ' + st;
  var t = {
    boot:'starting', building:'compiling…', ready:'ready · press r',
    applying:'swapping…', failed:'build failed', idle:'in sync'
  }[st] || st;
  if (st==='idle' && d && d.swapMs) t = 'in sync · ' + fmt(d.swapMs);
  if (st==='building') t = 'compiling… ' + (d && d.buildMs ? fmt(d.buildMs) : '');
  pilltext.textContent = t;
  if (errText && errText.length) {
    errbody.textContent = errText; err.classList.add('on');
  } else if (st!=='failed') {
    err.classList.remove('on');
  }
  if (d) {
    if (d.buildMs) mbuild.textContent = fmt(d.buildMs);
    if (d.swapMs)  mswap.textContent  = fmt(d.swapMs);
    if (d.themeMs) mtheme.textContent = fmt(d.themeMs);
  }
}

var drawing=false, drawAgain=false, inputQueue=[], sending=false;
function draw(){
  if (drawing) { drawAgain = true; return; }
  drawing = true;
  var t0 = performance.now();
  fetch('/frame.png?' + Date.now(), {cache:'no-store'}).then(function(r){
    if (!r.ok) throw new Error('no backend');
    var cur = r.headers.get('X-Cursor') || 'default';
    return r.blob().then(function(b){ return {blob:b, cur:cur}; });
  }).then(function(o){
    var url = URL.createObjectURL(o.blob);
    var old = shot.src;
    shot.onload = function(){
      if (old.indexOf('blob:')===0) URL.revokeObjectURL(old);
      shot.style.cursor = o.cur;
      shot.style.width = W + 'px';
      shot.style.height = H + 'px';
      mframe.textContent = fmt(performance.now() - t0);
      shot.classList.remove('stale');
      drawing = false;
      if (drawAgain) { drawAgain = false; draw(); }
    };
    shot.src = url;
  }).catch(function(){
    drawing = false;
    if (drawAgain) { drawAgain = false; draw(); }
  });
}

function post(path, body){
  return fetch(path, {method:'POST', headers:{'content-type':'application/json'},
    body: body ? JSON.stringify(body) : ''});
}
function apply(){ post('/api/apply'); }

function send(body){
  // Never drop a release/keyup because a previous frame is still loading:
  // input is strictly ordered, frames are coalesced separately by draw().
  if (body && body.kind === 'move') {
    for (var i = inputQueue.length - 1; i >= 0; i--) {
      if (inputQueue[i].kind === 'move') inputQueue.splice(i, 1);
    }
  }
  inputQueue.push(body);
  drainInput();
}
function drainInput(){
  if (sending) return;
  sending = true;
  (async function(){
    while (inputQueue.length) {
      var body = inputQueue.shift();
      try {
        var r = await post('/api/input', body);
        if (r && r.ok) await r.text();
      } catch (e) { /* keep draining: one failed request must not wedge releases */ }
    }
    sending = false;
    draw();
  })();
}
function pos(e){
  var r = shot.getBoundingClientRect();
  return {x:(e.clientX-r.left)/r.width*W, y:(e.clientY-r.top)/r.height*H};
}
function modsof(e){
  var m=[]; if(e.ctrlKey)m.push('ctrl'); if(e.shiftKey)m.push('shift');
  if(e.altKey)m.push('alt'); if(e.metaKey)m.push('meta'); return m;
}

shot.addEventListener('mousedown', function(e){ var p=pos(e);
  send({kind:'pressedown',x:p.x,y:p.y,mods:modsof(e)}); });
window.addEventListener('mouseup', function(e){ var p=pos(e);
  send({kind:'pressup',x:p.x,y:p.y}); });
// One physical click is press+release; a synthetic 'click' here would make
// Tester activate the control twice.
var lastMove=0;
shot.addEventListener('mousemove', function(e){
  var now=Date.now(); if(now-lastMove<50) return; lastMove=now;
  var p=pos(e); send({kind:'move',x:p.x,y:p.y});
});
shot.addEventListener('wheel', function(e){
  var p=pos(e); send({kind:'scroll',x:p.x,y:p.y,dx:e.deltaX,dy:e.deltaY});
  e.preventDefault();
}, {passive:false});

window.addEventListener('keydown', function(e){
  var m = modsof(e);
  // Esc arms a latch: the next plain r is typed into the app instead of
  // applying a build (a text field holds the focus). Any other key disarms.
  if (e.key==='Escape' && !e.ctrlKey && !e.altKey && !e.metaKey) {
    escArmed = true;
    send({kind:'keydown', key:'Escape', mods:m}); e.preventDefault(); return;
  }
  if (escArmed && (e.key==='r'||e.key==='R') && !e.ctrlKey && !e.altKey && !e.metaKey && e.key.length===1) {
    escArmed = false;
    send({kind:'type', text:e.key}); e.preventDefault(); return;
  }
  escArmed = false;
  // apply: r (or ctrl/cmd+r for a forced rebuild+apply)
  if ((e.key==='r'||e.key==='R') && !e.altKey) {
    apply(); e.preventDefault(); return;
  }
  if (e.key==='F5') { apply(); e.preventDefault(); return; }
  if (e.key.length===1 && !e.ctrlKey && !e.altKey && !e.metaKey) {
    send({kind:'type', text:e.key}); e.preventDefault(); return;
  }
  if (e.key==='Backspace'||e.key==='Delete'||e.key==='Enter'||e.key==='Escape'||e.key==='Tab'||
      e.key==='Home'||e.key==='End'||e.key==='PageUp'||e.key==='PageDown'||
      e.key.indexOf('Arrow')===0 || /^F\d{1,2}$/.test(e.key)) {
    send({kind:'keydown', key:e.key, mods:m}); e.preventDefault(); return;
  }
  if ((e.ctrlKey||e.metaKey) && e.key.length===1) {
    send({kind:'keydown', key:e.key.toUpperCase(), mods:m}); e.preventDefault();
  }
});
window.addEventListener('keyup', function(e){
  if (e.key.length===1 && !e.ctrlKey && !e.altKey && !e.metaKey) return;
  send({kind:'keyup', key:e.key, mods:modsof(e)});
});

document.getElementById('apply').onclick = apply;
var autobtn = document.getElementById('auto');
autobtn.onclick = function(){
  var on = autobtn.classList.contains('on') ? '0' : '1';
  fetch('/api/auto?on=' + on, {method:'POST'});
};
document.getElementById('errx').onclick = function(){ err.classList.remove('on'); };
viewsel.onchange = function(e){
  shot.classList.add('stale');
  fetch('/api/view?name=' + encodeURIComponent(e.target.value), {method:'POST'})
    .then(function(){ draw(); });
};
document.getElementById('size').onchange = function(e){
  var v = e.target.value.split('x');
  W = +v[0]; H = +v[1];
  shot.classList.add('stale');
  send({kind:'resize', w:W, h:H});
};
document.getElementById('theme').onclick = function(e){
  dark = !dark; e.target.textContent = dark ? 'Light' : 'Dark';
  e.target.classList.toggle('on', dark);
  send({kind:'dark', dark:dark});
};
document.getElementById('scale').onclick = function(e){
  scale = scale === 1 ? 2 : 1; e.target.textContent = scale + '×';
  W = W; shot.classList.add('stale');
  send({kind:'scale', dx:scale});
};

// one long-lived stream: builds, errors and swaps arrive here, never via poll
var es = new EventSource('/api/events');
es.onopen = function(){ conn.textContent='live'; conn.style.color='#6ba97f'; };
es.onerror = function(){ conn.textContent='reconnecting…'; conn.style.color='#b06a6a'; };
es.onmessage = function(ev){
  var d; try { d = JSON.parse(ev.data); } catch(e){ return; }
  if (d.views && !viewsReady) {
    d.views.forEach(function(n){
      var o = document.createElement('option'); o.value = n; o.textContent = n;
      viewsel.appendChild(o);
    });
    viewsReady = true;
  }
  if (d.view) viewsel.value = d.view;
  if (d.t === 'state') {
    pending = d.state === 'ready';
    autobtn.classList.toggle('on', !!d.auto);
    setPill(d.state, d, d.err);
    if (d.state === 'idle') draw();
  } else if (d.t === 'swap') {
    mswap.textContent = fmt(d.ms);
    draw();
  } else if (d.t === 'theme') {
    mtheme.textContent = fmt(d.ms);
    draw();
  } else if (d.t === 'view') {
    viewsel.value = d.name;
    draw();
  }
};

// first paint: match the device pixel ratio so text is crisp on retina only
scale = (window.devicePixelRatio > 1) ? 2 : 1;
document.getElementById('scale').textContent = scale + '×';
draw();
setTimeout(function(){ send({kind:'dark', dark:false}); }, 100);
setTimeout(function(){ if (scale===2) send({kind:'scale', dx:2}); }, 200);
setTimeout(draw, 400);
})();
</script></body></html>`
