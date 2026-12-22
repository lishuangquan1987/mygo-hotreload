// Command mygo-preview is a proof of concept of a design-time previewer for
// mygo native UI: it runs the app's view in a headless ui.Tester, renders
// frames on the CPU with Tester.Image, and serves them to a browser, which
// sends pointer and keyboard events back. No GPU, no window, no app bundle.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"image/png"
	"log"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ---- the app's view -------------------------------------------------------

type state struct {
	page   *ui.Signal[int]
	dark   *ui.Signal[bool]
	accent *ui.Signal[int]
	scale  *ui.Signal[float64]
	saved  *ui.Signal[bool]
}

var (
	ink      = s.Hex("#1c1c1e")
	muted    = s.Hex("#8e8e93")
	line     = s.Hex("#e5e5ea")
	card     = s.Hex("#ffffff")
	sidebar  = s.Hex("#f2f2f7")
	accent   = s.Hex("#2f6bff")
	accentIn = s.Hex("#ffffff")
)

// st 是宿主侧的长期状态：按 mygo 的规则，持久 Signal 在启动时创建一次，
// 绝不在 view 里创建（view 每帧都跑，在里面建状态等于每次重置）。
var st = &state{
	page:   ui.NewSignal(1),
	dark:   ui.NewSignal(true),
	accent: ui.NewSignal(0),
	scale:  ui.NewSignal(1.0),
	saved:  ui.NewSignal(false),
}

func appView() {
	ui.Column().Style(s.Of(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Hex("#f7f7fa")))).Children(func() {
		ui.Row().Style(s.Of(s.Width(s.Fill), s.Height(s.Fill))).Children(func() {
			sidebarView(st)
			contentView(st)
		})
	})
}

func navItem(label string, i int, st *state, selected int) {
	isSel := selected == i
	bg := s.Hex("#00000000")
	fg := ink
	if isSel {
		bg, fg = s.Hex("#ffffff"), ink
	}
	ui.Button(label).Style(s.Of(
		s.Width(s.Fill), s.Height(34), s.Padding(0, 10), s.Radius(8),
		s.Background(bg), s.TextColor(fg), s.FontSize(13),
		s.Align(s.Start), s.Justify(s.Start),
	)).OnClick(func() { st.page.Set(i) })
}

func sidebarView(st *state) {
	ui.Column().Style(s.Of(
		s.Width(216), s.Height(s.Fill), s.Padding(16, 14), s.Gap(4),
		s.Background(sidebar), s.BorderWidth(0, 1, 0, 0), s.BorderColor(line),
	)).Children(func() {
		ui.Row().Style(s.Of(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.Padding(0, 0, 0, 10))).Children(func() {
			ui.Column().Style(s.Of(s.Width(22), s.Height(22), s.Radius(6), s.Background(accent))).Children(func() {})
			ui.Text("MyGo Preview").Style(s.Of(s.FontSize(13), s.FontWeight(s.Bold), s.TextColor(ink)))
		})
		// DynamicOn 让选中态跟随 page 信号：视图体只跑一次，普通 Get()
		// 读出来的样式不会随信号更新，只有绑定（或 Dynamic）才行。
		ui.DynamicOn(st.page.Get, func(p int) {
			for i, l := range []string{"Overview", "Appearance", "Behavior", "Shortcuts", "About"} {
				navItem(l, i, st, p)
			}
		})
		ui.Spacer()
		ui.Text("dev · 127.0.0.1").Style(s.Of(s.FontSize(11), s.TextColor(muted)))
	})
}

func cardStyle() s.Attr {
	return s.Of(s.Width(s.Fill), s.Padding(16), s.Radius(12), s.Background(card), s.Gap(10),
		s.BorderWidth(1), s.BorderColor(line))
}

func label(t string) {
	ui.Text(t).Style(s.Of(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(muted)))
}

func rowBetween(left func(), right func()) {
	ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween))).Children(func() {
		left()
		right()
	})
}

