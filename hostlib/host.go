// Package hostlib is the embeddable preview host for mygo native UI apps.
//
// It runs an app's root view inside a headless ui.Tester, rasterises frames on
// the CPU, streams them to a browser, and maps browser input back to tester
// events. No GPU, no window server, no app bundle: the same preview works on
// Windows, macOS and Linux, and inside a container.
//
// The host is API-generation agnostic. mygo v0.x views take a *ui.Context and
// mygo v1.x views take no argument; the Tester entry point and several input
// calls also differ. That difference is isolated in one driver file
// (driver.go), which the mygo-preview tool writes to match the target
// project's go.mod when it vendors this package. Options.View is therefore an
// `any` holding whichever signature the driver expects.
package hostlib

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Options configures Serve.
type Options struct {
	// View is the app's root view, a pure function of state (mygo runs it
	// once per window). Its type follows the project's mygo generation:
	//
	//	mygo v0.x: func(c *ui.Context)
	//	mygo v1.x: func()
	//
	// Pass a method value (app.View) or a no-arg builder; callers that
	// generate the adapter need not care which generation is in use.
	View any
	// Views, when set, registers named views the designer can switch between
	// at runtime (POST /api/view {"name":"…"}): the editor picks the view
	// under the cursor and the host swaps it in-process — no recompile, no
	// restart. Keys are stable identifiers ("pkg.Func"), values follow the
	// same rules as View (a method value or a no-arg builder).
	Views map[string]any
	// Width and Height are the window size in DIPs.
	Width, Height float32
	// Addr is the listen address; default 127.0.0.1:5180.
	Addr string
	// Title shows in the browser header; default "mygo preview".
	Title string
	// ThemeFile, when set, is watched: a change calls OnReload then rebuilds
	// the view tree without recompiling — signals survive.
	ThemeFile string
	// OnReload runs before every rebuild (manual, theme or pushed). Re-read
	// external data here; package-level signals need nothing.
	OnReload func()
	// Project names what is being previewed (usually the module or package
	// name). Other previews show it in their project switcher.
	Project string
	// App is the view's owner (the value the tool built before calling
	// Serve). When it implements StateSaver/StateLoader, its state survives a
	// recompile: the tool asks for a dump before replacing the process.
	App any
	// StateFile is where that dump is written and read.
	StateFile string
	// ControlURL is the tool's control endpoint. The page's "rebuild" asks the
	// tool to recompile; without it, only an in-place reload is possible.
	ControlURL string
	// RegistryDir, when set, is a directory every preview writes itself into:
	// the page lists those siblings so a running workspace can be switched
	// between without restarting anything.
	RegistryDir string
	// SessionFile, when set, receives a small JSON description of the running
	// host (URL, window size, pid). Editors and test harnesses use it to find
	// the preview when the port was chosen by the OS (-addr 127.0.0.1:0).
	SessionFile string
	// NavFile, when set, is the navigation memory: the host records every
	// successful label click, and on startup replays the log a previous host
	// left there, so the designer is back on the view they were editing
	// instead of the app's home page. Consumed once, like StateFile.
	NavFile string
	// Quiet silences the startup log line.
	Quiet bool
}

// tester is the subset of ui.Tester the host drives. Each mygo generation
// spells these calls differently, so driver.go implements this interface.
type tester interface {
	// Image rasterises the current frame at the host's scale.
	Image() *image.RGBA
	// Close releases the tester's window and element tree.
	Close()
	Click(x, y float32)
	Press(x, y float32, mods []string)
	Release(x, y float32)
	Move(x, y float32)
	Scroll(x, y, dx, dy float32)
	Type(text string)
	Compose(text string, caret int)
	// KeyDown reports whether the key name was recognised.
	KeyDown(mods []string, key string) bool
	KeyUp(key string) bool
	SetDark(dark bool)
	Resize(w, h float32)
	SetScale(scale float32)
	// Cursor is the CSS cursor name for the current pointer position.
	Cursor() string
	// Find returns the rect of the first element labelled text.
	Find(text string) (rect, bool)
	// ClickLabel clicks the element labelled text, choosing an instance that
	// is actually reachable on screen (not clipped, not covered).
	ClickLabel(text string) error
	// Texts lists the visible labels, for tests and page discovery.
	Texts() []string
	// TextInputActive reports whether a text field holds focus.
	TextInputActive() bool
	// Dirty reports whether the view asked for another frame (animation,
	// pending layout). Hosts use it to skip rasterising an idle UI.
	Dirty() bool
}

// rect is a widget rectangle in DIPs.
type rect struct{ X, Y, W, H float32 }

// host renders and serves one view.
// httpClient posts small control messages to the tool.
var httpClient = &http.Client{Timeout: 5 * time.Second}

