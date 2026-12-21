package main

// The supervisor: one process owns the browser-facing port for the whole
// session and proxies to a swappable renderer process. This is the piece that
// makes the preview feel like gopls rather than like `mygo dev`:
//
//	before: save -> build -> kill -> start -> browser reconnects (blank gap)
//	now:    save -> warm build in the background (old frame keeps serving)
//	        r    -> start new renderer on a random port -> wait until it
//	                answers -> repoint the proxy -> kill the old one
//
// The browser connection terminates here, so it never drops: no white flash,
// no lost scroll position, and build errors arrive as an event instead of
// being discovered by a poll a second later.

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

type backend struct {
	addr string
	cmd  *exec.Cmd
	gen  int
	once sync.Once
}

func (b *backend) stop() {
	if b == nil || b.cmd == nil || b.cmd.Process == nil {
		return
	}
	b.once.Do(func() {
		_ = b.cmd.Process.Kill()
		_, _ = b.cmd.Process.Wait()
	})
}

type server struct {
	cfg *config

	mu sync.Mutex
	// lifeMu serialises apply() and shutdown(): shutdown must not os.Exit
	// while a renderer is being spawned, and a post-quit apply must not start
	// another one. Lock order is lifeMu -> mu.
	lifeMu     sync.Mutex
	quitting   bool
	cur        *backend
	starting   *backend // the renderer currently being started by apply()
	state      string   // boot | building | ready | applying | failed | idle
	errText    string
	gen        int
	applied    int
	auto       bool
	building   bool
	applying   bool
	dirty      bool
	applyAfter bool
	pendingExe string
	pendingGen int
	buildMs    time.Duration
	swapMs     time.Duration
	themeMs    time.Duration
	subs       map[chan []byte]struct{}

	themePath string
	w         *watcher
	http      *http.Server

	views    []string // every view found in the package
	curView  string   // the one on screen
	viewFile string   // renderer reads this on every rebuild
}

func newServer(cfg *config, views []string) *server {
	theme := ""
	if cfg.theme != "" {
		p := cfg.theme
		if !filepath.IsAbs(p) {
			p = filepath.Join(cfg.dir, p)
		}
		theme = filepath.Clean(p)
	}
	return &server{
		cfg: cfg, state: "boot", auto: cfg.auto, subs: map[chan []byte]struct{}{},
		themePath: theme, views: views, curView: cfg.view,
		viewFile: filepath.Join(cfg.dir, ".mygopreview", ".live", "view"),
	}
}

// Run serves until the process is killed. The HTTP listener comes up first so
// the browser can open immediately and watch the first build over SSE.
func (s *server) Run() error {
	ln, err := net.Listen("tcp", s.cfg.addr)
	if err != nil {
		return fmt.Errorf("listen %s: %v", s.cfg.addr, err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handlePage)
	mux.HandleFunc("/api/events", s.handleEvents)
	mux.HandleFunc("/api/apply", s.handleApply)
	mux.HandleFunc("/api/auto", s.handleAuto)
	mux.HandleFunc("/api/view", s.handleView)
	mux.HandleFunc("/api/quit", s.handleQuit)
	mux.HandleFunc("/frame.png", s.handleProxy)
	mux.HandleFunc("/api/input", s.handleProxy)
	mux.HandleFunc("/api/stats", s.handleProxy)
	mux.HandleFunc("/api/reload", s.handleProxy)
	mux.HandleFunc("/api/find", s.handleProxy)
	mux.HandleFunc("/api/builderr", s.handleProxy)

	s.http = &http.Server{Handler: mux}
	url := "http://" + s.cfg.addr
	fmt.Printf("\n  preview  %s\n  watching %s\n\n  press r to apply a build, q to quit\n\n", url, s.cfg.dir)

	go func() {
		if err := s.http.Serve(ln); err != nil && err != http.ErrServerClosed {
			log.Printf("http: %v", err)
		}
	}()
	go s.watch()
	go s.keyboard()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sig
		s.shutdown()
	}()

	if s.cfg.open {
		go openBrowser(url)
	}
	s.bootstrap()
	select {}
}