func contentView(st *state) {
	ui.Column().Style(s.Of(s.Width(s.Fill), s.Height(s.Fill), s.Padding(24, 22), s.Gap(14))).Children(func() {
		ui.Row().Style(s.Of(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween))).Children(func() {
			ui.Column().Style(s.Of(s.Gap(2))).Children(func() {
				ui.Text("Appearance").Style(s.Of(s.FontSize(22), s.FontWeight(s.Bold), s.TextColor(ink)))
				ui.Text("Live preview of the native UI, rendered on the CPU.").Style(s.Of(s.FontSize(12), s.TextColor(muted)))
			})
			ui.PrimaryButton("Save").Style(s.Of(s.Height(30), s.Padding(0, 14), s.Radius(8), s.FontSize(12))).OnClick(func() {
				st.saved.Set(true)
			})
		})

		ui.Column().Style(cardStyle()).Children(func() {
			label("THEME")
			ui.Segmented(st.accent, "Light", "Dark", "System").Style(s.Width(280))
			ui.Divider()
			ui.Toggle(st.dark, "Follow the system appearance").Style(s.Width(320))
			ui.Toggle(st.saved, "Reduce transparency").Style(s.Width(320))
		})

		ui.Column().Style(cardStyle()).Children(func() {
			label("ACCENT")
			ui.Row().Style(s.Of(s.Gap(8))).Children(func() {
				for i, c := range []s.Color{s.Hex("#2f6bff"), s.Hex("#ff3b30"), s.Hex("#34c759"), s.Hex("#ff9500"), s.Hex("#af52de")} {
					idx := i
					ui.Button("").Style(s.Of(s.Width(24), s.Height(24), s.Radius(12), s.Background(c))).OnClick(func() { st.accent.Set(idx) })
				}
			})
		})

		ui.Column().Style(cardStyle()).Children(func() {
			label("TEXT SIZE")
			rowBetween(func() {
				ui.Text("Interface scale").Style(s.Of(s.FontSize(13), s.TextColor(ink)))
			}, func() {
				ui.Textf("%.0f%%", st.scale.Get()*100).Style(s.Of(s.FontSize(12), s.TextColor(muted)))
			})
			ui.Slider(st.scale, 0.8, 1.4).Style(s.Width(420))
		})
	})
}

// ---- the preview host -----------------------------------------------------

type host struct {
	mu     sync.Mutex
	tt     *ui.Tester
	w, h   float32
	dark   bool
	scale  float32
	frames int
}

func newHost(w, h float32) *host {
	runtime.LockOSThread()
	hp := &host{w: w, h: h, scale: 2}
	hp.tt = ui.NewTester(appView, w, h)
	hp.tt.SetScale(2)
	return hp
}

func (hp *host) png() ([]byte, time.Duration, time.Duration) {
	hp.mu.Lock()
	defer hp.mu.Unlock()
	t0 := time.Now()
	img := hp.tt.Image()
	raster := time.Since(t0)
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&buf, img); err != nil {
		log.Printf("encode: %v", err)
	}
	hp.frames++
	return buf.Bytes(), raster, time.Since(t0)
}

func (hp *host) do(fn func()) time.Duration {
	hp.mu.Lock()
	defer hp.mu.Unlock()
	t0 := time.Now()
	fn()
	return time.Since(t0)
}

// cursor maps the ui cursor shape the frame reports to a CSS cursor for the
// browser, so hover feedback matches what a real window would show.
func (hp *host) cursor() string {
	hp.mu.Lock()
	defer hp.mu.Unlock()
	switch hp.tt.Cursor() {
	case s.CursorPointer:
		return "pointer"
	case s.CursorText:
		return "text"
	case s.CursorMove:
		return "move"
	case s.CursorResizeEW:
		return "ew-resize"
	case s.CursorResizeNS:
		return "ns-resize"
	case s.CursorResizeNWSE:
		return "nwse-resize"
	case s.CursorResizeNESW:
		return "nesw-resize"
	case s.CursorNotAllowed:
		return "not-allowed"
	case s.CursorCrosshair:
		return "crosshair"
	case s.CursorGrab, s.CursorGrabbing:
		return "grab"
	default:
		return "default"
	}
}

type input struct {
	Kind string   `json:"kind"`
	X    float32  `json:"x"`
	Y    float32  `json:"y"`
	DX   float32  `json:"dx"`
	DY   float32  `json:"dy"`
	Text string   `json:"text"`
	Key  string   `json:"key"`
	Code string   `json:"code"`
	Mods []string `json:"mods"`
	Dark bool     `json:"dark"`
	W    float32  `json:"w"`
	H    float32  `json:"h"`
}

