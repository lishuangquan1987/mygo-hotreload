// Package hostlib is the embeddable preview host for mygo native UI apps.
// Embed it in a generated wrapper inside the target project:
//
//	host.Serve(host.Options{View: myapp.AppView, Width: 900, Height: 620})
//
// It runs the view in a headless ui.Tester, streams PNG frames to a browser,
// maps browser input back to tester events, watches the theme file for hot
// rebuilds (state survives), and reports build errors pushed by the
// mygo-preview tool while it recompiles the project.
package hostlib

import (
	"bytes"
	"encoding/json"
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

// Options configures Serve.
type Options struct {
	// View is the app's view: a no-arg function reading package-level
	// signals (persistent state) and external data. It must be a pure
	// function of state — mygo runs it once per window.
	View func()
	// Width and Height are the window size in DIPs.
	Width, Height float32
	// Addr is the listen address; default 127.0.0.1:5180.
	Addr string
	// Title shows in the browser header; default "mygo preview".
	Title string
	// ThemeFile, when set, is watched: a change calls OnReload then
	// rebuilds the view tree without recompiling — signals survive.
	ThemeFile string
	// OnReload runs before every rebuild (manual, theme or pushed).
	// Re-read external data here; package-level signals need nothing.
	OnReload func()
}

// host renders and serves one view.
type host struct {
	mu          sync.Mutex
	tt          *ui.Tester
	w, h        float32
	opt         Options
	reloads     int
	autoReloads int
	lastReload  time.Duration
	buildMs     time.Duration
	buildErr    string
	themeMtime  time.Time
	themeText   string
	frames      int
}

// Serve blocks serving the preview UI until the process exits.
func Serve(o Options) error {
	if o.View == nil {
		return fmt.Errorf("hostlib: Options.View is required")
	}
	if o.Width <= 0 {
		o.Width = 900
	}
	if o.Height <= 0 {
		o.Height = 620
	}
	if o.Addr == "" {
		o.Addr = "127.0.0.1:5180"
	}
	if o.Title == "" {
		o.Title = "mygo preview"
	}
	hp := &host{w: o.Width, h: o.Height, opt: o}
	t0 := time.Now()
	hp.tt = ui.NewTester(o.View, o.Width, o.Height)
	hp.buildMs = time.Since(t0)
	if o.ThemeFile != "" {
		if b, err := os.ReadFile(o.ThemeFile); err == nil {
			hp.themeText = string(b)
			if fi, err := os.Stat(o.ThemeFile); err == nil {
				hp.themeMtime = fi.ModTime()
			}
		}
		go hp.watchTheme()
	}

	http.HandleFunc("/", func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		rw.Write([]byte(pageHTML(o.Title)))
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
	http.HandleFunc("/api/input", func(rw http.ResponseWriter, r *http.Request) {
		var in input
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(rw, err.Error(), 400)
			return
		}
		rw.Header().Set("Content-Type", "application/json")
		json.NewEncoder(rw).Encode(hp.input(in))
	})
	http.HandleFunc("/api/reload", func(rw http.ResponseWriter, r *http.Request) {
		d, errMsg := hp.reload()
		rw.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(rw, `{"ms":%.2f,"err":%q,"stats":%s}`,
			float64(d.Microseconds())/1000, errMsg, hp.statsJSON())
	})
	http.HandleFunc("/api/stats", func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "application/json")
		rw.Write([]byte(hp.statsJSON()))
	})
	// BuildBuildErr is pushed by the mygo-preview tool when a rebuild of
	// the surrounding project failed: the last good build keeps serving.
	http.HandleFunc("/api/builderr", func(rw http.ResponseWriter, r *http.Request) {
		var in struct{ Err string `json:"err"` }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(rw, err.Error(), 400)
			return
		}
		hp.mu.Lock()
		hp.buildErr = in.Err
		hp.mu.Unlock()
		rw.Header().Set("Content-Type", "application/json")
		rw.Write([]byte(`{"ok":true}`))
	})
	// Find reports an element's rect by label text, for tests and tools.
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
	log.Printf("mygo preview on http://%s (view %dx%d DIP)", o.Addr, int(o.Width), int(o.Height))
	return http.ListenAndServe(o.Addr, nil)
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