type host struct {
	mu          sync.Mutex
	tt          tester
	w, h        float32
	scale       float32
	opt         Options
	reloads     int
	autoReloads int
	lastReload  time.Duration
	buildMs     time.Duration
	buildErr    string
	themeMtime  time.Time
	themeText   string
	frames      int
	started     time.Time
	// building is pushed by the tool while it recompiles: the page shows it so
	// a slow link does not look like a dead button.
	building bool
	// valueEpoch is the last /api/values epoch applied to this process.
	valueEpoch int64
	// dumpMu serialises state dumps: two concurrent /api/dump requests must
	// not write the same .tmp file and publish a half-written snapshot.
	dumpMu sync.Mutex
	// Event subscribers: each /api/events connection gets its own buffered
	// channel, so a notification reaches every open page (a single shared
	// channel would wake only one of them). eventMu is separate from mu
	// because notifyFrame is called while mu is held.
	eventMu   sync.Mutex
	listeners map[chan struct{}]struct{}

	// frameID counts distinct frames served; lastPix is the RGBA of the last
	// one, so an idle or unchanged UI costs a memcmp instead of a PNG encode.
	frameID int
	// dirty is set by every input and by reloads: a repaint can happen inside
	// the event that causes it, so "no frame pending" does not mean "nothing
	// changed on screen". It is what makes hover and drag feedback show up.
	dirty   bool
	lastPix []byte
	rows    []byte   // stride-compaction scratch
	navLog  []string // labels the host navigated by (see session.go)
	// pressLabel is the label under a pointer-down, used to remember a real
	// browser click for navigation replay (same log as /api/click).
	pressLabel string
	views      map[string]any // named views switchable at runtime (see Views)
	viewName   string         // the name of the currently served view, "" for View
	appW       float32        // the width the app itself asked for, recorded at startup:
	appH       float32        // returning to the app view restores it
	maxW       float32        // the fitting ceiling: a focused view never grows past
	maxH       float32        // the canvas the app originally asked for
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

	watchParent()
	stateRestored := restoreState(o)
	nav := popNavLog(o.NavFile)

	hp := &host{w: o.Width, h: o.Height, scale: 1, opt: o, started: time.Now(), appW: o.Width, appH: o.Height, maxW: o.Width, maxH: o.Height,
		listeners: map[chan struct{}]struct{}{}}
	hp.views = o.Views
	t0 := time.Now()
	tt, err := newTester(o.View, o.Width, o.Height)
	if err != nil {
		return err
	}
	hp.tt = tt
	hp.buildMs = time.Since(t0)
	// The named view comes first: it is exact (the designer's editor put the
	// cursor there). The label log is the best-effort path for views the app
	// shows through its own navigation; it only runs when no named view
	// claimed the frame, since the two would fight over the tester.
	if nav.View != "" {
		hp.restoreNamedView(nav.View)
	} else if len(nav.Labels) > 0 && !stateRestored {
		hp.mu.Lock()
		n := hp.replayNav(nav.Labels)
		hp.mu.Unlock()
		if n > 0 {
			log.Printf("back on the view you were editing: replayed %d click(s)", n)
		}
	}

	if o.ThemeFile != "" {
		if b, err := os.ReadFile(o.ThemeFile); err == nil {
			hp.themeText = string(b)
			if fi, err := os.Stat(o.ThemeFile); err == nil {
				hp.themeMtime = fi.ModTime()
			}
		}
		go hp.watchTheme()
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		rw.Write([]byte(pageHTML(o.Title)))
	})
	// /frame.png serves a PNG (tools, screenshots, the page walker).
	// /frame.raw serves the same frame as raw RGBA for the browser UI: no PNG
	// encoder in the interactive path, which is what keeps hover and drag
	// feedback close to a real window.
	mux.HandleFunc("/frame.png", func(rw http.ResponseWriter, r *http.Request) {
		data, raster, total, id, ok := hp.png(sinceOf(r))
		rw.Header().Set("Cache-Control", "no-store")
		rw.Header().Set("X-Cursor", hp.cursor())
		if !ok {
			rw.Header().Set("X-Frame", strconv.Itoa(id))
			rw.WriteHeader(http.StatusNoContent)
			return
		}
		rw.Header().Set("Content-Type", "image/png")
		rw.Header().Set("X-Frame", strconv.Itoa(id))
		rw.Header().Set("X-Raster-Ms", fmt.Sprintf("%.2f", float64(raster.Microseconds())/1000))
		rw.Header().Set("X-Encode-Ms", fmt.Sprintf("%.2f", float64(total.Microseconds())/1000))
		rw.Write(data)
	})
	mux.HandleFunc("/frame.raw", func(rw http.ResponseWriter, r *http.Request) {
		hp.mu.Lock()
		pix, w, h, id, ok := hp.rasterLocked(sinceOf(r))
		var buf []byte
		if ok {
			// The tester may rasterise again before this response is written,
			// and concurrent polls must not share one buffer: hand the
			// network its own copy, made under the lock.
			buf = append([]byte(nil), pix...)
		}
		hp.mu.Unlock()
		rw.Header().Set("Cache-Control", "no-store")
		rw.Header().Set("X-Cursor", hp.cursor())
		rw.Header().Set("X-Frame", strconv.Itoa(id))
		if !ok {
			rw.WriteHeader(http.StatusNoContent)
			return
		}
		rw.Header().Set("Content-Type", "application/octet-stream")
		rw.Header().Set("X-W", strconv.Itoa(w))
		rw.Header().Set("X-H", strconv.Itoa(h))
		rw.Write(buf)
	})
	// /api/events is a server-sent event stream: the page holds one open
	// request and fetches the next frame the moment the host says one may
	// exist, instead of waiting for its idle poll interval. Reload, a view
	// switch and theme changes all wake it; user input already triggers an
	// immediate frame fetch in the page's own pump.
	mux.HandleFunc("/api/events", func(rw http.ResponseWriter, r *http.Request) {
		_, ok := rw.(http.Flusher)
		if !ok {
			http.Error(rw, "streaming unsupported", http.StatusInternalServerError)
			return
		}
		rw.Header().Set("Content-Type", "text/event-stream")
		rw.Header().Set("Cache-Control", "no-store")
		rw.Header().Set("Connection", "keep-alive")
		events, unsubscribe := hp.subscribeFrames()
		defer unsubscribe()
		writeEvent := func(s string) bool {
			// Each write gets a fresh deadline. A client that stops reading
			// must not hold a goroutine/ticker forever (or block a broadcast).
			_ = http.NewResponseController(rw).SetWriteDeadline(time.Now().Add(5 * time.Second))
			if _, err := io.WriteString(rw, s); err != nil {
				return false
			}
			if err := http.NewResponseController(rw).Flush(); err != nil {
				return false
			}
			return true
		}
		// Tell the page to look right away when the stream opens (a new
		// host after a rebuild may already have a frame waiting).
		if !writeEvent("event: wake\ndata: {}\n\n") {
			return
		}
		keep := time.NewTicker(15 * time.Second)
		defer keep.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case <-events:
				if !writeEvent("event: frame\ndata: {}\n\n") {
					return
				}
			case <-keep.C:
				if !writeEvent(": keepalive\n\n") {
					return
				}
			}
		}
	})
	mux.HandleFunc("/api/input", func(rw http.ResponseWriter, r *http.Request) {
		if !requireWrite(rw, r, true) {
			return
		}
		var in input
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(rw, err.Error(), 400)
			return
		}
		rw.Header().Set("Content-Type", "application/json")
		json.NewEncoder(rw).Encode(hp.input(in))
	})
	// /api/click clicks the centre of the first element labelled text — how
	// tests and the page walker navigate without coordinate arithmetic.
	mux.HandleFunc("/api/click", func(rw http.ResponseWriter, r *http.Request) {
		// A navigation click mutates app state and the nav log, so it is a
		// POST+JSON endpoint like /api/input (a cross-site <img> GET can carry
		// no custom content type and is rejected).
		if !requireWrite(rw, r, true) {
			return
		}
		var body struct {
			Text string `json:"text"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(rw, "invalid JSON body", http.StatusBadRequest)
			return
		}
		text := body.Text
		if text == "" {
			http.Error(rw, "text is required", http.StatusBadRequest)
			return
		}
		x, y, ok := hp.clickText(text)
		if ok {
			// Navigations are remembered so the view being edited survives a
			// recompile (see session.go); the cap keeps the log bounded.
			hp.mu.Lock()
			hp.recordNavLocked(text)
			hp.mu.Unlock()
		}
		rw.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(rw, `{"ok":%t,"x":%.2f,"y":%.2f}`, ok, x, y)
	})
	// /api/navlog hands the tool the navigation log before a rebuild: the
	// tool stops this host, then replays the log against the new one.
	mux.HandleFunc("/api/navlog", func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "application/json")
		if r.Method == "POST" {
			if !requireWrite(rw, r, true) {
				return
			}
			// A replay request from the tool: the labels are in the body.
			var in struct {
				Labels []string `json:"labels"`
			}
			if json.NewDecoder(r.Body).Decode(&in) == nil {
				hp.mu.Lock()
				n := hp.replayNav(in.Labels)
				hp.mu.Unlock()
				fmt.Fprintf(rw, `{"ok":true,"applied":%d}`, n)
				return
			}
		}
		hp.mu.Lock()
		labels := append([]string(nil), hp.navLog...)
		hp.mu.Unlock()
		json.NewEncoder(rw).Encode(map[string]any{"labels": labels})
	})
	// /api/dump writes the app's state so the next build can pick it up.
	mux.HandleFunc("/api/dump", func(rw http.ResponseWriter, r *http.Request) {
		if !requireWrite(rw, r, true) {
			return
		}
		hp.dumpMu.Lock()
		defer hp.dumpMu.Unlock()
		rw.Header().Set("Content-Type", "application/json")
		saver, ok := o.App.(StateSaver)
		_, loaderOK := o.App.(StateLoader)
		if !ok || !loaderOK || o.StateFile == "" {
			fmt.Fprint(rw, `{"ok":false,"reason":"the app must implement SaveState and LoadState"}`)
			return
		}
		// SaveState reads the app's fields; serialize it with input/reload
		// callbacks so the dump is a coherent snapshot instead of a race.
		hp.mu.Lock()
		b, err := saver.SaveState()
		hp.mu.Unlock()
		if err != nil {
			fmt.Fprintf(rw, `{"ok":false,"reason":%q}`, err.Error())
			return
		}
		// tmp+rename, like writeSession: a rebuild may read the state file
		// while this dump is being written.
		tmp := o.StateFile + ".tmp"
		err = os.WriteFile(tmp, b, 0o644)
		if err == nil {
			err = os.Rename(tmp, o.StateFile)
		}
		if err != nil {
			os.Remove(tmp)
			fmt.Fprintf(rw, `{"ok":false,"reason":%q}`, err.Error())
			return
		}
		fmt.Fprintf(rw, `{"ok":true,"bytes":%d}`, len(b))
	})
	// /api/values replaces the runtime values of instrumented design-time
	// literals and rebuilds the view tree in place. The tool sends the full
	// table for the current source snapshot; unknown keys stay at their
	// compiled-in defaults. Epoch makes requests idempotent under retries and
	// rejects stale ones: only a strictly newer epoch is applied.
	mux.HandleFunc("/api/values", func(rw http.ResponseWriter, r *http.Request) {
		if !requireWrite(rw, r, true) {
			return
		}
		var in struct {
			Epoch  int64   `json:"epoch"`
			Values []Value `json:"values"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(rw, err.Error(), 400)
			return
		}
		hp.mu.Lock()
		if in.Epoch <= hp.valueEpoch {
			epoch := hp.valueEpoch
			hp.mu.Unlock()
			rw.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(rw, `{"ok":true,"stale":true,"epoch":%d}`, epoch)
			return
		}
		oldValues := values.Load()
		oldEpoch := hp.valueEpoch
		applyValues(in.Values)
		hp.valueEpoch = in.Epoch
		d, errMsg := hp.reloadLocked()
		if errMsg != "" {
			// The current tester is still the old one (reloadLocked keeps it on
			// failure), so restore the value table and epoch that match it.
			values.Store(oldValues)
			hp.valueEpoch = oldEpoch
		}
		hp.mu.Unlock()
		rw.Header().Set("Content-Type", "application/json")
		if errMsg != "" {
			fmt.Fprintf(rw, `{"ok":false,"reason":%q,"reloadMs":%.2f}`, errMsg, float64(d.Microseconds())/1000)
			return
		}
		fmt.Fprintf(rw, `{"ok":true,"epoch":%d,"count":%d,"reloadMs":%.2f}`, in.Epoch, len(in.Values), float64(d.Microseconds())/1000)
	})
	// /api/patchtext rewrites a changed string literal in this process and
	// repaints: the "changed one label" case needs no recompile at all.
	mux.HandleFunc("/api/patchtext", func(rw http.ResponseWriter, r *http.Request) {
		if !requireWrite(rw, r, true) {
			return
		}
		var in struct {
			Pairs []TextPatch `json:"pairs"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(rw, err.Error(), 400)
			return
		}
		hp.mu.Lock()
		n, err := patchTextInProcess(in.Pairs)
		hp.mu.Unlock()
		rw.Header().Set("Content-Type", "application/json")
		if err != nil {
			fmt.Fprintf(rw, `{"ok":false,"patched":%d,"reason":%q}`, n, err.Error())
			return
		}
		d, _ := hp.reload() // repaint the tree so the new text shows up
		fmt.Fprintf(rw, `{"ok":true,"patched":%d,"reloadMs":%.2f}`, n, float64(d.Microseconds())/1000)
	})
	// /api/rebuild asks the tool to recompile the project. The host cannot do
	// it itself: the view is compiled into this process.
	mux.HandleFunc("/api/rebuild", func(rw http.ResponseWriter, r *http.Request) {
		if !requireWrite(rw, r, false) {
			return
		}
		rw.Header().Set("Content-Type", "application/json")
		if o.ControlURL == "" {
			fmt.Fprint(rw, `{"ok":false,"reason":"no control channel (single-process preview)"}`)
			return
		}
		resp, err := httpClient.Post(strings.TrimSuffix(o.ControlURL, "/")+"/rebuild", "application/json", nil)
		if err != nil {
			fmt.Fprintf(rw, `{"ok":false,"reason":%q}`, err.Error())
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			fmt.Fprintf(rw, `{"ok":false,"reason":%q}`, fmt.Sprintf("the tool answered HTTP %d", resp.StatusCode))
			return
		}
		fmt.Fprint(rw, `{"ok":true}`)
	})
	// /api/buffer forwards an unsaved editor buffer to the tool, which may
	// speculatively prebuild it so the save is instant. The host itself never
	// compiles; without a control channel this is a quiet no-op.
	mux.HandleFunc("/api/buffer", func(rw http.ResponseWriter, r *http.Request) {
		if !requireWrite(rw, r, true) {
			return
		}
		rw.Header().Set("Content-Type", "application/json")
		if o.ControlURL == "" {
			fmt.Fprint(rw, `{"ok":false,"reason":"no control channel"}`)
			return
		}
		r.Body = http.MaxBytesReader(rw, r.Body, 4<<20)
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(rw, err.Error(), 413)
			return
		}
		resp, err := httpClient.Post(strings.TrimSuffix(o.ControlURL, "/")+"/buffer", "application/json", bytes.NewReader(body))
		if err != nil {
			fmt.Fprintf(rw, `{"ok":false,"reason":%q}`, err.Error())
			return
		}
		defer resp.Body.Close()
		reply, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		if resp.StatusCode != http.StatusOK {
			rw.WriteHeader(resp.StatusCode)
		}
		if len(reply) > 0 {
			_, _ = rw.Write(reply)
		} else if resp.StatusCode == http.StatusOK {
			fmt.Fprint(rw, `{"ok":true}`)
		}
	})
	// /api/building is pushed by the tool: true while it compiles.
	mux.HandleFunc("/api/building", func(rw http.ResponseWriter, r *http.Request) {
		if !requireWrite(rw, r, true) {
			return
		}
		var in struct {
			Building bool `json:"building"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		hp.mu.Lock()
		hp.building = in.Building
		hp.mu.Unlock()
		rw.Header().Set("Content-Type", "application/json")
		rw.Write([]byte(`{"ok":true}`))
	})
	// /api/ping is the cheapest possible liveness signal: the workspace list
	// probes every sibling preview with it.
	mux.HandleFunc("/api/ping", func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "application/json")
		rw.Write([]byte(`{"ok":true}`))
	})
	// /api/workspace lists the previews running on this machine, so the page
	// can offer a project switcher.
	mux.HandleFunc("/api/workspace", func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "application/json")
		rw.Header().Set("Cache-Control", "no-store")
		json.NewEncoder(rw).Encode(map[string]any{
			"entries": registryList(o.RegistryDir, os.Getpid()),
		})
	})
	mux.HandleFunc("/api/texts", func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "application/json")
		json.NewEncoder(rw).Encode(map[string]any{"texts": hp.texts()})
	})
	mux.HandleFunc("/api/reload", func(rw http.ResponseWriter, r *http.Request) {
		if !requireWrite(rw, r, false) {
			return
		}
		d, errMsg := hp.reload()
		rw.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(rw, `{"ms":%.2f,"err":%q,"stats":%s}`,
			float64(d.Microseconds())/1000, errMsg, hp.statsJSON())
	})
	// /api/view switches to a named view registered through Options.Views:
	// the editor resolves "cursor is inside func Basic" to a name, POSTs it,
	// and the host swaps the view tree in-process. Milliseconds, state in
	// package-level signals survives; the tester is rebuilt because the view
	// function changed.
	//
	// The reserved name "__app__" returns to the application's own root view
	// ("preview the whole app") — it is rendered at the app's requested size
	// and not fitted to content, because the app page is meant to fill.
	mux.HandleFunc("/api/view", func(rw http.ResponseWriter, r *http.Request) {
		if !requireWrite(rw, r, true) {
			return
		}
		var in struct {
			Name string `json:"name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Name == "" {
			http.Error(rw, `{"err":"expected {\"name\":\"…\"}"}`, 400)
			return
		}
		rw.Header().Set("Content-Type", "application/json")
		if in.Name == "__app__" {
			hp.mu.Lock()
			d, errMsg := hp.restoreAppView()
			if errMsg == "" {
				hp.viewName = ""
			}
			hp.mu.Unlock()
			fmt.Fprintf(rw, `{"ok":%t,"ms":%.2f,"err":%q}`, errMsg == "", float64(d.Microseconds())/1000, errMsg)
			return
		}
		hp.mu.Lock()
		v, ok := hp.views[in.Name]
		hp.mu.Unlock()
		if !ok {
			fmt.Fprintf(rw, `{"err":%q}`, "unknown view "+in.Name+" (is it registered in this build?)")
			return
		}
		hp.mu.Lock()
		d, errMsg := hp.switchView(v)
		if errMsg == "" {
			hp.viewName = in.Name
		}
		hp.mu.Unlock()
		fmt.Fprintf(rw, `{"ok":%t,"ms":%.2f,"err":%q}`, errMsg == "", float64(d.Microseconds())/1000, errMsg)
	})
	mux.HandleFunc("/api/stats", func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "application/json")
		rw.Write([]byte(hp.statsJSON()))
	})
	// /api/builderr is pushed by the mygo-preview tool when a rebuild of the
	// surrounding project failed: the last good build keeps serving.
	mux.HandleFunc("/api/builderr", func(rw http.ResponseWriter, r *http.Request) {
		if !requireWrite(rw, r, true) {
			return
		}
		var in struct {
			Err string `json:"err"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(rw, err.Error(), 400)
			return
		}
		hp.mu.Lock()
		hp.buildErr = in.Err
		hp.mu.Unlock()
		hp.notifyFrame()
		rw.Header().Set("Content-Type", "application/json")
		rw.Write([]byte(`{"ok":true}`))
	})
	mux.HandleFunc("/api/find", func(rw http.ResponseWriter, req *http.Request) {
		r, ok := hp.find(req.URL.Query().Get("text"))
		rw.Header().Set("Content-Type", "application/json")
		if !ok {
			rw.Write([]byte(`{"found":false}`))
			return
		}
		fmt.Fprintf(rw, `{"found":true,"x":%.2f,"y":%.2f,"w":%.2f,"h":%.2f}`, r.X, r.Y, r.W, r.H)
	})

	ln, err := net.Listen("tcp", o.Addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", o.Addr, err)
	}
	addr := servedAddr(ln.Addr().String())
	url := "http://" + addr + "/"
	entryPath := registryWrite(o.RegistryDir, Entry{
		Name:    o.Title,
		Project: o.Project,
		Path:    sessionProjectPath(o),
		URL:     url,
		PID:     os.Getpid(),
		Started: time.Now().Format(time.RFC3339),
	})
	if entryPath != "" {
		defer os.Remove(entryPath)
	}
	if o.SessionFile != "" {
		writeSession(o.SessionFile, session{
			URL: url, Addr: addr, Title: o.Title,
			Width: int(o.Width), Height: int(o.Height),
			PID: os.Getpid(), Manager: envInt("MYGO_PREVIEW_MANAGER"),
			Started: time.Now().Format(time.RFC3339),
		})
	}
	if !o.Quiet {
		// One line, stable shape: editors and scripts parse it.
		log.Printf("mygo preview on %s (view %dx%d DIP)", url, int(o.Width), int(o.Height))
	}
	return http.Serve(ln, mux)
}