// keyFor maps a browser KeyboardEvent to ui.Key. Printable characters go
// through Type (text input); everything else maps by name below.
var namedKeys = map[string]ui.Key{
	"Enter": ui.KeyEnter, "NumpadEnter": ui.KeyEnter,
	"Escape": ui.KeyEscape, "Backspace": ui.KeyBackspace,
	"Tab": ui.KeyTab, "Delete": ui.KeyDelete, "Insert": ui.KeyInsert,
	"Home": ui.KeyHome, "End": ui.KeyEnd,
	"PageUp": ui.KeyPageUp, "PageDown": ui.KeyPageDown,
	"ArrowLeft": ui.KeyLeft, "ArrowRight": ui.KeyRight,
	"ArrowUp": ui.KeyUp, "ArrowDown": ui.KeyDown,
	"F1": ui.KeyF1, "F2": ui.KeyF2, "F3": ui.KeyF3, "F4": ui.KeyF4,
	"F5": ui.KeyF5, "F6": ui.KeyF6, "F7": ui.KeyF7, "F8": ui.KeyF8,
	"F9": ui.KeyF9, "F10": ui.KeyF10, "F11": ui.KeyF11, "F12": ui.KeyF12,
	"Minus": ui.KeyMinus, "Equal": ui.KeyEqual,
	"Comma": ui.KeyComma, "Period": ui.KeyPeriod, "Slash": ui.KeySlash,
	"Semicolon": ui.KeySemicolon, "Quote": ui.KeyQuote,
	"BracketLeft": ui.KeyBracketLeft, "BracketRight": ui.KeyBracketRight,
	"Backslash": ui.KeyBackslash, "Backquote": ui.KeyBackquote,
	"ContextMenu": ui.KeyContextMenu,
	" ":           ui.KeySpace, "Spacebar": ui.KeySpace,
}

// previewKeyFor maps a printable key name to its mygo key constant by
// layout order (KeyA=50, Key0=40), never by the byte's ASCII value.
func previewKeyFor(name string) (ui.Key, bool) {
	if k, ok := namedKeys[name]; ok {
		return k, true
	}
	if len(name) != 1 {
		return 0, false
	}
	c := name[0]
	switch {
	case c >= 'a' && c <= 'z':
		return ui.KeyA + ui.Key(c-'a'), true
	case c >= 'A' && c <= 'Z':
		return ui.KeyA + ui.Key(c-'A'), true
	case c >= '0' && c <= '9':
		return ui.Key0 + ui.Key(c-'0'), true
	}
	switch c {
	case '-':
		return ui.KeyMinus, true
	case '=':
		return ui.KeyEqual, true
	case ',':
		return ui.KeyComma, true
	case '.':
		return ui.KeyPeriod, true
	case '/':
		return ui.KeySlash, true
	case ';':
		return ui.KeySemicolon, true
	case '\'':
		return ui.KeyQuote, true
	case '[':
		return ui.KeyBracketLeft, true
	case ']':
		return ui.KeyBracketRight, true
	case '\\':
		return ui.KeyBackslash, true
	case '`':
		return ui.KeyBackquote, true
	}
	return 0, false
}

func modsOf(in input) ui.Modifiers {
	var m ui.Modifiers
	for _, s := range in.Mods {
		switch s {
		case "ctrl":
			m |= ui.Ctrl
		case "shift":
			m |= ui.Shift
		case "alt":
			m |= ui.Alt
		case "meta":
			m |= ui.Super
		}
	}
	return m
}

