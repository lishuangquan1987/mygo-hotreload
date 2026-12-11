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
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	s "github.com/egoist/mygo/style"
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

func appView() {
	st := &state{
		page: ui.NewSignal(1), dark: ui.NewSignal(true), accent: ui.NewSignal(0),
		scale: ui.NewSignal(1.0), saved: ui.NewSignal(false),
	}
	ui.Column().Style(s.Of(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Hex("#f7f7fa")))).Children(func() {
		ui.Row().Style(s.Of(s.Width(s.Fill), s.Height(s.Fill))).Children(func() {
			sidebarView(st)
			contentView(st)
		})
	})
}

func navItem(label string, i int, st *state) {
	selected := st.page.Get() == i
	bg := s.Hex("#00000000")
	fg := ink
	if selected {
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
		for i, l := range []string{"Overview", "Appearance", "Behavior", "Shortcuts", "About"} {
			navItem(l, i, st)
		}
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

type input struct {
	Kind string  `json:"kind"`
	X    float32 `json:"x"`
	Y    float32 `json:"y"`
	DX   float32 `json:"dx"`
	DY   float32 `json:"dy"`
	Text string  `json:"text"`
	Dark bool    `json:"dark"`
	W    float32 `json:"w"`
	H    float32 `json:"h"`
}

func main() {
	addr := flag.String("addr", "127.0.0.1:5180", "listen address")
	w := flag.Float64("w", 900, "window width in DIPs")
	h := flag.Float64("h", 620, "window height in DIPs")
	flag.Parse()

	hp := newHost(float32(*w), float32(*h))

	http.HandleFunc("/", func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		rw.Write([]byte(page))
	})

	http.HandleFunc("/frame.png", func(rw http.ResponseWriter, r *http.Request) {
		data, raster, total := hp.png()
		rw.Header().Set("Content-Type", "image/png")
		rw.Header().Set("Cache-Control", "no-store")
		rw.Header().Set("X-Raster-Ms", fmt.Sprintf("%.2f", float64(raster.Microseconds())/1000))
		rw.Header().Set("X-Encode-Ms", fmt.Sprintf("%.2f", float64(total.Microseconds())/1000))
		rw.Write(data)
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
		case "move":
			d = hp.do(func() { hp.tt.MoveTo(ui.Point{X: in.X, Y: in.Y}) })
		case "scroll":
			d = hp.do(func() { hp.tt.Scroll(ui.Point{X: in.X, Y: in.Y}, in.DX, in.DY) })
		case "type":
			d = hp.do(func() { hp.tt.Type(in.Text) })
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
img{display:block;image-rendering:auto;cursor:default}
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
<footer><span>click inside the frame to interact</span><span>keys go to the window</span><span>rendered by ui.Tester on the CPU</span></footer>
<script>
const shot=document.getElementById('shot'), meta=document.getElementById('meta');
let scale=2, dark=false, w=900, h=620, busy=false;
async function refresh(t0){
  const r=await fetch('/frame.png?'+Date.now(),{cache:'no-store'});
  const blob=await r.blob();
  const url=URL.createObjectURL(blob);
  const old=shot.src; shot.src=url;
  shot.onload=()=>{ if(old.startsWith('blob:')) URL.revokeObjectURL(old);
    const raster=r.headers.get('X-Raster-Ms'), enc=r.headers.get('X-Encode-Ms');
    const end=performance.now();
    meta.textContent='frame '+(end-t0).toFixed(0)+'ms · raster '+raster+'ms · png '+enc+'ms';
    shot.style.width=w+'px'; shot.style.height=h+'px';
    busy=false; };
}
function draw(){ const t0=performance.now(); refresh(t0); }
async function send(body){
  if(busy) return; busy=true;
  const t0=performance.now();
  await fetch('/api/input',{method:'POST',headers:{'content-type':'application/json'},body:JSON.stringify(body)});
  draw();
}
shot.addEventListener('click',e=>{
  const r=shot.getBoundingClientRect();
  send({kind:'click',x:(e.clientX-r.left)/r.width*w,y:(e.clientY-r.top)/r.height*h});
});
shot.addEventListener('mousemove',e=>{ /* hover is cheap but noisy: send at most every 60ms */
  const now=Date.now(); if(now-lastMove<60) return; lastMove=now;
  const r=shot.getBoundingClientRect();
  send({kind:'move',x:(e.clientX-r.left)/r.width*w,y:(e.clientY-r.top)/r.height*h});
});
let lastMove=0;
shot.addEventListener('wheel',e=>{
  const r=shot.getBoundingClientRect();
  send({kind:'scroll',x:(e.clientX-r.left)/r.width*w,y:(e.clientY-r.top)/r.height*h,dy:e.deltaY});
  e.preventDefault();
},{passive:false});
window.addEventListener('keydown',e=>{
  if(e.metaKey||e.ctrlKey||e.altKey) return;
  if(e.key.length===1){ send({kind:'type',text:e.key}); e.preventDefault(); }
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