// bootstrap builds and starts the first renderer without blocking the server.
func (s *server) bootstrap() {
	s.mu.Lock()
	s.dirty = true
	s.mu.Unlock()
	s.kick()
}

func (s *server) watch() {
	w, err := newWatcher(s.cfg.dir, s.themePath)
	if err != nil {
		log.Printf("watch: %v (falling back to no auto-rebuild)", err)
		return
	}
	w.onGo = s.onSourceChange
	w.onTheme = s.onThemeChange
	s.mu.Lock()
	s.w = w
	s.mu.Unlock()
}

// kick starts a build run if none is in flight.
func (s *server) kick() {
	s.mu.Lock()
	if s.building {
		s.mu.Unlock()
		return
	}
	s.building = true
	s.dirty = false // this build already covers everything on disk
	s.gen++
	gen := s.gen
	s.mu.Unlock()
	go s.runBuilds(gen)
}

func (s *server) onSourceChange() {
	s.mu.Lock()
	s.dirty = true
	s.mu.Unlock()
	s.kick()
}

// runBuilds compiles until nothing changed while it was compiling. Only the
// newest build is kept as pending; the old renderer keeps serving throughout.
func (s *server) runBuilds(gen int) {
	for {
		s.setState("building", "")
		t0 := time.Now()
		exe, out, err := s.compile(gen)
		d := time.Since(t0)

		s.mu.Lock()
		s.buildMs = d
		if err != nil {
			s.building = false
			// dirty stays as it is: an edit that landed during the failing
			// build must not be swallowed, or the fix for the error would
			// sit uncompiled until yet another save.
			s.errText = tidyGoError(out, s.cfg.dir)
			msg := s.errText
			stillDirty := s.dirty
			s.mu.Unlock()
			s.setState("failed", msg)
			log.Printf("build failed in %v (last good renderer still serving)", d.Round(time.Millisecond))
			if stillDirty {
				// Edits arrived during the failing build: start a fresh build
				// instead of leaving dirty set with nothing in flight.
				go s.kick()
			}
			return
		}
		s.errText = ""
		if s.dirty {
			// a newer edit landed while compiling: throw this one away
			s.dirty = false
			s.gen++
			gen = s.gen
			s.mu.Unlock()
			removeQuiet(exe)
			continue
		}
		s.building = false
		s.pendingExe, s.pendingGen = exe, gen
		// the first successful build always comes up by itself; after that
		// only -auto or a press of r moves the visible renderer
		apply := s.auto || s.applyAfter || s.cur == nil
		s.applyAfter = false
		s.mu.Unlock()

		log.Printf("build %d ok in %v -> ready", gen, d.Round(time.Millisecond))
		s.setState("ready", "")
		if apply {
			s.apply()
		}
		return
	}
}

func (s *server) compile(gen int) (string, string, error) {
	dir := filepath.Join(s.cfg.dir, ".mygopreview", ".live")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", "", err
	}
	exe := filepath.Join(dir, fmt.Sprintf("app-%d%s", gen, exeName()))
	// -modfile: the wrapper builds against the private modfile (the project's
	// go.mod plus the vendored hostlib), so the project's own go.mod is never
	// edited and no go mod tidy runs. -mod=mod lets the build resolve the
	// replaced hostlib and record go.sum entries into the private sum file
	// (live.sum) instead of failing on missing entries; the project's own
	// go.mod/go.sum stay untouched.
	cmd := exec.Command("go", "build", "-mod=mod", "-trimpath", "-buildvcs=false",
		"-modfile="+filepath.Join(s.cfg.dir, ".mygopreview", "live.mod"),
		"-ldflags", "-s -w", "-o", exe, "./.mygopreview")
	cmd.Dir = s.cfg.dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", string(out), err
	}
	return exe, "", nil
}