// session is what SessionFile holds: enough for an editor to reach the
// preview without guessing a port, and to tell a stale file from a live one.
type session struct {
	URL    string `json:"url"`
	Addr   string `json:"addr"`
	Title  string `json:"title"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	PID    int    `json:"pid"`
	// Manager is the mygo-preview process that spawned this host: stopping it
	// is how a script or an editor tears the whole preview down.
	Manager int    `json:"manager,omitempty"`
	Started string `json:"started"`
}

// envInt reads a pid an editor or the tool passed down the environment.
func envInt(key string) int {
	n, _ := strconv.Atoi(os.Getenv(key))
	return n
}

func writeSession(path string, s session) {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return
	}
	_ = os.Rename(tmp, path)
}

// sessionProjectPath is what a registry entry keys on: the previewed project's
// root, taken from the directory the host was started in.
func sessionProjectPath(o Options) string {
	if o.SessionFile != "" {
		// <project>/.mygopreview/session.json
		return filepath.Dir(filepath.Dir(o.SessionFile))
	}
	if wd, err := os.Getwd(); err == nil {
		return wd
	}
	return ""
}

// servedAddr turns a listener address into something a browser can use: an
// unspecified host (":5180", "[::]:5180") becomes the loopback address.
func servedAddr(a string) string {
	host, port, err := net.SplitHostPort(a)
	if err != nil {
		return a
	}
	if host == "" || host == "::" || host == "0.0.0.0" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}

// sinceOf reads the client's frame id (?since=N): 0 asks for a frame
// unconditionally.
func sinceOf(r *http.Request) int {
	n, _ := strconv.Atoi(r.URL.Query().Get("since"))
	return n
}

// postOnly rejects requests that are not POSTs: the tool-push and
// state-changing endpoints accept POST only. (GET /api/navlog is a
// documented exception — the tool reads the log before a rebuild.)
func postOnly(rw http.ResponseWriter, r *http.Request) bool {
	if r.Method == http.MethodPost {
		return true
	}
	http.Error(rw, "POST only", http.StatusMethodNotAllowed)
	return false
}

// loopbackHost reports whether a Host/URL authority names this machine's
// loopback interface. Requiring it blocks DNS rebinding (where a hostile
// domain resolves to 127.0.0.1 and its Origin then matches Host).
func loopbackHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// sameOriginRequest rejects browser requests initiated by another site. A
// loopback listener is still reachable from every page the user visits, so
// "it listens on 127.0.0.1" is not an authentication boundary. Non-browser
// clients (curl, the extension's Node fetch, tests) send neither Origin nor
// Sec-Fetch-Site and remain accepted.
func sameOriginRequest(r *http.Request) bool {
	if !loopbackHost(r.Host) {
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || u.Host == "" || !strings.EqualFold(u.Host, r.Host) || !loopbackHost(u.Host) {
			return false
		}
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		return false
	}
	return true
}

// requireWrite guards every state-changing endpoint: POST only, same origin,
// and (for JSON endpoints) the JSON content type. The content-type check
// blocks a cross-origin text/plain form even where a browser omits Origin.
func requireWrite(rw http.ResponseWriter, r *http.Request, jsonBody bool) bool {
	if !postOnly(rw, r) {
		return false
	}
	if !sameOriginRequest(r) {
		http.Error(rw, "cross-origin request refused", http.StatusForbidden)
		return false
	}
	if jsonBody {
		if ct := strings.ToLower(r.Header.Get("Content-Type")); !strings.HasPrefix(ct, "application/json") {
			http.Error(rw, "Content-Type: application/json required", http.StatusUnsupportedMediaType)
			return false
		}
	}
	return true
}

func requireSameOrigin(rw http.ResponseWriter, r *http.Request) bool {
	if !sameOriginRequest(r) {
		http.Error(rw, "cross-origin request refused", http.StatusForbidden)
		return false
	}
	return true
}

// rasterLocked returns the current frame's pixels and id, and reports whether
// they differ from what the client already has. An idle UI costs a Dirty check
// and a memcmp, not a rasterise and a PNG encode.
func (hp *host) rasterLocked(since int) (pix []byte, w, h int, id int, ok bool) {
	// stale means the client does not hold the current frame: a fresh tab
	// (?since=0), a client that missed one, or a host that just restarted and
	// reset its counter (the client's id is then ahead of ours).
	stale := since == 0 || since != hp.frameID
	// Nothing happened at all: no input, no pending frame, and the client
	// already holds this frame.
	if hp.frameID > 0 && !stale && !hp.dirty && !hp.tt.Dirty() {
		return nil, 0, 0, hp.frameID, false
	}
	hp.dirty = false
	img := hp.tt.Image()
	b := img.Bounds()
	w, h = b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return nil, w, h, hp.frameID, false
	}
	if img.Stride == w*4 {
		pix = img.Pix[:w*h*4]
	} else {
		// Rows padded with a wider stride: compact them for the wire.
		hp.rows = hp.rows[:0]
		for y := 0; y < h; y++ {
			off := (y-b.Min.Y)*img.Stride + (0-b.Min.X)*4
			hp.rows = append(hp.rows, img.Pix[off:off+w*4]...)
		}
		pix = hp.rows
	}
	// The client holds the current frame and an input repainted nothing (a
	// move over a static area): do not ship the same pixels again.
	if hp.frameID > 0 && !stale && bytes.Equal(pix, hp.lastPix) {
		return nil, w, h, hp.frameID, false
	}
	if cap(hp.lastPix) < len(pix) {
		hp.lastPix = make([]byte, len(pix))
	} else {
		hp.lastPix = hp.lastPix[:len(pix)]
	}
	copy(hp.lastPix, pix)
	hp.frameID++
	return pix, w, h, hp.frameID, true
}

// png serves a frame as PNG: the tool-facing path (screenshots, the page
// walker, /frame.png in a browser tab).
func (hp *host) png(since int) (data []byte, raster time.Duration, total time.Duration, id int, ok bool) {
	hp.mu.Lock()
	defer hp.mu.Unlock()
	t0 := time.Now()
	pix, w, h, id, ok := hp.rasterLocked(since)
	if !ok {
		return nil, 0, 0, id, false
	}
	raster = time.Since(t0)
	img := &image.RGBA{Pix: pix, Stride: w * 4, Rect: image.Rect(0, 0, w, h)}
	var buf bytes.Buffer
	// BestSpeed keeps the frame pipeline interactive; the browser UI takes the
	// raw path, so this one is for tools and needs only to be correct.
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&buf, img); err != nil {
		log.Printf("encode: %v", err)
		return nil, raster, time.Since(t0), id, false
	}
	hp.frames++
	return buf.Bytes(), raster, time.Since(t0), id, true
}

// resetFrame forgets the cached frame so the next request always rebuilds it:
// after a resize, a scale change or a reload the pixels are a different size.
func (hp *host) resetFrame() {
	hp.frameID = 0
	hp.lastPix = hp.lastPix[:0]
	hp.dirty = true
}

func (hp *host) do(fn func()) time.Duration {
	hp.mu.Lock()
	defer hp.mu.Unlock()
	t0 := time.Now()
	fn()
	return time.Since(t0)
}

// reload re-reads external data (OnReload) and rebuilds the view tree,
// keeping package-level signals: the semi-hot-reload path, no recompile.
//
// A focused named view must survive the rebuild: the designer pressed "r" or
// the reload button while previewing a sample view, and landing on the whole
// app instead would look like the preview broke (the stats' view name and the
// frame would even disagree). Re-render the same view function and re-fit the
// window — the same treatment switchView gives it; the app view is the old
// behaviour. A view that no longer exists in the registry falls back to the
// whole app.
func (hp *host) reload() (time.Duration, string) {
	hp.mu.Lock()
	defer hp.mu.Unlock()
	return hp.reloadLocked()
}

// reloadLocked is reload with hp.mu already held. It exists so a value-table
// update can be committed and rolled back atomically around a rebuild.
func (hp *host) reloadLocked() (time.Duration, string) {
	t0 := time.Now()
	if hp.opt.OnReload != nil {
		hp.opt.OnReload()
	}
	var v any
	named := hp.viewName != ""
	if hp.viewName != "" {
		v = hp.views[hp.viewName]
	}
	// The old tester stays alive until the new one exists: on newTester
	// failure the last good build keeps serving (the same rule a failed
	// recompile follows). The old tester is closed last.
	old := hp.tt
	if v != nil {
		tt, err := newTester(v, hp.fitWidth(), hp.fitHeight())
		if err != nil {
			return time.Since(t0), err.Error()
		}
		tt.SetScale(hp.scale)
		hp.tt = tt
		old.Close()
		hp.fitToContent()
	} else {
		// The named view vanished from the registry: fall back to the whole
		// app at the app's own size instead of leaving a stale view name and
		// a tiny focused window behind.
		w, h := hp.w, hp.h
		if named {
			w, h = hp.appW, hp.appH
			if w <= 0 {
				w = 900
			}
			if h <= 0 {
				h = 620
			}
		}
		tt, err := newTester(hp.opt.View, w, h)
		if err != nil {
			return time.Since(t0), err.Error()
		}
		tt.SetScale(hp.scale)
		hp.tt = tt
		old.Close()
		if named {
			hp.viewName = ""
			hp.w, hp.h = w, h
		}
	}
	hp.resetFrame()
	hp.lastReload = time.Since(t0)
	hp.reloads++
	hp.notifyFrame()
	return hp.lastReload, ""
}

func (hp *host) subscribeFrames() (chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	hp.eventMu.Lock()
	if hp.listeners == nil {
		hp.listeners = map[chan struct{}]struct{}{}
	}
	hp.listeners[ch] = struct{}{}
	hp.eventMu.Unlock()
	return ch, func() {
		hp.eventMu.Lock()
		delete(hp.listeners, ch)
		hp.eventMu.Unlock()
	}
}

// notifyFrame wakes every connected event stream; safe with no listeners or
// with a listener that has not drained its previous wake yet.
func (hp *host) notifyFrame() {
	hp.eventMu.Lock()
	for ch := range hp.listeners {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	hp.eventMu.Unlock()
}

// switchView rebuilds the view tree around a different view function: the
// in-process "designer moved the cursor to another view" path. Package-level
// signals survive (nothing restarts); the tester must be rebuilt because the
// root function changed. The lock must be held by the caller.
//
// After the swap the window is fitted to the content: a sample view is a
// button, not a 1280×800 page, and showing it corner-pinned in a huge canvas
// reads as "broken". fitToContent rasterises, finds the bounding box of
// non-background pixels, and resizes down to it (twice, since layout can
// reflow at the new size).
func (hp *host) switchView(v any) (time.Duration, string) {
	t0 := time.Now()
	if hp.opt.OnReload != nil {
		hp.opt.OnReload()
	}
	// Close the old tester only after the new one exists: on failure the
	// previous view keeps serving (see reload).
	old := hp.tt
	// Measure the new view at the app's full canvas, not at the previous
	// view's fitted (often much smaller) window: a wrapped layout measured
	// inside a tiny window is clipped before fitToContent can grow it.
	tt, err := newTester(v, hp.fitWidth(), hp.fitHeight())
	if err != nil {
		return time.Since(t0), err.Error()
	}
	tt.SetScale(hp.scale)
	hp.tt = tt
	old.Close()
	hp.fitToContent()
	hp.resetFrame()
	hp.notifyFrame()
	return time.Since(t0), ""
}

// fitWidth/fitHeight are the canvas dimensions a view must be measured at:
// the app's originally requested size, falling back to the current size for
// hosts built directly in tests without Serve.
func (hp *host) fitWidth() float32 {
	if hp.maxW > 0 {
		return hp.maxW
	}
	if hp.w > 0 {
		return hp.w
	}
	return 900
}

func (hp *host) fitHeight() float32 {
	if hp.maxH > 0 {
		return hp.maxH
	}
	if hp.h > 0 {
		return hp.h
	}
	return 620
}

// fitToContent sizes the focused view's window to the content's natural
// bounding box, measured at the app's own (full) size — where nothing is
// clipped and the measurement is the truth.
//
// Why measure-at-full-size and then only GROW: shrinking the window reflows
// wrapped layouts (ui.Row.Wrap) into something taller, which the raster can
// only show clipped — the scan then saturates at the window size and reports
// "converged" while content is cut off below (the ColorVariant bug: a
// wrapped button matrix ended up 289x223 with its lower rows cut off).
// Growing never lies: a raster at size W shows every pixel up to W, so a
// measured box larger than the window means the content genuinely needs more
// room. The lock must be held by the caller. No top-margin games: mygo lays
// out from the top-left corner, so padding here would appear as dead space
// ABOVE the content — the centring is the page's job (body.focus).
func (hp *host) fitToContent() {
	const margin = 12
	const maxPasses = 5
	// Pass 1: the natural size, measured where nothing is clipped.
	bw, bh := hp.contentBox()
	if bw <= 0 || bh <= 0 {
		// Callers created the tester at fitWidth/fitHeight (the full app
		// size). Report that same size: the old small window size would map
		// every browser pointer event to the wrong coordinates on the
		// full-size frame.
		hp.w, hp.h = hp.fitWidth(), hp.fitHeight()
		return
	}
	w := min(bw+margin*2, hp.maxW)
	h := min(bh+margin*2, hp.maxH)
	hp.tt.Resize(w, h)
	hp.w, hp.h = w, h
	// Verification passes: only GROW. A reflow after the crop can push
	// content past the new edges (wrapped rows get taller); each pass either
	// confirms the content fits or widens the window to the measured box.
	for pass := 0; pass < maxPasses; pass++ {
		bw, bh = hp.contentBox()
		needW, needH := min(bw+margin*2, hp.maxW), min(bh+margin*2, hp.maxH)
		if needW <= hp.w && needH <= hp.h {
			return // the content fits inside the window: done
		}
		hp.tt.Resize(needW, needH)
		hp.w, hp.h = needW, needH
	}
}

// contentBox measures where the content lives, in DIPs: the union of the
// element tree's rects and the non-background pixel scan. Each witness is
// unreliable alone — Find hands back clipped 0x0 copies for some elements
// (their x/y is real, w/h is not), and the pixel scan misses low-contrast
// widgets — so the bounds are seeded from element positions, extended by
// positive rects, and unioned with the pixel scan. Find speaks DIPs but the
// raster is device pixels (hp.scale of a DIP), so the scan's bounds are
// divided by the scale before they join the mix. The lock must be held by
// the caller.
func (hp *host) contentBox() (float32, float32) {
	minX, minY := float32(1e9), float32(1e9)
	maxX, maxY := float32(-1e9), float32(-1e9)
	for _, t := range hp.tt.Texts() {
		r, ok := hp.tt.Find(t)
		if !ok {
			continue
		}
		// x/y is real even when the copy is clipped (w/h == 0); extend the
		// bounds by w/h only when positive.
		if r.X < minX {
			minX = r.X
		}
		if r.Y < minY {
			minY = r.Y
		}
		if r.W > 0 && r.X+r.W > maxX {
			maxX = r.X + r.W
		}
		if r.H > 0 && r.Y+r.H > maxY {
			maxY = r.Y + r.H
		}
	}
	// Pixel scan: anything that differs from the top-left background.
	img := hp.tt.Image()
	b := img.Bounds()
	if b.Dx() > 0 && b.Dy() > 0 {
		w, h := b.Dx(), b.Dy()
		bg := bgColorAt(img)
		s := hp.scale
		if s <= 0 {
			s = 1
		}
		for y := 0; y < h; y++ {
			row := img.Pix[y*img.Stride : y*img.Stride+w*4]
			for x := 0; x < w; x++ {
				if row[x*4] != bg[0] || row[x*4+1] != bg[1] || row[x*4+2] != bg[2] {
					px, py := float32(x)/s, float32(y)/s
					if px < minX {
						minX = px
					}
					if px > maxX {
						maxX = px
					}
					if py < minY {
						minY = py
					}
					if py > maxY {
						maxY = py
					}
				}
			}
		}
	}
	if maxX < 0 || minX > maxX || minY > maxY {
		return 0, 0
	}
	return maxX - minX, maxY - minY
}

// restoreAppView returns to the application's own root view at the size the
// app asked for: the "preview the whole program" path. The lock must be held
// by the caller.
func (hp *host) restoreAppView() (time.Duration, string) {
	t0 := time.Now()
	if hp.opt.OnReload != nil {
		hp.opt.OnReload()
	}
	old := hp.tt
	tt, err := newTester(hp.opt.View, hp.appW, hp.appH)
	if err != nil {
		return time.Since(t0), err.Error()
	}
	tt.SetScale(hp.scale)
	hp.tt = tt
	old.Close()
	hp.w, hp.h = hp.appW, hp.appH
	hp.resetFrame()
	hp.notifyFrame()
	return time.Since(t0), ""
}

// bgColorAt reads the top-left pixel: sample views fill their background with
// the theme's page colour, so a pixel that differs marks real content.
func bgColorAt(img *image.RGBA) [3]byte {
	return [3]byte{img.Pix[0], img.Pix[1], img.Pix[2]}
}

// watchTheme polls the theme file; real content changes trigger a
// no-recompile rebuild (state survives).
//
// The decision is made on CONTENT, not on modification time: an in-place
// overwrite of the same length can leave LastWriteTime where it was on NTFS
// (the metadata update is deferred) — `{gap:12}` → `{gap:16}` is exactly such
// an edit, and a clock-based check never sees it. mtime only decides whether
// it is worth reading the file this tick; every 50 ticks the file is read
// anyway, as a floor for filesystems that lie about mtime in both directions.
func (hp *host) watchTheme() {
	file := hp.opt.ThemeFile
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	ticks := 0
	for range tick.C {
		ticks++
		fi, err := os.Stat(file)
		if err != nil {
			continue
		}
		mt := fi.ModTime()
		hp.mu.Lock()
		read := themeWorthReading(mt, hp.themeMtime, ticks)
		hp.mu.Unlock()
		if !read {
			continue
		}
		b, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		hp.mu.Lock()
		same := string(b) == hp.themeText
		// The mtime is recorded even when the content is unchanged: it is the
		// hint for the next tick's decision, and a same-content read that
		// leaves it stale would re-read the file 10 times a second forever.
		hp.themeMtime = mt
		if !same {
			hp.themeText = string(b)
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

// themeWorthReading decides one watcher tick: read the file when its
// modification time moved (the hint — NTFS can leave it on a same-length
// overwrite) or every 50th tick (the floor for filesystems that lie about
// mtime in both directions).
func themeWorthReading(mt, recorded time.Time, ticks int) bool {
	return !mt.Equal(recorded) || ticks%50 == 0
}
func (hp *host) statsJSON() string {
	hp.mu.Lock()
	defer hp.mu.Unlock()
	return fmt.Sprintf(
		`{"reloads":%d,"autoReloads":%d,"lastReloadMs":%.2f,"buildMs":%.2f,"frames":%d,"buildErr":%q,"textInput":%t,"ime":%t,"uptime":%.1f,`+
			`"w":%g,"h":%g,"scale":%g,"frame":%d,"project":%q,"building":%t,"view":%q,"appW":%g,"appH":%g}`,
		hp.reloads, hp.autoReloads,
		float64(hp.lastReload.Microseconds())/1000,
		float64(hp.buildMs.Microseconds())/1000,
		hp.frames, hp.buildErr, hp.tt.TextInputActive(), hp.inputMethodAllowed(),
		time.Since(hp.started).Seconds(),
		hp.w, hp.h, hp.scale, hp.frameID, hp.opt.Project, hp.building, hp.viewName, hp.appW, hp.appH)
}

func (hp *host) cursor() string { return hp.doString(hp.tt.Cursor) }

func (hp *host) doString(fn func() string) string {
	hp.mu.Lock()
	defer hp.mu.Unlock()
	return fn()
}

func (hp *host) texts() []string {
	hp.mu.Lock()
	defer hp.mu.Unlock()
	return hp.tt.Texts()
}

// inputMethodAllowed mirrors the driver's NoInputMethod state when present;
// older testers without the optional method keep the old IME behavior.
func (hp *host) inputMethodAllowed() bool {
	if t, ok := hp.tt.(interface{ InputMethodAllowed() bool }); ok {
		return t.InputMethodAllowed()
	}
	return true
}

// labelAtLocked finds the smallest labelled element containing the pointer.
// The lock must be held by the caller. Zero-sized/clipped Find copies are
// ignored; the smallest match is the control's own label, not a container.
func (hp *host) labelAtLocked(x, y float32) string {
	// The v1 driver can answer from one accessibility snapshot; fall back to
	// Find-per-label only for testers without that optional fast path.
	if fast, ok := hp.tt.(interface {
		LabelAt(x, y float32) string
	}); ok {
		return fast.LabelAt(x, y)
	}
	best, bestArea := "", float32(0)
	for _, t := range hp.tt.Texts() {
		r, ok := hp.tt.Find(t)
		if !ok || r.W <= 0 || r.H <= 0 {
			continue
		}
		if x < r.X || x > r.X+r.W || y < r.Y || y > r.Y+r.H {
			continue
		}
		area := r.W * r.H
		if best == "" || area < bestArea {
			best, bestArea = t, area
		}
	}
	return best
}

func (hp *host) recordNavLocked(label string) {
	if label == "" {
		return
	}
	hp.navLog = append(hp.navLog, label)
	if len(hp.navLog) > navLogCap {
		hp.navLog = hp.navLog[len(hp.navLog)-navLogCap:]
	}
}

func (hp *host) find(text string) (rect, bool) {
	hp.mu.Lock()
	defer hp.mu.Unlock()
	return hp.tt.Find(text)
}

// clickText clicks the element labelled text, searching the scrollable lists
// on screen for it. Long sidebars only expose the rows inside their viewport,
// so each candidate column is rewound to its top and then scanned one row at
// a time; the click happens as soon as the target becomes reachable. The
// result is where the click landed: the centre of the element the driver
// picked, in the window's DIPs (0,0 when ClickLabel does not hand one back).
//
// This is the coordinate-free navigation hook used by tests and by the page
// walker: "click the row called Table" instead of "click (142, 220)".
func (hp *host) clickText(text string) (x, y float32, ok bool) {
	hp.mu.Lock()
	defer hp.mu.Unlock()
	return hp.clickTextLocked(text)
}

// clickTextLocked is clickText for a caller that already holds the lock
// (the navigation replay: re-locking here would deadlock a non-reentrant
// mutex). Tester exposes no reliable rectangle for the target ClickLabel picks;
// x/y are therefore reserved as 0,0 and callers must use ok.
func (hp *host) clickTextLocked(text string) (x, y float32, ok bool) {
	// ClickLabel picks a reachable instance: clipped copies of a row are
	// listed first and have empty rects, so Find would hand back a dead one.
	if err := hp.tt.ClickLabel(text); err == nil {
		return 0, 0, true
	}
	for _, p := range hp.probePoints() {
		hp.tt.Scroll(p.X, p.Y, 0, -1e6) // rewind to the top
		step := hp.scrollStep(p)
		for i := 0; i < 240; i++ {
			if err := hp.tt.ClickLabel(text); err == nil {
				return 0, 0, true
			}
			hp.tt.Scroll(p.X, p.Y, 0, step)
		}
	}
	return 0, 0, false
}

// probePoints are the scroll anchors tried when a label is out of view.
func (hp *host) probePoints() []struct{ X, Y float32 } {
	return []struct{ X, Y float32 }{
		{hp.w * 0.08, hp.h * 0.5}, // a wide sidebar
		{hp.w * 0.5, hp.h * 0.5},  // the content column
		{hp.w * 0.92, hp.h * 0.5}, // a right-hand panel
	}
}

// scrollStep calibrates the wheel: mygo measures wheel deltas in units that
// are not always pixels, so one unit is measured against a visible label and
// then scaled down to roughly one list row.
func (hp *host) scrollStep(p struct{ X, Y float32 }) float32 {
	const row = 24 // pixels to move per step: about one compact row
	fallback := float32(row)
	ref, refY := "", float32(0)
	for _, t := range hp.tt.Texts() {
		if r, ok := hp.tt.Find(t); ok && r.W > 4 && r.H > 4 && r.Y > hp.h*0.25 && r.Y < hp.h*0.75 {
			ref, refY = t, r.Y
			break
		}
	}
	if ref == "" {
		return fallback
	}
	hp.tt.Scroll(p.X, p.Y, 0, 1)
	r, ok := hp.tt.Find(ref)
	if !ok {
		return fallback
	}
	perUnit := refY - r.Y // pixels moved up by one wheel unit
	if perUnit <= 0.01 {
		return fallback
	}
	step := row / perUnit
	if step < 0.05 {
		step = 0.05
	}
	if step > 240 {
		step = 240
	}
	return step
}

type input struct {
	Kind  string   `json:"kind"`
	X     float32  `json:"x"`
	Y     float32  `json:"y"`
	DX    float32  `json:"dx"`
	DY    float32  `json:"dy"`
	Text  string   `json:"text"`
	Caret int      `json:"caret"`
	Key   string   `json:"key"`
	Mods  []string `json:"mods"`
	Dark  bool     `json:"dark"`
	W     float32  `json:"w"`
	H     float32  `json:"h"`
	// Cap marks a device-preset resize: while a focused view is up, the
	// preset re-fits the view inside the new width. A drag-resize (Cap unset)
	// is an explicit size and must stick.
	Cap bool `json:"cap"`
}

func (hp *host) input(in input) map[string]any {
	var d time.Duration
	ignored := false
	if in.Kind == "reloadOrType" {
		// The page cannot know synchronously whether a canvas text field holds
		// focus (that state lives here, behind the same lock as earlier input).
		// Decide the r shortcut in one serialized step instead of a stale JS
		// cache: focused -> type the letter, otherwise ask the page to reload.
		t0 := time.Now()
		hp.mu.Lock()
		if hp.tt.TextInputActive() {
			hp.tt.Type(in.Text)
			hp.dirty = true
			d = time.Since(t0)
			hp.mu.Unlock()
			return map[string]any{"eventMs": float64(d.Microseconds()) / 1000, "textInput": true, "ime": hp.inputMethodAllowed()}
		}
		hp.mu.Unlock()
		return map[string]any{"reload": true}
	}
	switch in.Kind {
	case "click":
		d = hp.do(func() { hp.tt.Click(in.X, in.Y) })
	case "pressedown":
		d = hp.do(func() {
			hp.pressLabel = hp.labelAtLocked(in.X, in.Y)
			hp.tt.Press(in.X, in.Y, in.Mods)
		})
	case "pressup":
		d = hp.do(func() {
			label := hp.pressLabel
			hp.pressLabel = ""
			// A release over the same label completes the click: remember it
			// so a real browser navigation survives the next rebuild.
			_, saver := hp.opt.App.(StateSaver)
			_, loader := hp.opt.App.(StateLoader)
			if label != "" && !(saver && loader) && hp.labelAtLocked(in.X, in.Y) == label {
				hp.recordNavLocked(label)
			}
			hp.tt.Release(in.X, in.Y)
		})
	case "move":
		d = hp.do(func() { hp.tt.Move(in.X, in.Y) })
	case "scroll":
		d = hp.do(func() { hp.tt.Scroll(in.X, in.Y, in.DX, in.DY) })
	case "type":
		d = hp.do(func() { hp.tt.Type(in.Text) })
	case "compose":
		d = hp.do(func() { hp.tt.Compose(in.Text, in.Caret) })
	case "keydown":
		d = hp.do(func() { ignored = !hp.tt.KeyDown(in.Mods, in.Key) })
	case "keyup":
		d = hp.do(func() { ignored = !hp.tt.KeyUp(in.Key) })
	case "dark":
		d = hp.do(func() { hp.tt.SetDark(in.Dark) })
	case "resize":
		d = hp.do(func() {
			hp.tt.Resize(in.W, in.H)
			hp.w, hp.h = in.W, in.H
			// A device preset (e.g. phone) while a focused view is up is the
			// designer asking "what does this look like at this width" — the
			// preset re-fits the view inside the new width. A drag-resize is
			// an explicit size: it must STICK (re-fitting would snap the
			// window back and undo the drag), so the grip sets Cap=false.
			if hp.viewName != "" && in.Cap {
				hp.fitToContent()
			}
			hp.resetFrame()
		})
	case "scale":
		d = hp.do(func() {
			hp.tt.SetScale(in.DX)
			hp.scale = in.DX
			hp.resetFrame()
		})
	default:
		return map[string]any{"error": "unknown kind " + in.Kind}
	}
	hp.mu.Lock()
	hp.dirty = true
	textInput := hp.tt.TextInputActive()
	ime := hp.inputMethodAllowed()
	hp.mu.Unlock()
	return map[string]any{"eventMs": float64(d.Microseconds()) / 1000, "ignored": ignored, "textInput": textInput, "ime": ime}
}
