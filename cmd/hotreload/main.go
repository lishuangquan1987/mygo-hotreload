package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"image/png"
	"log"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	s "github.com/egoist/mygo/style"
)

// theme 是唯一"可热替换"的东西：改它不需要重新编译 Go。
type theme struct {
	Scale float32 `json:"scale"`
	Gap   float32 `json:"gap"`
	Title string  `json:"title"`
}

// store 是宿主侧的长期状态：重建视图不会动它。
type store struct {
	count *ui.Signal[int]
}

var (
	st = &store{count: ui.NewSignal(0)}
	th = theme{Scale: 1, Gap: 12, Title: "hot reload"}
)

// build 就是 view：纯函数，只读 st 与 th。
func build() {
	page := s.Of(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(th.Gap))
	ui.Column().Style(page).Children(func() {
		ui.Textf("count %d", st.count).Style(s.FontSize(34 * th.Scale))
		ui.Text(th.Title).Style(s.FontSize(14 * th.Scale))
		ui.Row().Style(s.Gap(8)).Children(func() {
			ui.Button("+").OnClick(func() { st.count.Update(func(v int) int { return v + 1 }) })
			ui.Button("−").OnClick(func() { st.count.Update(func(v int) int { return v - 1 }) })
		})
	})
}

type host struct {
	mu         sync.Mutex
	tt         *ui.Tester
	w, h       float32
	reloads    int
	lastReload time.Duration
	lastBuild  time.Duration
}

// readTheme looks next to the binary first, then at the repository root,
// so `go run ./cmd/hotreload` works from either directory.
func readTheme() ([]byte, error) {
	if b, err := os.ReadFile("theme.json"); err == nil {
		return b, nil
	}
	return os.ReadFile("../../theme.json")
}

func newHost(w, h float32) *host {
	t0 := time.Now()
	tt := ui.NewTester(build, w, h)
	return &host{tt: tt, w: w, h: h, lastBuild: time.Since(t0)}
}

// reload 是按下 r 时发生的一切：重读外部数据，重建视图，状态不动。
func (hp *host) reload() time.Duration {
	hp.mu.Lock()
	defer hp.mu.Unlock()
	t0 := time.Now()
	if b, err := readTheme(); err == nil {
		var t theme
		if json.Unmarshal(b, &t) == nil {
			if t.Scale <= 0 {
				t.Scale = 1
			}
			th = t
		}
	}
	hp.tt.Close()
	hp.tt = ui.NewTester(build, hp.w, hp.h)
	hp.lastReload = time.Since(t0)
	hp.reloads++
	return hp.lastReload
}

func (hp *host) frame() ([]byte, time.Duration) {
	hp.mu.Lock()
	defer hp.mu.Unlock()
	t0 := time.Now()
	img := hp.tt.Image()
	var buf bytes.Buffer
	png.Encode(&buf, img)
	return buf.Bytes(), time.Since(t0)
}

func (hp *host) click(x, y float32) {
	hp.mu.Lock()
	defer hp.mu.Unlock()
	hp.tt.ClickAt(ui.Point{X: x, Y: y})
}

func (hp *host) stats() string {
	hp.mu.Lock()
	defer hp.mu.Unlock()
	return fmt.Sprintf("reload %d · %.1fms · build %.1fms · reloads %d",
		hp.reloads, float64(hp.lastReload.Microseconds())/1000,
		float64(hp.lastBuild.Microseconds())/1000, hp.reloads)
}

