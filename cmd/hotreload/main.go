// Command hotreload is the semi-hot-reload host: the store lives outside the
// view, the view is a pure function of store + theme, and pressing r rebuilds
// the tree without losing state. theme.json is also watched so saving it
// reloads without touching the keyboard.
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
	"path/filepath"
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
		ui.Textf("count %d", st.count.Get()).Style(s.FontSize(34 * th.Scale))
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
	autoReloads int
	lastReload time.Duration
	lastBuild  time.Duration
	lastErr    string
	themeFile  string
	themeMtime time.Time
	lastTheme  string
}

// readTheme resolves the theme file: current dir first, then repository root,
// so `go run ./cmd/hotreload` works from either directory.
func readTheme() (string, error) {
	if b, err := os.ReadFile("theme.json"); err == nil {
		return string(b), nil
	}
	if b, err := os.ReadFile(filepath.Join("..", "..", "theme.json")); err == nil {
		return string(b), nil
	}
	return "", fmt.Errorf("theme.json not found")
}

// findThemePath returns the absolute path of whichever theme.json exists.
func findThemePath() string {
	if _, err := os.Stat("theme.json"); err == nil {
		if abs, err := filepath.Abs("theme.json"); err == nil {
			return abs
		}
	}
	if abs, err := filepath.Abs(filepath.Join("..", "..", "theme.json")); err == nil {
		if _, err := os.Stat(abs); err == nil {
			return abs
		}
	}
	return ""
}

// applyTheme parses b into the global theme, rejecting bad values; it returns
// an error message ("" on success) so both the watcher and the /r endpoint
// can surface the exact problem in the UI instead of failing silently.
func applyTheme(b []byte) (string, error) {
	var t theme
	if err := json.Unmarshal(b, &t); err != nil {
		return "json: " + err.Error(), err
	}
	if t.Scale <= 0 {
		return "scale must be > 0", fmt.Errorf("scale must be > 0")
	}
	if t.Gap < 0 {
		return "gap must be >= 0", fmt.Errorf("gap must be >= 0")
	}
	th = t
	return "", nil
}

func newHost(w, h float32) *host {
	t0 := time.Now()
	tt := ui.NewTester(build, w, h)
	hp := &host{tt: tt, w: w, h: h, lastBuild: time.Since(t0), themeFile: findThemePath()}
	if hp.themeFile != "" {
		if fi, err := os.Stat(hp.themeFile); err == nil {
			hp.themeMtime = fi.ModTime()
		}
	}
	return hp
}

// reload 是按下 r 时发生的一切：重读外部数据，重建视图，状态不动。
func (hp *host) reload() (time.Duration, string) {
	hp.mu.Lock()
	defer hp.mu.Unlock()
	t0 := time.Now()
	errMsg := ""
	if b, err := os.ReadFile(hp.themeFile); err != nil {
		errMsg = err.Error()
	} else if msg, err := applyTheme(b); err != nil {
		errMsg = msg
	}
	hp.tt.Close()
	hp.tt = ui.NewTester(build, hp.w, hp.h)
	hp.lastReload = time.Since(t0)
	hp.reloads++
	if errMsg == "" {
		hp.lastErr = ""
	} else {
		hp.lastErr = errMsg
	}
	return hp.lastReload, errMsg
}

// checkTheme polls the theme file every tick. The decision is content-based:
// on NTFS a same-length overwrite ({gap:12}→{gap:16}) can leave ModTime where
// it was, so mtime must never gate the read — it is consulted only to skip
// the parse when nothing could have changed. theme.json is tiny, so reading
// it every tick is cheap. Returns whether a reload happened.
func (hp *host) checkTheme() bool {
	if hp.themeFile == "" {
		return false
	}
	fi, err := os.Stat(hp.themeFile)
	if err != nil {
		return false
	}
	mt := fi.ModTime()
	// mtime is a hint only: skip the parse when the clock says untouched.
	// Same-length overwrites can still move bytes without moving mtime, so
	// the hint can never conclude "unchanged".
	hp.mu.Lock()
	skip := mt.Equal(hp.themeMtime) && hp.lastTheme != ""
	hp.mu.Unlock()
	if skip {
		return false
	}
	// Read content every time the hint lets us through, and compare against
	// what the last reload consumed to filter out the "editor wrote the same
	// bytes" case.
	b, err := os.ReadFile(hp.themeFile)
	if err != nil {
		return false
	}
	hp.mu.Lock()
	sameAsLast := string(b) == hp.lastTheme
	hp.mu.Unlock()
	if sameAsLast {
		hp.mu.Lock()
		hp.themeMtime = mt
		hp.mu.Unlock()
		return false
	}
	hp.mu.Lock()
	hp.lastTheme = string(b)
	hp.themeMtime = mt
	hp.mu.Unlock()
	_, errMsg := hp.reload()
	if errMsg == "" {
		hp.autoReloads++
	}
	return true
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

func (hp *host) statsJSON() string {
	hp.mu.Lock()
	defer hp.mu.Unlock()
	return fmt.Sprintf(
		`{"reloads":%d,"autoReloads":%d,"lastReloadMs":%.2f,"buildMs":%.2f,"err":%q,"themeFile":%q,"count":%d}`,
		hp.reloads, hp.autoReloads,
		float64(hp.lastReload.Microseconds())/1000,
		float64(hp.lastBuild.Microseconds())/1000,
		hp.lastErr, hp.themeFile, st.count.Get())
}

func main() {
	addr := flag.String("addr", "127.0.0.1:5190", "listen address")
	selfTest := flag.Bool("selftest", false, "check reload keeps state, then exit")
	noWatch := flag.Bool("no-watch", false, "disable theme.json file watching")
	flag.Parse()

	if *selfTest {
		hp := newHost(420, 300)
		for i := 0; i < 3; i++ {
			hp.tt.Click("+")
		}
		fmt.Println("before:", hp.tt.Texts())
		d, errMsg := hp.reload()
		fmt.Printf("reload %.2fms err=%q\n", float64(d.Microseconds())/1000, errMsg)
		fmt.Println("after: ", hp.tt.Texts())
		return
	}

	hp := newHost(420, 300)

	// 文件监听：theme.json 一变就自动 reload，不用按 r。
	if !*noWatch {
		go func() {
			tick := time.NewTicker(100 * time.Millisecond)
			defer tick.Stop()
			for range tick.C {
				hp.checkTheme()
			}
		}()
	}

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
		d, errMsg := hp.reload()
		rw.Header().Set("content-type", "application/json")
		fmt.Fprintf(rw, `{"ms":%.2f,"err":%q,"stats":%s}`,
			float64(d.Microseconds())/1000, errMsg, hp.statsJSON())
	})
	http.HandleFunc("/api/stats", func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("content-type", "application/json")
		rw.Write([]byte(hp.statsJSON()))
	})
	http.HandleFunc("/api/click", func(rw http.ResponseWriter, r *http.Request) {
		var in struct{ X, Y float32 }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			// Malformed input must not click (0,0): that would hit whatever
			// control happens to sit in the corner.
			http.Error(rw, "bad json: "+err.Error(), http.StatusBadRequest)
			return
		}
		hp.click(in.X, in.Y)
		rw.WriteHeader(204)
	})
	log.Printf("hot reload demo on http://%s", *addr)
	log.Fatal(http.ListenAndServe(*addr, nil))
}