// apply swaps the renderer. The new process is started on a free port and
// must answer before the proxy is repointed, so the gap is invisible: at no
// point is there no backend.
func (s *server) apply() {
	s.lifeMu.Lock()
	defer s.lifeMu.Unlock()
	s.mu.Lock()
	if s.quitting {
		s.mu.Unlock()
		return
	}
	if s.applying {
		s.mu.Unlock()
		return
	}
	if s.pendingExe == "" {
		waiting := s.building
		if waiting {
			s.applyAfter = true
		}
		empty := s.cur == nil
		s.mu.Unlock()
		if empty && !waiting {
			s.onSourceChange()
		}
		return
	}
	exe, gen := s.pendingExe, s.pendingGen
	s.pendingExe = ""
	s.applying = true
	s.mu.Unlock()

	s.setState("applying", "")
	t0 := time.Now()
	// startBackend registers the backend under s.mu as soon as the process
	// starts, so a quit that arrives mid-start can stop it (shutdown stops
	// s.starting); apply clears the registration afterwards.
	nb, err := s.startBackend(exe, gen, func(b *backend) {
		s.mu.Lock()
		s.starting = b
		s.mu.Unlock()
	})
	s.mu.Lock()
	s.starting = nil
	s.mu.Unlock()
	if err != nil {
		// keep the build pending: the next r retries the same binary
		// instead of forcing another compile
		s.mu.Lock()
		s.applying = false
		s.pendingExe, s.pendingGen = exe, gen
		s.mu.Unlock()
		s.setState("failed", "start renderer: "+err.Error())
		return
	}
	s.mu.Lock()
	old := s.cur
	s.cur = nb
	s.applying = false
	s.swapMs = time.Since(t0)
	s.applied = gen
	ms := float64(s.swapMs.Microseconds()) / 1000
	s.mu.Unlock()

	// Old renderer is still alive until now: zero-downtime handover.
	old.stop()
	s.cleanup(gen)
	log.Printf("applied %d in %.0fms", gen, ms)
	s.setState("idle", "")
	s.broadcast(map[string]any{"t": "swap", "gen": gen, "ms": ms})
}