func main() {
	addr := flag.String("addr", "127.0.0.1:5190", "listen address")
	selfTest := flag.Bool("selftest", false, "check reload keeps state, then exit")
	flag.Parse()

	if *selfTest {
		hp := newHost(420, 300)
		for i := 0; i < 3; i++ {
			hp.tt.Click("+")
		}
		fmt.Println("before:", hp.tt.Texts())
		d := hp.reload()
		fmt.Printf("reload %.2fms\n", float64(d.Microseconds())/1000)
		fmt.Println("after: ", hp.tt.Texts())
		return
	}

	hp := newHost(420, 300)

	http.HandleFunc("/", func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("content-type", "text/html; charset=utf-8")
		rw.Write([]byte(page))
	})
	http.HandleFunc("/frame.png", func(rw http.ResponseWriter, r *http.Request) {
		b, d := hp.frame()
		rw.Header().Set("content-type", "image/png")
		rw.Header().Set("x-raster", fmt.Sprintf("%.2fms", float64(d.Microseconds())/1000))
		rw.Write(b)
	})
	http.HandleFunc("/api/reload", func(rw http.ResponseWriter, r *http.Request) {
		d := hp.reload()
		rw.Header().Set("content-type", "application/json")
		fmt.Fprintf(rw, `{"ms":%.2f,"stats":"%s"}`, float64(d.Microseconds())/1000, hp.stats())
	})
	http.HandleFunc("/api/click", func(rw http.ResponseWriter, r *http.Request) {
		var in struct{ X, Y float32 }
		json.NewDecoder(r.Body).Decode(&in)
		hp.click(in.X, in.Y)
		rw.WriteHeader(204)
	})
	log.Printf("hot reload demo on http://%s", *addr)
	log.Fatal(http.ListenAndServe(*addr, nil))
}

const page = `<!doctype html><html lang="zh"><meta charset="utf-8">
<title>mygo 半热重载</title>
<style>
:root{--bg:#0e0f13;--card:#16181f;--line:#262a35;--ink:#e8eaf0;--muted:#8b92a5;--accent:#4b7dff}
*{box-sizing:border-box}body{margin:0;background:var(--bg);color:var(--ink);
font:14px/1.6 -apple-system,"PingFang SC","Microsoft YaHei",sans-serif;
display:flex;align-items:center;justify-content:center;min-height:100vh}
.wrap{width:640px}
.head{display:flex;justify-content:space-between;align-items:baseline;margin-bottom:12px}
h1{font-size:16px;margin:0;font-weight:600}
.hint{color:var(--muted);font-size:12.5px}
kbd{background:#232733;border:1px solid #333a4a;border-bottom-width:2px;border-radius:5px;
padding:1px 6px;font:12px ui-monospace,monospace;color:#cfd6e6}
.stage{background:var(--card);border:1px solid var(--line);border-radius:14px;padding:10px;
position:relative;overflow:hidden}
img{display:block;width:100%;border-radius:8px;background:#fff;cursor:crosshair}
.bar{display:flex;gap:14px;margin-top:10px;color:var(--muted);font-size:12.5px;
font-variant-numeric:tabular-nums}
.bar b{color:var(--ink);font-weight:600}
.flash{position:absolute;inset:0;background:var(--accent);opacity:0;pointer-events:none;
transition:opacity .18s}
.flash.on{opacity:.09}
</style>
<div class=wrap>
<div class=head><h1>mygo 半热重载 <span class=hint>按 <kbd>r</kbd> 重载 · 点画面里的按钮改状态</span></h1></div>
<div class=stage><img id=shot><div class=flash id=fl></div></div>
<div class=bar><span>reload <b id=ms>—</b></span><span>raster <b id=rs>—</b></span>
<span id=st>ready</span><span class=hint style="margin-left:auto">状态由宿主持有，重载不丢</span></div>
</div>
<script>
const shot=document.getElementById('shot'),fl=document.getElementById('fl');
let busy=false;
function load(){ if(busy)return; busy=true;
  const t=Date.now();
  fetch('/frame.png?t='+t).then(r=>{document.getElementById('rs').textContent=r.headers.get('x-raster')||'—';return r.blob()})
  .then(b=>{shot.src=URL.createObjectURL(b);shot.onload=()=>{busy=false}}).catch(()=>busy=false);
}
function reload(){ fetch('/api/reload',{method:'POST'}).then(r=>r.json()).then(j=>{
  document.getElementById('ms').textContent=j.ms.toFixed(1)+'ms';
  fl.classList.add('on');setTimeout(()=>fl.classList.remove('on'),180);
  load();
});}
shot.onclick=e=>{ const r=shot.getBoundingClientRect();
  const x=(e.clientX-r.left)/r.width*420, y=(e.clientY-r.top)/r.height*300;
  fetch('/api/click',{method:'POST',body:JSON.stringify({X:x,Y:y})}).then(load);
};
addEventListener('keydown',e=>{ if(e.key==='r'||e.key==='R'){e.preventDefault();reload();} });
load();
</script>`