// reload re-reads external data (OnReload), rebuilds the view tree, keeps
// package-level signals: the semi-hot-reload path, no recompile.
func (hp *host) reload() (time.Duration, string) {
	hp.mu.Lock()
	defer hp.mu.Unlock()
	t0 := time.Now()
	if hp.opt.OnReload != nil {
		hp.opt.OnReload()
	}
	hp.tt.Close()
	hp.tt = ui.NewTester(hp.opt.View, hp.w, hp.h)
	hp.lastReload = time.Since(t0)
	hp.reloads++
	return hp.lastReload, ""
}

// watchTheme mtime-polls the theme file; real content changes trigger a
// no-recompile rebuild (state survives).
func (hp *host) watchTheme() {
	file := hp.opt.ThemeFile
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for range tick.C {
		fi, err := os.Stat(file)
		if err != nil {
			continue
		}
		mt := fi.ModTime()
		hp.mu.Lock()
		changed := !mt.Equal(hp.themeMtime)
		hp.mu.Unlock()
		if !changed {
			continue
		}
		b, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		hp.mu.Lock()
		same := string(b) == hp.themeText
		if !same {
			hp.themeText = string(b)
			hp.themeMtime = mt
		}
		hp.mu.Unlock()
		if same {
			continue
		}
		d, _ := hp.reload()
		hp.mu.Lock()
		hp.autoReloads++
		hp.mu.Unlock()
		log.Printf("theme %s changed: rebuilt in %.2fms", filepath.Base(file), float64(d.Microseconds())/1000)
	}
}

func (hp *host) statsJSON() string {
	hp.mu.Lock()
	defer hp.mu.Unlock()
	return fmt.Sprintf(
		`{"reloads":%d,"autoReloads":%d,"lastReloadMs":%.2f,"buildMs":%.2f,"frames":%d,"buildErr":%q}`,
		hp.reloads, hp.autoReloads,
		float64(hp.lastReload.Microseconds())/1000,
		float64(hp.buildMs.Microseconds())/1000,
		hp.frames, hp.buildErr)
}

// cursor maps the ui cursor shape to a CSS cursor.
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
	Mods []string `json:"mods"`
	Dark bool     `json:"dark"`
	W    float32  `json:"w"`
	H    float32  `json:"h"`
}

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
	" ": ui.KeySpace, "Spacebar": ui.KeySpace,
}

func modsOf(in input) ui.Modifiers {
	var m ui.Modifiers
	for _, mod := range in.Mods {
		switch mod {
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

func (hp *host) input(in input) map[string]any {
	var d time.Duration
	ignored := false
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
		km := modsOf(in)
		if !ok {
			if len(in.Key) == 1 && km&(ui.Ctrl|ui.Alt|ui.Super) != 0 {
				k = ui.Key(in.Key[0])
			} else if len(in.Key) == 1 {
				d = hp.do(func() { hp.tt.Type(in.Key) })
				break
			} else {
				ignored = true
				break
			}
		}
		d = hp.do(func() { hp.tt.KeyPress(km, k) })
	case "keyup":
		k, ok := namedKeys[in.Key]
		if !ok {
			ignored = true
			break
		}
		d = hp.do(func() { hp.tt.KeyRelease(modsOf(in), k) })
	case "dark":
		d = hp.do(func() { hp.tt.SetDark(in.Dark) })
	case "resize":
		d = hp.do(func() {
			hp.tt.Resize(in.W, in.H)
			hp.w, hp.h = in.W, in.H
		})
	case "scale":
		d = hp.do(func() { hp.tt.SetScale(in.DX) })
	default:
		return map[string]any{"error": "unknown kind " + in.Kind}
	}
	return map[string]any{"eventMs": float64(d.Microseconds()) / 1000, "ignored": ignored}
}