// register is called with the backend as soon as its process has started, so
// a shutdown racing a start can still stop the freshly spawned renderer.
func (s *server) startBackend(exe string, gen int, register func(*backend)) (*backend, error) {
	port, err := freePort()
	if err != nil {
		return nil, err
	}
	addr := fmt.Sprintf("127.0.0.1:%d", port)

	logf, _ := os.OpenFile(filepath.Join(filepath.Dir(exe), "renderer.log"),
		os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if logf != nil {
		fmt.Fprintf(logf, "--- gen %d %s ---\n", gen, time.Now().Format(time.RFC3339))
	}
	// logf is closed on every path out of here: a leaked handle keeps the file
	// locked on Windows and grows the process's open-file count.

	s.writeView()
	s.mu.Lock()
	view := s.curView
	s.mu.Unlock()

	cmd := exec.Command(exe)
	cmd.Dir = s.cfg.dir
	cmd.Env = append(os.Environ(),
		"GOLIVE_ADDR="+addr,
		"GOLIVE_VIEW="+view,
		"GOLIVE_VIEWFILE="+s.viewFile,
	)
	if logf != nil {
		cmd.Stdout = logf
		cmd.Stderr = logf
	}
	// fail kills a started renderer (if any) and closes the log on the way out.
	fail := func(err error) (*backend, error) {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		if logf != nil {
			logf.Close()
		}
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return fail(err)
	}
	if register != nil {
		register(&backend{addr: addr, cmd: cmd, gen: gen})
	}
	if err := waitReady(addr, 4*time.Second); err != nil {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
		return fail(err)
	}
	// A fresh process starts from the view's package-level defaults: the
	// reload hook has not run yet, so external data (theme.json, content
	// files) would be stale. Ask the renderer to re-read it once before the
	// proxy points here — one extra rebuild, ~5ms, and the first frame the
	// user sees already matches the files on disk.
	s.reloadTheme(addr)
	if logf != nil {
		logf.Close()
	}
	return &backend{addr: addr, cmd: cmd, gen: gen}, nil
}

// reloadTheme triggers the renderer's in-place rebuild (OnReload + new tree).
func (s *server) reloadTheme(addr string) {
	if s.themePath == "" {
		return
	}
	if fi, err := os.Stat(s.themePath); err != nil || fi.IsDir() {
		return
	}
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Post("http://"+addr+"/api/reload", "application/json", nil)
	if err == nil {
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
}

func waitReady(addr string, timeout time.Duration) error {
	client := &http.Client{Timeout: 300 * time.Millisecond}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		resp, err := client.Get("http://" + addr + "/api/stats")
		if err == nil {
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode == 200 {
				return nil
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	return fmt.Errorf("renderer did not answer on %s within %v", addr, timeout)
}

func freePort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}

// cleanup deletes renderer binaries that are neither current nor pending.
func (s *server) cleanup(gen int) {
	dir := filepath.Join(s.cfg.dir, ".mygopreview", ".live")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, "app-") || !strings.HasSuffix(name, exeName()) {
			continue
		}
		var g int
		if _, err := fmt.Sscanf(name, "app-%d"+exeName(), &g); err != nil {
			continue
		}
		s.mu.Lock()
		pending := s.pendingGen
		s.mu.Unlock()
		if g == gen || g == pending {
			continue
		}
		removeQuiet(filepath.Join(dir, name))
	}
}

// reloadRenderer asks the running renderer to rebuild its view tree in
// place: OnReload runs again (theme file, selected view), then a new tester is
// built. No compile, no process — package-level signals survive.
func (s *server) reloadRenderer() (float64, string, error) {
	b := s.current()
	if b == nil {
		return 0, "", fmt.Errorf("no renderer yet")
	}
	t0 := time.Now()
	resp, err := http.Post("http://"+b.addr+"/api/reload", "application/json", nil)
	if err != nil {
		return 0, "", err
	}
	var out struct {
		MS  float64 `json:"ms"`
		Err string  `json:"err"`
	}
	json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	ms := out.MS
	if ms == 0 {
		ms = float64(time.Since(t0).Microseconds()) / 1000
	}
	return ms, out.Err, nil
}

func (s *server) onThemeChange() {
	if s.current() == nil {
		return
	}
	ms, _, err := s.reloadRenderer()
	if err != nil {
		return
	}
	s.mu.Lock()
	s.themeMs = time.Duration(ms * float64(time.Millisecond))
	s.mu.Unlock()
	log.Printf("theme changed: rebuilt the view tree in %.1fms", ms)
	s.broadcast(map[string]any{"t": "theme", "ms": ms})
}

// handleView switches the previewed screen. It writes the selection where the
// renderer can see it and rebuilds the tree; nothing is compiled. The
// documented contract (docs/ide-integration.md §11) is POST.
func (s *server) handleView(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	name := r.URL.Query().Get("name")
	s.mu.Lock()
	ok := false
	for _, v := range s.views {
		if v == name {
			ok = true
			break
		}
	}
	if !ok {
		s.mu.Unlock()
		http.Error(w, "unknown view: "+name, http.StatusBadRequest)
		return
	}
	s.curView = name
	s.mu.Unlock()

	s.writeView()
	ms, errText, err := s.reloadRenderer()
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"ok":true,"view":%q,"pending":true}`, name)
		s.broadcast(s.snapshot())
		return
	}
	log.Printf("view -> %s in %.1fms", name, ms)
	s.broadcast(map[string]any{"t": "view", "name": name, "ms": ms, "err": errText})
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, `{"ok":true,"view":%q,"ms":%.2f}`, name, ms)
}

// writeView persists the selected view for the renderer (and for the next
// renderer started by a swap).
func (s *server) writeView() {
	s.mu.Lock()
	name, file := s.curView, s.viewFile
	s.mu.Unlock()
	if file == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return
	}
	_ = os.WriteFile(file, []byte(name), 0o644)
}

func (s *server) current() *backend {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cur
}

// handleProxy forwards renderer traffic (frames, input, stats) to whichever
// renderer is current at request time.
func (s *server) handleProxy(w http.ResponseWriter, r *http.Request) {
	b := s.current()
	if b == nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		io.WriteString(w, `{"error":"renderer not ready"}`)
		return
	}
	rp := &httputil.ReverseProxy{
		Director: func(req *http.Request) {
			req.URL.Scheme = "http"
			req.URL.Host = b.addr
		},
		FlushInterval: 20 * time.Millisecond,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			w.WriteHeader(http.StatusBadGateway)
		},
	}
	rp.ServeHTTP(w, r)
}

func (s *server) handleApply(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	go s.apply()
	w.Header().Set("Content-Type", "application/json")
	io.WriteString(w, `{"ok":true}`)
}

// handleAuto flips between "apply on save" and "apply on r" at runtime; the
// mode is part of the pushed state so every open tab stays in sync.
func (s *server) handleAuto(w http.ResponseWriter, r *http.Request) {
	on := r.URL.Query().Get("on") == "1"
	s.mu.Lock()
	s.auto = on
	s.mu.Unlock()
	s.broadcast(s.snapshot())
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, `{"auto":%v}`, on)
}

func (s *server) handleQuit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		// A stray GET must not kill the session: only the documented POST quits.
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	io.WriteString(w, "bye")
	go func() { time.Sleep(50 * time.Millisecond); s.shutdown() }()
}

func (s *server) shutdown() {
	// Wait for an apply that is already spawning a renderer, then prevent any
	// later one. Both backend fields are snapshotted under mu; a backend can
	// be present in cur and starting at once, so stop is idempotent.
	s.lifeMu.Lock()
	defer s.lifeMu.Unlock()
	s.mu.Lock()
	s.quitting = true
	cur := s.cur
	starting := s.starting
	s.starting = nil
	s.mu.Unlock()
	if cur != nil {
		cur.stop()
	}
	if starting != nil && starting != cur {
		starting.stop()
	}
	s.mu.Lock()
	wt := s.w
	s.mu.Unlock()
	if wt != nil {
		wt.Close()
	}
	ctx, cancel := contextWithTimeout(300 * time.Millisecond)
	defer cancel()
	_ = s.http.Shutdown(ctx)
	fmt.Println("\n  bye")
	os.Exit(0)
}

func openBrowser(url string) {
	time.Sleep(300 * time.Millisecond)
	var cmd *exec.Cmd
	switch {
	case isWindows():
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case isDarwin():
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	_ = cmd.Run()
}

// tidyGoError keeps the useful head of a build error: the first few lines,
// with the project dir stripped so paths stay readable in the banner.
func tidyGoError(out, dir string) string {
	out = strings.ReplaceAll(out, dir+string(filepath.Separator), "")
	out = strings.TrimRight(out, "\n")
	lines := strings.Split(out, "\n")
	if len(lines) > 24 {
		lines = append(lines[:24], "…")
	}
	return strings.Join(lines, "\n")
}

func removeQuiet(p string) { _ = os.Remove(p) }

// keyboard lets the terminal drive the same r key the browser does.
func (s *server) keyboard() {
	rd := bufio.NewReader(os.Stdin)
	for {
		b, err := rd.ReadByte()
		if err != nil {
			return
		}
		switch b {
		case 'r', 'R':
			s.apply()
		case 'q', 'Q', 3:
			s.shutdown()
		}
	}
}