func main() {
	addr := flag.String("addr", "127.0.0.1:5180", "listen address")
	w := flag.Float64("w", 900, "window width in DIPs")
	h := flag.Float64("h", 620, "window height in DIPs")
	flag.Parse()

	hp := newHost(float32(*w), float32(*h))

	http.HandleFunc("/", func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		body := strings.NewReplacer(
			"{{W}}", strconv.FormatFloat(*w, 'f', -1, 64),
			"{{H}}", strconv.FormatFloat(*h, 'f', -1, 64),
		).Replace(page)
		rw.Write([]byte(body))
	})

	http.HandleFunc("/frame.png", func(rw http.ResponseWriter, r *http.Request) {
		data, raster, total := hp.png()
		rw.Header().Set("Content-Type", "image/png")
		rw.Header().Set("Cache-Control", "no-store")
		rw.Header().Set("X-Raster-Ms", fmt.Sprintf("%.2f", float64(raster.Microseconds())/1000))
		rw.Header().Set("X-Encode-Ms", fmt.Sprintf("%.2f", float64(total.Microseconds())/1000))
		rw.Header().Set("X-Cursor", hp.cursor())
		rw.Write(data)
	})

	http.HandleFunc("/api/find", func(rw http.ResponseWriter, r *http.Request) {
		text := r.URL.Query().Get("text")
		rect, ok := func() (ui.Rect, bool) {
			hp.mu.Lock()
			defer hp.mu.Unlock()
			return hp.tt.Find(text)
		}()
		rw.Header().Set("Content-Type", "application/json")
		if !ok {
			rw.Write([]byte(`{"found":false}`))
			return
		}
		fmt.Fprintf(rw, `{"found":true,"x":%.2f,"y":%.2f,"w":%.2f,"h":%.2f}`, rect.X, rect.Y, rect.W, rect.H)
	})

	http.HandleFunc("/api/input", func(rw http.ResponseWriter, r *http.Request) {
		var in input
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(rw, err.Error(), 400)
			return
		}
		var d time.Duration
		switch in.Kind {
		case "click":
			d = hp.do(func() { hp.tt.ClickAt(ui.Point{X: in.X, Y: in.Y}) })
		case "pressedown":
			d = hp.do(func() { hp.tt.Press(ui.Point{X: in.X, Y: in.Y}, modsOf(in)) })
		case "pressup":
			d = hp.do(func() { hp.tt.Release(ui.Point{X: in.X, Y: in.Y}) })
		case "move":
			d = hp.do(func() { hp.tt.MoveTo(ui.Point{X: in.X, Y: in.Y}) })
		case "scroll":
			d = hp.do(func() { hp.tt.Scroll(ui.Point{X: in.X, Y: in.Y}, in.DX, in.DY) })
		case "type":
			d = hp.do(func() { hp.tt.Type(in.Text) })
		case "keydown":
			k, ok := namedKeys[in.Key]
			if !ok {
				if len(in.Key) == 1 {
					if modsOf(in) != 0 {
						k, ok = previewKeyFor(in.Key)
					} else {
						d = hp.do(func() { hp.tt.Type(in.Key) })
						break
					}
				}
				if !ok {
					rw.Header().Set("Content-Type", "application/json")
					json.NewEncoder(rw).Encode(map[string]any{"eventMs": 0, "ignored": true})
					return
				}
			}
			km := modsOf(in)
			d = hp.do(func() { hp.tt.KeyPress(km, k) })
		case "keyup":
			k, ok := previewKeyFor(in.Key)
			if !ok {
				rw.Header().Set("Content-Type", "application/json")
				json.NewEncoder(rw).Encode(map[string]any{"eventMs": 0, "ignored": true})
				return
			}
			d = hp.do(func() { hp.tt.KeyRelease(modsOf(in), k) })
		case "dark":
			d = hp.do(func() { hp.tt.SetDark(in.Dark) })
		case "resize":
			d = hp.do(func() { hp.tt.Resize(in.W, in.H); hp.w, hp.h = in.W, in.H })
		case "scale":
			d = hp.do(func() { hp.scale = in.DX; hp.tt.SetScale(in.DX) })
		default:
			http.Error(rw, "unknown kind", 400)
			return
		}
		rw.Header().Set("Content-Type", "application/json")
		json.NewEncoder(rw).Encode(map[string]any{"eventMs": float64(d.Microseconds()) / 1000})
	})

	log.Printf("preview on http://%s", *addr)
	log.Fatal(http.ListenAndServe(*addr, nil))
}

