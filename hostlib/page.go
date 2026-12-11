package hostlib

// pageHTML is the preview UI served at /.
func pageHTML(title string) string {
	return `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>` + title + `</title>
<style>
:root{color-scheme:dark}
*{box-sizing:border-box}
body{margin:0;background:#111114;color:#e6e6ea;font:13px/1.4 ui-sans-serif,system-ui,-apple-system,"Segoe UI",sans-serif;height:100vh;display:flex;flex-direction:column}
header{display:flex;align-items:center;gap:14px;padding:10px 14px;border-bottom:1px solid #26262c;background:#17171b}
.brand{font-weight:600;letter-spacing:.2px}
.brand span{color:#7c7c86;font-weight:400}
.spacer{flex:1}
button,select{background:#222228;color:#e6e6ea;border:1px solid #303038;border-radius:7px;padding:5px 9px;font:inherit;cursor:pointer}
button:hover{background:#2b2b33}
button.on{background:#2f6bff;border-color:#2f6bff;color:#fff}
#meta{color:#8b8b95;font-variant-numeric:tabular-nums}
#errbar{display:none;background:#3a1418;color:#ff8a8a;border-bottom:1px solid #5d2a2a;padding:8px 14px;font:12px ui-monospace,monospace;white-space:pre-wrap;max-height:120px;overflow:auto}
#errbar.on{display:block}
main{flex:1;display:grid;place-items:center;overflow:auto;padding:24px;background:
radial-gradient(circle at 50% 0%,#1b1b21,#111114 70%)}
.frame{position:relative;border-radius:10px;overflow:hidden;box-shadow:0 18px 60px #000a,0 0 0 1px #2c2c34}
img{display:block;image-rendering:auto}
footer{padding:8px 14px;border-top:1px solid #26262c;color:#7c7c86;display:flex;gap:16px;background:#17171b}
kbd{background:#23232a;border:1px solid #34343d;border-bottom-width:2px;border-radius:4px;padding:0 4px;font-size:11px}
</style></head><body>
<header>
  <div class="brand">` + title + ` <span>· mygo native UI, headless</span></div>
  <div class="spacer"></div>
  <select id="size">
    <option value="900x620">Desktop 900×620</option>
    <option value="1280x800">Wide 1280×800</option>
    <option value="390x844">Phone 390×844</option>
    <option value="820x1180">Tablet 820×1180</option>
  </select>
  <button id="theme">Dark</button>
  <button id="scale">2×</button>
  <button id="reload">Reload (r)</button>
  <span id="meta">–</span>
</header>
<div id="errbar"></div>
<main><div class="frame"><img id="shot" alt="preview"></div></main>
<footer><span>click / drag / scroll inside the frame</span><span>keyboard goes to the focused control</span><span>rendered by ui.Tester on the CPU</span></footer>
<script>
const shot=document.getElementById('shot'), meta=document.getElementById('meta'),
      errbar=document.getElementById('errbar');
let scale=2, dark=false, w=900, h=620, busy=false;
async function refresh(t0){
  const r=await fetch('/frame.png?'+Date.now(),{cache:'no-store'});
  const blob=await r.blob();
  const url=URL.createObjectURL(blob);
  const old=shot.src; shot.src=url;
  shot.onload=()=>{ if(old.startsWith('blob:')) URL.revokeObjectURL(old);
    shot.style.cursor=r.headers.get('X-Cursor')||'default';
    const end=performance.now();
    meta.textContent='frame '+(end-t0).toFixed(0)+'ms · raster '+r.headers.get('X-Raster-Ms')+'ms · png '+r.headers.get('X-Encode-Ms')+'ms';
    shot.style.width=w+'px'; shot.style.height=h+'px';
    busy=false; };
}
function draw(){ refresh(performance.now()); }
async function send(body){
  if(busy) return; busy=true;
  await fetch('/api/input',{method:'POST',headers:{'content-type':'application/json'},body:JSON.stringify(body)});
  draw();
}
async function checkStats(){
  try {
    const j=await (await fetch('/api/stats',{cache:'no-store'})).json();
    if(j.buildErr){ errbar.textContent='build error (showing last good build):\n'+j.buildErr; errbar.classList.add('on'); }
    else errbar.classList.remove('on');
  } catch(e){}
}
function pos(e){ const r=shot.getBoundingClientRect();
  return {x:(e.clientX-r.left)/r.width*w, y:(e.clientY-r.top)/r.height*h}; }
function modsof(e){ const m=[]; if(e.ctrlKey)m.push('ctrl'); if(e.shiftKey)m.push('shift');
  if(e.altKey)m.push('alt'); if(e.metaKey)m.push('meta'); return m; }
shot.addEventListener('mousedown',e=>{ const p=pos(e);
  send({kind:'pressedown',x:p.x,y:p.y,mods:modsof(e)}); });
window.addEventListener('mouseup',e=>{ const p=pos(e);
  send({kind:'pressup',x:p.x,y:p.y}); });
shot.addEventListener('click',e=>{ const p=pos(e);
  send({kind:'click',x:p.x,y:p.y}); });
let lastMove=0;
shot.addEventListener('mousemove',e=>{
  const now=Date.now(); if(now-lastMove<60) return; lastMove=now;
  const p=pos(e);
  send({kind:'move',x:p.x,y:p.y});
});
shot.addEventListener('wheel',e=>{
  const p=pos(e);
  send({kind:'scroll',x:p.x,y:p.y,dx:e.deltaX,dy:e.deltaY});
  e.preventDefault();
},{passive:false});
window.addEventListener('keydown',e=>{
  const m=modsof(e);
  if(e.key.length===1&&!e.ctrlKey&&!e.altKey&&!e.metaKey){
    // r / R reloads only when no modifier and nothing to type into
    if((e.key==='r'||e.key==='R')&&!hasTextInput()){ doReload(); e.preventDefault(); return; }
    send({kind:'type',text:e.key}); e.preventDefault(); return;
  }
  if(e.key==='Backspace'||e.key==='Delete'||e.key==='Enter'||e.key==='Escape'||e.key==='Tab'||
     e.key==='Home'||e.key==='End'||e.key==='PageUp'||e.key==='PageDown'||e.key.startsWith('Arrow')||
     /^F\d{1,2}$/.test(e.key)){
    send({kind:'keydown',key:e.key,mods:m}); e.preventDefault(); return;
  }
  if((e.ctrlKey||e.metaKey)&&e.key.length===1){
    send({kind:'keydown',key:e.key.toUpperCase(),mods:m}); e.preventDefault();
  }
});
window.addEventListener('keyup',e=>{
  if(e.key.length===1&&!e.ctrlKey&&!e.altKey&&!e.metaKey) return;
  send({kind:'keyup',key:e.key,mods:modsof(e)});
});
// does the previewed UI have a focused text input? then r types, not reloads
let hasText=false;
async function probeTextInput(){
  try{
    const j=await (await fetch('/api/stats',{cache:'no-store'})).json();
    hasText=!!j.textInput;
  }catch(e){}
}
function doReload(){ fetch('/api/reload',{method:'POST'}).then(()=>{checkStats();draw();}); }
document.getElementById('reload').onclick=doReload;
document.getElementById('size').onchange=e=>{
  const [nw,nh]=e.target.value.split('x').map(Number); w=nw; h=nh;
  send({kind:'resize',w,h});
};
document.getElementById('theme').onclick=e=>{
  dark=!dark; e.target.textContent=dark?'Light':'Dark'; e.target.classList.toggle('on',dark);
  send({kind:'dark',dark});
};
document.getElementById('scale').onclick=e=>{
  scale=scale===2?1:2; e.target.textContent=scale+'×';
  send({kind:'scale',dx:scale});
};
setInterval(checkStats, 1000);
setInterval(probeTextInput, 2000);
checkStats(); probeTextInput(); draw();
</script></body></html>`
}