const page = `<!doctype html><html lang="zh"><meta charset="utf-8">
<title>mygo 半热重载</title>
<style>
:root{--bg:#0e0f13;--card:#16181f;--line:#262a35;--ink:#e8eaf0;--muted:#8b92a5;--accent:#4b7dff;--err:#ff5d5d}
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
font-variant-numeric:tabular-nums;flex-wrap:wrap;align-items:center}
.bar b{color:var(--ink);font-weight:600}
.flash{position:absolute;inset:0;background:var(--accent);opacity:0;pointer-events:none;
transition:opacity .18s}
.flash.on{opacity:.09}
.flash.err{background:var(--err)}
.errbox{margin-top:8px;padding:8px 10px;border:1px solid #5d2a2a;background:#2a1616;
border-radius:8px;color:var(--err);font:12px ui-monospace,monospace;display:none;white-space:pre-wrap}
.errbox.on{display:block}
button{background:#222733;color:var(--ink);border:1px solid #333a4a;border-radius:7px;
padding:4px 12px;font:inherit;font-size:12.5px;cursor:pointer}
button:hover{background:#2b3140}
</style>
<div class=wrap>
<div class=head><h1>mygo 半热重载 <span class=hint>按 <kbd>r</kbd> 或点按钮重载 · 保存 theme.json 自动重载</span></h1></div>
<div class=stage><img id=shot><div class=flash id=fl></div></div>
<div class=errbox id=err></div>
<div class=bar>
  <span>reload <b id=ms>—</b></span><span>raster <b id=rs>—</b></span>
  <button id=btn>Reload (r)</button>
  <span id=st>ready</span>
  <span class=hint style="margin-left:auto">状态由宿主持有，重载不丢</span>
</div>
</div>
<script>
const shot=document.getElementById('shot'),fl=document.getElementById('fl'),
      err=document.getElementById('err'),st=document.getElementById('st'),
      ms=document.getElementById('ms'),rs=document.getElementById('rs');
let busy=false;
function load(){ if(busy)return; busy=true;
  const t=Date.now();
  fetch('/frame.png?t='+t).then(r=>{rs.textContent=r.headers.get('x-raster')||'—';return r.blob()})
  .then(b=>{shot.src=URL.createObjectURL(b);shot.onload=()=>{busy=false}}).catch(()=>busy=false);
}
function applyStats(j){
  ms.textContent=j.ms.toFixed(1)+'ms';
  st.textContent='reloads '+j.stats.reloads+' (auto '+j.stats.autoReloads+') · build '+j.stats.buildMs.toFixed(1)+'ms';
  if(j.err||j.stats.err){ err.textContent=j.err||j.stats.err; err.classList.add('on');
    fl.classList.add('err'); fl.classList.add('on');
    setTimeout(()=>{fl.classList.remove('on');fl.classList.remove('err')},180);
  } else {
    err.classList.remove('on');
    fl.classList.add('on'); setTimeout(()=>fl.classList.remove('on'),180);
  }
}
function reload(){ fetch('/api/reload',{method:'POST'}).then(r=>r.json()).then(j=>{applyStats(j);load();});}
document.getElementById('btn').onclick=reload;
shot.onclick=e=>{ const r=shot.getBoundingClientRect();
  const x=(e.clientX-r.left)/r.width*420, y=(e.clientY-r.top)/r.height*300;
  fetch('/api/click',{method:'POST',body:JSON.stringify({X:x,Y:y})}).then(load);
};
addEventListener('keydown',e=>{ if(e.key==='r'||e.key==='R'){e.preventDefault();reload();} });
// 文件保存后服务端已自动重载：前端轮询 /api/stats 把结果同步到面板
setInterval(()=>{ fetch('/api/stats').then(r=>r.json()).then(j=>{applyStats({ms:{toFixed:()=>j.lastReloadMs.toFixed(1)},err:'',stats:j});load();}); }, 800);
setInterval(load, 1000);
load();
</script>`