const page = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>mygo preview</title>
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
main{flex:1;display:grid;place-items:center;overflow:auto;padding:24px;background:
radial-gradient(circle at 50% 0%,#1b1b21,#111114 70%)}
.frame{position:relative;border-radius:10px;overflow:hidden;box-shadow:0 18px 60px #000a,0 0 0 1px #2c2c34}
img{display:block;image-rendering:auto}
footer{padding:8px 14px;border-top:1px solid #26262c;color:#7c7c86;display:flex;gap:16px;background:#17171b}
kbd{background:#23232a;border:1px solid #34343d;border-bottom-width:2px;border-radius:4px;padding:0 4px;font-size:11px}
</style></head><body>
<header>
  <div class="brand">mygo preview <span>· native UI, headless</span></div>
  <div class="spacer"></div>
  <select id="size">
    <option value="900x620">Desktop 900×620</option>
    <option value="1280x800">Wide 1280×800</option>
    <option value="390x844">Phone 390×844</option>
    <option value="820x1180">Tablet 820×1180</option>
  </select>
  <button id="theme">Dark</button>
  <button id="scale">2×</button>
  <span id="meta">–</span>
</header>
<main><div class="frame"><img id="shot" alt="preview"></div></main>
<footer><span>click / drag / scroll inside the frame</span><span>keyboard goes to the focused control</span><span>rendered by ui.Tester on the CPU</span></footer>
<script>
const shot=document.getElementById('shot'), meta=document.getElementById('meta');
let scale=2, dark=false, w={{W}}, h={{H}}, down=false;
let drawing=false, drawAgain=false, inputQueue=[], sending=false;
async function refresh(t0){
  try {
    const r=await fetch('/frame.png?'+Date.now(),{cache:'no-store'});
    if (!r.ok) throw new Error('backend '+r.status);
    const blob=await r.blob();
    const url=URL.createObjectURL(blob);
    const old=shot.src; shot.src=url;
    shot.onload=()=>{ if(old.startsWith('blob:')) URL.revokeObjectURL(old);
      const raster=r.headers.get('X-Raster-Ms'), enc=r.headers.get('X-Encode-Ms');
      shot.style.cursor=r.headers.get('X-Cursor')||'default';
      const end=performance.now();
      meta.textContent='frame '+(end-t0).toFixed(0)+'ms · raster '+raster+'ms · png '+enc+'ms';
      shot.style.width=w+'px'; shot.style.height=h+'px';
      drawing=false; if (drawAgain) { drawAgain=false; draw(); } };
  } catch (e) {
    drawing=false; if (drawAgain) { drawAgain=false; draw(); }
  }
}
function draw(){
  if (drawing) { drawAgain=true; return; }
  drawing=true;
  const t0=performance.now(); refresh(t0);
}
function send(body){
  // Inputs are delivered in order even while the previous frame is loading;
  // dropping the release half of a click left controls stuck or dead.
  if (body && body.kind==='move') {
    for (let i=inputQueue.length-1;i>=0;i--) if (inputQueue[i].kind==='move') inputQueue.splice(i,1);
  }
  inputQueue.push(body);
  drainInput();
}
function drainInput(){
  if (sending) return;
  sending=true;
  (async function(){
    while (inputQueue.length) {
      const body=inputQueue.shift();
      try {
        await fetch('/api/input',{method:'POST',headers:{'content-type':'application/json'},body:JSON.stringify(body)});
      } catch (e) { /* keep draining releases after a transient failure */ }
    }
    sending=false;
    draw();
  })();
}
function pos(e){ const r=shot.getBoundingClientRect();
  return {x:(e.clientX-r.left)/r.width*w, y:(e.clientY-r.top)/r.height*h}; }
function modsof(e){ const m=[]; if(e.ctrlKey)m.push('ctrl'); if(e.shiftKey)m.push('shift');
  if(e.altKey)m.push('alt'); if(e.metaKey)m.push('meta'); return m; }
shot.addEventListener('mousedown',e=>{ down=true; const p=pos(e);
  send({kind:'pressedown',x:p.x,y:p.y,mods:modsof(e)}); });
window.addEventListener('mouseup',e=>{ if(!down) return; down=false; const p=pos(e);
  send({kind:'pressup',x:p.x,y:p.y}); });
// press+release already activates the control once; no synthetic click.
shot.addEventListener('mousemove',e=>{ /* hover is cheap but noisy: send at most every 60ms */
  const now=Date.now(); if(now-lastMove<60) return; lastMove=now;
  const p=pos(e);
  send({kind:'move',x:p.x,y:p.y});
});
let lastMove=0;
shot.addEventListener('wheel',e=>{
  const p=pos(e);
  send({kind:'scroll',x:p.x,y:p.y,dx:e.deltaX,dy:e.deltaY});
  e.preventDefault();
},{passive:false});
window.addEventListener('keydown',e=>{
  // let browser shortcuts through; everything else drives the preview
  if((e.ctrlKey||e.metaKey)&&['c','v','x','a','z','y','w','r','t','n'].includes(e.key.toLowerCase())){
    send({kind:'keydown',key:e.key.length===1?e.key.toUpperCase():e.key,mods:modsof(e)});
    e.preventDefault(); return;
  }
  if(e.metaKey&&!e.ctrlKey&&!e.altKey&&e.key.length===1){ send({kind:'keydown',key:e.key.toUpperCase(),mods:['meta']}); e.preventDefault(); return; }
  if(e.key.length===1&&!e.ctrlKey&&!e.altKey&&!e.metaKey){ send({kind:'type',text:e.key}); e.preventDefault(); return; }
  if(e.key==='Backspace'||e.key==='Delete'||e.key==='Enter'||e.key==='Escape'||e.key==='Tab'||
     e.key==='Home'||e.key==='End'||e.key==='PageUp'||e.key==='PageDown'||e.key.startsWith('Arrow')||
     /^F\d{1,2}$/.test(e.key)){
    send({kind:'keydown',key:e.key,mods:modsof(e)}); e.preventDefault(); return;
  }
});
window.addEventListener('keyup',e=>{
  if(e.key.length===1&&!e.ctrlKey&&!e.altKey&&!e.metaKey) return;
  send({kind:'keyup',key:e.key,mods:modsof(e)});
});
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
draw();
</script></body></html>`
