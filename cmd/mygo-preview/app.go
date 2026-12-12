package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// gen is the directory the preview keeps its generated files in. It sits in
// the project root and starts with a dot, so the go tool ignores it: nothing
// here is ever compiled as part of the project itself.
type gen struct {
	root    string
	dir     string
	modfile string
	sumfile string
	overlay string
	exe     string
	session string
	state   string
	hostPkg string
	// target is the package pattern to build ("./gallery", "./.mygopreview/lib").
	target string
	// proj is what this generator previews, and tag prefixes its log lines
	// when several projects run in one process.
	proj *project
	tag  string
	// built is the source snapshot the running binary was made from, content
	// the text of those files (for in-place string patches), and wake carries
	// the page's rebuild requests into the supervisor.
	built   []stamp
	content map[string][]byte
	wake    chan struct{}
	// child is the running preview host and parentEnd the write end of its
	// stdin pipe: closing it tells the host the tool is gone. Guarded because
	// a signal handler may stop them while the supervisor rebuilds.
	mu        sync.Mutex
	child     *exec.Cmd
	parentEnd *os.File
}

// overlayJSON is the go build -overlay payload.
type overlayJSON struct {
	Replace map[string]string `json:"Replace"`
}

// newGen prepares the generated-file layout for a project.
func newGen(root, hostPkg string) *gen {
	dir := filepath.Join(root, ".mygopreview")
	return &gen{
		root:    root,
		dir:     dir,
		modfile: filepath.Join(dir, "preview.mod"),
		sumfile: filepath.Join(dir, "preview.sum"),
		overlay: filepath.Join(dir, "overlay.json"),
		exe:     filepath.Join(dir, "preview.exe"),
		session: filepath.Join(dir, "session.json"),
		state:   filepath.Join(dir, "state.json"),
		hostPkg: hostPkg,
		wake:    make(chan struct{}, 1),
	}
}

// setup writes everything that depends on the project layout: the private
// modfile, the vendored host, the generated entry and the overlay.
func (g *gen) setup(cfg *config, p *project) error {
	if err := os.MkdirAll(filepath.Join(g.dir, "app"), 0o755); err != nil {
		return err
	}
	// A private copy of go.mod/go.sum keeps the project's own files untouched
	// while the preview adds the host requirement.
	if err := copyFile(filepath.Join(g.root, "go.mod"), g.modfile); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(g.root, "go.sum")); err == nil {
		if err := copyFile(filepath.Join(g.root, "go.sum"), g.sumfile); err != nil {
			return err
		}
	}
	gen2, version, err := vendorHostlib(g.root, g.modfile, filepath.Join(g.dir, "hostlib"), g.hostPkg)
	if err != nil {
		return err
	}
	cfg.mygoGen = gen2
	cfg.mygoVersion = version

	cfg.session = g.session
	if p.isMain && p.mainFile != "" {
		return g.setupApp(cfg, p)
	}
	return g.setupLib(cfg, p)
}

// setupApp generates a bridge that adds the preview entry to the app's own
// main package through an overlay, so no file in the project changes.
func (g *gen) setupApp(cfg *config, p *project) error {
	src, err := os.ReadFile(p.mainFile)
	if err != nil {
		return err
	}
	out, info, err := transformMain(src, p.mainFile)
	if err != nil {
		return fmt.Errorf("rewrite %s: %w", filepath.Base(p.mainFile), err)
	}
	mainDst := filepath.Join(g.dir, "app", "main_preview.go.txt")
	if err := os.WriteFile(mainDst, out, 0o644); err != nil {
		return err
	}
	cfg.mainInfo = info
	if info.Width > 0 && !cfg.sizeSet {
		cfg.width = info.Width
	}
	if info.Height > 0 && !cfg.sizeSet {
		cfg.height = info.Height
	}
	if info.Title != "" && cfg.title == "" {
		cfg.title = info.Title
	}
	if cfg.title == "" {
		cfg.title = filepath.Base(p.pkgDir)
	}

	entryDst := filepath.Join(g.dir, "app", "entry.go.txt")
	if err := os.WriteFile(entryDst, g.appEntry(cfg, p), 0o644); err != nil {
		return err
	}
	ov := overlayJSON{Replace: map[string]string{
		p.mainFile: mainDst,
		filepath.Join(p.pkgDir, "zz_preview_entry.go"): entryDst,
	}}
	b, err := json.MarshalIndent(ov, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(g.overlay, b, 0o644); err != nil {
		return err
	}
	g.target = packagePattern(g.root, p.pkgDir)
	return nil
}

// setupLib generates a small main package that imports the view's package.
func (g *gen) setupLib(cfg *config, p *project) error {
	dir := filepath.Join(g.dir, "lib")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if cfg.title == "" {
		cfg.title = filepath.Base(p.pkgDir)
	}
	// No overlay is needed: the entry is an ordinary file in the generated dir.
	if err := os.WriteFile(g.overlay, []byte(`{"Replace":{}}`), 0o644); err != nil {
		return err
	}
	src := g.libEntry(cfg, p)
	if err := os.WriteFile(filepath.Join(dir, "main.go"), src, 0o644); err != nil {
		return err
	}
	g.target = "./.mygopreview/lib"
	return nil
}

// viewExpr is the expression that produces the app's root view, plus the
// statement that builds the view's owner. prefix is "" when the generated
// entry lives in the app's own package, "view." when it imports it.
func viewExpr(p *project, prefix string) (prelude, expr string, err error) {
	switch {
	case p.view.Kind == "method" && p.view.Ctor != "":
		return "app := " + prefix + p.view.Ctor + "()\n\t", "app." + p.view.Name, nil
	case p.view.Kind == "method" && isExported(p.view.Recv):
		return "app := &" + prefix + p.view.Recv + "{}\n\t", "app." + p.view.Name, nil
	case p.view.Kind == "method":
		return "", "", fmt.Errorf("view is method (*%s).%s but no exported constructor like New%s() was found; add one or pass -view", p.view.Recv, p.view.Name, p.view.Recv)
	default:
		return "", prefix + p.view.Name, nil
	}
}

func isExported(name string) bool {
	if name == "" {
		return false
	}
	c := name[0]
	return c >= 'A' && c <= 'Z'
}

// appEntry is the generated main package for an app (package main) project.
func (g *gen) appEntry(cfg *config, p *project) []byte {
	prelude, expr, err := viewExpr(p, "")
	if err != nil {
		// Reported by setup(); keep the file valid so the build error is the
		// real one rather than a parse error.
		prelude, expr = "", "nil"
	}
	var b strings.Builder
	b.WriteString("// Code generated by mygo-preview; DO NOT EDIT.\n")
	b.WriteString("// Runs " + p.pkgName + "." + p.view.String() + " in the headless preview host\n")
	b.WriteString("// instead of opening a native window. Edit the project, not this file.\n\n")
	b.WriteString("package main\n\nimport (\n\t\"runtime\"\n\n")
	b.WriteString("\thost \"" + g.hostPkg + "\"\n)\n\n")
	b.WriteString("func main() {\n\truntime.LockOSThread()\n")
	if cfg.mainInfo.HasMain {
		b.WriteString("\t// Everything the app's main() does before opening its window:\n")
		b.WriteString("\t// sample registration, locale setup, data loading.\n")
		b.WriteString("\tpreviewMain()\n")
	}
	b.WriteString("\t" + prelude)
	b.WriteString("host.Serve(host.Options{\n")
	b.WriteString("\t\tView:   " + expr + ",\n")
	if prelude != "" { // a method view has an owner whose state can be saved
		b.WriteString("\t\tApp:    app,\n")
	}
	fmt.Fprintf(&b, "\t\tWidth:  %g,\n\t\tHeight: %g,\n", cfg.width, cfg.height)
	fmt.Fprintf(&b, "\t\tAddr:   %q,\n", cfg.addr)
	fmt.Fprintf(&b, "\t\tTitle:  %q,\n", cfg.title)
	fmt.Fprintf(&b, "\t\tSessionFile: %q,\n", cfg.session)
	fmt.Fprintf(&b, "\t\tProject:   %q,\n", cfg.project)
	fmt.Fprintf(&b, "\t\tControlURL: %q,\n", cfg.control)
	fmt.Fprintf(&b, "\t\tStateFile:  %q,\n", g.state)
	fmt.Fprintf(&b, "\t\tRegistryDir: %q,\n", cfg.registry)
	if cfg.theme != "" {
		fmt.Fprintf(&b, "\t\tThemeFile: %q,\n", cfg.theme)
	}
	b.WriteString("\t})\n}\n")
	return []byte(b.String())
}

// libEntry is the generated main for a library package (no func main there).
func (g *gen) libEntry(cfg *config, p *project) []byte {
	prelude, expr, _ := viewExpr(p, "view.")
	rel, err := filepath.Rel(g.root, p.pkgDir)
	if err != nil {
		rel = p.pkgDir
	}
	importPath := p.path
	if rel != "." {
		importPath += "/" + filepath.ToSlash(rel)
	}
	var b strings.Builder
	b.WriteString("// Code generated by mygo-preview; DO NOT EDIT.\n\npackage main\n\nimport (\n\t\"runtime\"\n\n")
	b.WriteString("\thost \"" + g.hostPkg + "\"\n")
	b.WriteString("\tview \"" + importPath + "\"\n)\n\n")
	b.WriteString("func main() {\n\truntime.LockOSThread()\n")
	b.WriteString("\t" + prelude)
	b.WriteString("host.Serve(host.Options{\n\t\tView:   " + expr + ",\n")
	if prelude != "" {
		b.WriteString("\t\tApp:    app,\n")
	}
	fmt.Fprintf(&b, "\t\tWidth:  %g,\n\t\tHeight: %g,\n", cfg.width, cfg.height)
	fmt.Fprintf(&b, "\t\tAddr:   %q,\n", cfg.addr)
	fmt.Fprintf(&b, "\t\tTitle:  %q,\n", cfg.title)
	fmt.Fprintf(&b, "\t\tSessionFile: %q,\n", cfg.session)
	fmt.Fprintf(&b, "\t\tProject:   %q,\n", cfg.project)
	fmt.Fprintf(&b, "\t\tControlURL: %q,\n", cfg.control)
	fmt.Fprintf(&b, "\t\tStateFile:  %q,\n", g.state)
	fmt.Fprintf(&b, "\t\tRegistryDir: %q,\n", cfg.registry)
	if cfg.theme != "" {
		fmt.Fprintf(&b, "\t\tThemeFile: %q,\n", cfg.theme)
	}
	b.WriteString("\t})\n}\n")
	return []byte(b.String())
}

// build compiles the preview host for the target package.
//
// A failure with no compiler output is retried: on Windows the go command
// sometimes dies with a bare "exit status 5" while antivirus holds a freshly
// written 28 MB exe. Genuine compile errors carry diagnostics and fail fast.
func (g *gen) build() (next, out string, err error) {
	// Build next to the OS temp files, not inside the project: on Windows the
	// go command then moves the exe within one volume, and the project
	// directory (scanned by antivirus, and holding a running preview.exe) is
	// only touched by our own copy with retries.
	next = filepath.Join(os.TempDir(), "mygo-preview-build", fmt.Sprintf("build-%d.exe", time.Now().UnixNano()))
	os.MkdirAll(filepath.Dir(next), 0o755)
	args := []string{"build", "-modfile=" + g.modfile, "-o", next}
	if os.Getenv("MYGO_PREVIEW_DEBUG_X") != "" {
		args = append(args, "-x")
	}
	if _, err := os.Stat(g.overlay); err == nil {
		args = append(args, "-overlay="+g.overlay)
	}
	args = append(args, g.target)

	// A failing toolchain spawn says nothing on either stream. On a machine
	// with real-time antivirus that is what a scan of the exe just written
	// looks like: retry patiently before believing it.
	backoff := []time.Duration{300 * time.Millisecond, time.Second, 2 * time.Second, 3 * time.Second, 4 * time.Second}
	start := time.Now()
	for attempt := 0; ; attempt++ {
		out, err = goCmd(g.root, args...)
		if err == nil {
			return next, out, nil
		}
		os.Remove(next)
		if hasDiagnostics(out) {
			return next, out, err // a real compile error: report it now
		}
		if attempt >= len(backoff) || time.Since(start) > 25*time.Second {
			break
		}
		if attempt == 0 {
			fmt.Printf("%s  构建未启动（可能在等杀毒扫描），重试…\n", g.tag)
		}
		time.Sleep(backoff[attempt])
	}
	// Last resorts: the same command through another shell. cmd.exe first, then
	// bash when it is installed; the failure mode this works around is a
	// toolchain spawn that dies before printing anything.
	if runtime.GOOS == "windows" {
		if out2, err2 := goCmdShell(g.root, args...); err2 == nil {
			return next, out2, nil
		}
		if out2, err2 := goCmdBash(g.root, args...); err2 == nil {
			return next, out2, nil
		}
	}
	return next, out, err
}

// hasDiagnostics reports whether the go command explained itself: real compile
// errors mention a file and line, while a bare exit status does not.
func hasDiagnostics(out string) bool {
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, ".go:") {
			return true
		}
	}
	return false
}

// install moves a freshly built exe into place. Windows keeps a running
// binary locked, so a stale host left behind by a previous run can block the
// rename for a moment.
func (g *gen) install(next string) error {
	// Copy next to the project first (retrying: a scanner may hold the target
	// for a moment), then swap it in with a rename.
	staged := g.exe + ".new"
	var lastErr error
	for i := 0; i < 40; i++ {
		if err := copyFile(next, staged); err == nil {
			os.Remove(g.exe)
			if err := os.Rename(staged, g.exe); err == nil {
				os.Remove(next)
				return nil
			} else {
				lastErr = err
			}
		} else {
			lastErr = err
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("install %s: %w (is another preview still serving this project?)", filepath.Base(g.exe), lastErr)
}

// packagePattern converts a directory into a go build pattern.
func packagePattern(root, dir string) string {
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == "." {
		return "."
	}
	return "./" + filepath.ToSlash(rel)
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}

// runApp is the whole app-mode pipeline: generate, build, serve, watch.
func runApp(cfg *config, p *project) error {
	applySize(cfg)
	g := newGen(cfg.root, cfg.hostPkg)
	g.proj, g.tag = p, cfg.tag
	if cfg.view != "" {
		p.view.Name = cfg.view
		if p.view.Kind == "" {
			p.view.Kind = "func"
		}
	}
	if _, _, err := viewExpr(p, ""); err != nil {
		return err
	}
	if err := g.setup(cfg, p); err != nil {
		return err
	}
	fmt.Printf("%smygo-preview: %s (%s)\n", cfg.tag, p.pkgDir, relTo(cfg.root, p.pkgDir))
	fmt.Printf("%s  view:      %s   (mygo %s API)\n", cfg.tag, p.view.String(), cfg.mygoGen)
	fmt.Printf("%s  entry:     %s\n", cfg.tag, relTo(cfg.root, filepath.Join(g.dir, "app")))
	fmt.Printf("%s  window:    %gx%g DIP   %q\n", cfg.tag, cfg.width, cfg.height, cfg.title)
	return g.supervise(cfg)
}

// supervise builds and runs the host, rebuilding on source changes. A build
// goes to a temporary exe first: when it fails the running host keeps serving
// and the error shows up in the browser banner.
func (g *gen) supervise(cfg *config) error {
	g.watchInterrupts()
	cfg.control = g.startControl()
	g.built = snapshot(watchFiles(g.root))
	first := true
	for {
		if !first {
			waitWork(cfg.root, g.tag, cfg.interval, g.childNow(), g.wake)
		}
		// Regenerate the entry and overlay every round: main.go may have
		// changed shape, and the modfile must track the project's go.mod.
		prep := time.Now()
		if err := g.setup(cfg, g.proj); err != nil {
			return err
		}
		prepCost := time.Since(prep)

		alive := g.childNow() != nil && g.childNow().ProcessState == nil
		if !first && alive && !g.sourcesChanged() {
			// Asked to refresh, but no Go file changed: rebuild the view tree
			// inside the running host. Milliseconds, and state survives.
			if d, err := reloadHost(cfg); err == nil {
				fmt.Printf("%s  视图已重建 %v（源码未变，未重新编译）\n", g.tag, d.Round(time.Millisecond))
			}
			continue
		}

		// A changed string literal of the same length is written straight into
		// the running image: no compile, no restart, state intact.
		if !first && alive {
			if oldText, newText, ok := g.textOnlyChange(); ok {
				if n, d, err := patchText(cfg, oldText, newText); err == nil {
					g.rememberSources()
					fmt.Printf("%s  文字已就地替换「%s」→「%s」%v（%d 处，未重编译）\n", g.tag, oldText, newText, d.Round(time.Millisecond), n)
					continue
				} else if os.Getenv("MYGO_PREVIEW_VERBOSE") != "" {
					fmt.Printf("%s  就地替换失败，改走重编译：%v\n", g.tag, err)
				}
			}
		}

		pushBuilding(cfg, true)
		t0 := time.Now()
		built, out, err := g.build()
		if err != nil {
			if strings.TrimSpace(out) == "" {
				out = err.Error() // the command failed before it printed anything
			}
			pushBuilding(cfg, false)
			pushBuildErr(cfg.baseURL(), clip(out, 4000))
			fmt.Printf("%s  build failed (last good build keeps serving):\n%s\n", g.tag, indent(clip(out, 1200)))
			first = false
			continue
		}
		buildCost := time.Since(t0)
		pushBuildErr(cfg.baseURL(), "")
		dumpState(cfg)
		g.stopChild()
		if err := g.install(built); err != nil {
			pushBuilding(cfg, false)
			return err
		}
		// A session file left by a previous run would be mistaken for this one.
		os.Remove(g.session)
		cmd := exec.Command(g.exe)
		cmd.Dir = g.root
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		cmd.Env = append(os.Environ(),
			"MYGO_PREVIEW_PARENT=1",
			"MYGO_PREVIEW_MANAGER="+strconv.Itoa(os.Getpid()))
		// A pipe as stdin: if this process dies without cleaning up, the read
		// end reports EOF and the host exits by itself.
		stdinR, stdinW, pipeErr := os.Pipe()
		if pipeErr == nil {
			cmd.Stdin = stdinR
		}
		if err := cmd.Start(); err != nil {
			if pipeErr == nil {
				stdinR.Close()
				stdinW.Close()
			}
			pushBuilding(cfg, false)
			return fmt.Errorf("start preview: %w", err)
		}
		if pipeErr == nil {
			stdinR.Close() // the child holds its own copy
		}
		g.setChild(cmd, stdinW)
		g.rememberSources()
		if first {
			first = false
			if u := waitSession(g.session, 20*time.Second); u != "" {
				cfg.url = u
				// Reuse the port the OS handed out, so a rebuild does not move
				// the page the browser (or an editor webview) already shows.
				cfg.addr = strings.TrimSuffix(strings.TrimPrefix(u, "http://"), "/")
				fmt.Printf("\n  %s预览地址  %s\n", g.tag, u)
				if cfg.tag == "" {
					fmt.Printf("  改动即生效；关闭这个窗口（Ctrl+C）预览就停止。\n\n")
				}
			} else {
				cfg.url = cfg.baseURL()
				fmt.Printf("\n  %s预览地址  %s  (未收到宿主的会话文件)\n\n", g.tag, cfg.url)
			}
			if cfg.open {
				go openBrowser(cfg.url)
			}
			if cfg.shots != "" {
				go func() {
					time.Sleep(1200 * time.Millisecond)
					if err := walkPages(cfg); err != nil {
						log.Printf("page walk: %v", err)
					}
				}()
			}
		}
		pushBuilding(cfg, false)
		fmt.Printf("%s  重建完成 %v（准备 %v + 编译链接 %v）\n", g.tag,
			(buildCost+prepCost).Round(time.Millisecond), prepCost.Round(time.Millisecond), buildCost.Round(time.Millisecond))
	}
}

// waitWork blocks until a watched file changes, the page asks for a rebuild,
// or the host exits.
func waitWork(root, tag string, interval time.Duration, cmd *exec.Cmd, wake <-chan struct{}) {
	before := snapshot(watchFiles(root))
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		select {
		case <-wake:
			fmt.Printf("%s  收到重建请求\n", tag)
			return
		case <-tick.C:
			if cmd != nil && cmd.ProcessState != nil {
				return
			}
			after := snapshot(watchFiles(root))
			if name := firstChange(before, after); name != "" {
				// Save-as often writes a file more than once (temp file +
				// rename). Wait for the writes to settle so one save is one
				// rebuild instead of two.
				settle(root, interval)
				fmt.Printf("%s  change in %s\n", tag, name)
				return
			}
		}
	}
}

// settle waits until no watched file changes for one poll interval, so a
// multi-write save collapses into a single rebuild.
func settle(root string, interval time.Duration) {
	prev := snapshot(watchFiles(root))
	for i := 0; i < 20; i++ {
		time.Sleep(interval)
		next := snapshot(watchFiles(root))
		if firstChange(prev, next) == "" {
			return
		}
		prev = next
	}
}

// firstChange names the first file that differs between two snapshots.
func firstChange(before, after []stamp) string {
	if len(after) != len(before) {
		return filepath.Base(after[len(after)-1].path)
	}
	for i := range after {
		if !after[i].mt.Equal(before[i].mt) {
			return filepath.Base(after[i].path)
		}
	}
	return ""
}

// sourcesChanged reports whether any .go file differs from the last build.
func (g *gen) sourcesChanged() bool {
	if g.built == nil {
		return true
	}
	now := snapshot(watchFiles(g.root))
	if len(now) != len(g.built) {
		return true
	}
	for i := range now {
		if !now[i].mt.Equal(g.built[i].mt) || now[i].path != g.built[i].path {
			return true
		}
	}
	return false
}

// rememberSources records the state a successful build was made from: file
// stamps for change detection and the sources themselves, so a one-word edit
// can be patched into the running image instead of recompiling.
func (g *gen) rememberSources() {
	files := watchFiles(g.root)
	g.built = snapshot(files)
	g.content = make(map[string][]byte, len(files))
	for _, f := range files {
		if b, err := os.ReadFile(f); err == nil {
			g.content[f] = b
		}
	}
}

// readFileOrNil is os.ReadFile without the error handling noise.
func readFileOrNil(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return b, nil
}

// startControl listens for the page's rebuild requests. The host cannot
// recompile itself, so the button goes through here.
func (g *gen) startControl() string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return ""
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/rebuild", func(rw http.ResponseWriter, r *http.Request) {
		select {
		case g.wake <- struct{}{}:
		default:
		}
		rw.Header().Set("Content-Type", "application/json")
		fmt.Fprint(rw, `{"ok":true}`)
	})
	go http.Serve(ln, mux)
	return "http://" + ln.Addr().String()
}

// pushBuilding tells the running host that a compile is underway.
func pushBuilding(cfg *config, on bool) {
	if cfg.url == "" {
		return
	}
	body, _ := json.Marshal(map[string]bool{"building": on})
	resp, err := httpClient.Post(strings.TrimSuffix(cfg.url, "/")+"/api/building", "application/json", strings.NewReader(string(body)))
	if err == nil {
		resp.Body.Close()
	}
}

// dumpState asks the running host to save the app's state, so the build that
// replaces it can pick up where it left off (only for apps implementing
// StateSaver).
func dumpState(cfg *config) {
	if cfg.url == "" {
		return
	}
	resp, err := httpClient.Post(strings.TrimSuffix(cfg.url, "/")+"/api/dump", "application/json", nil)
	if err != nil {
		return
	}
	resp.Body.Close()
}

// patchText asks the host to rewrite a changed literal in its own image.
func patchText(cfg *config, oldText, newText string) (int, time.Duration, error) {
	body, _ := json.Marshal(map[string]any{
		"pairs": []map[string]string{{"old": oldText, "new": newText}},
	})
	resp, err := httpClient.Post(strings.TrimSuffix(cfg.url, "/")+"/api/patchtext", "application/json", bytes.NewReader(body))
	if err != nil {
		return 0, 0, err
	}
	defer resp.Body.Close()
	var out struct {
		OK       bool    `json:"ok"`
		Patched  int     `json:"patched"`
		ReloadMS float64 `json:"reloadMs"`
		Reason   string  `json:"reason"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return 0, 0, err
	}
	if !out.OK {
		return 0, 0, fmt.Errorf("%s", out.Reason)
	}
	return out.Patched, time.Duration(out.ReloadMS * float64(time.Millisecond)), nil
}

// reloadHost asks the running host to rebuild the view tree in place.
func reloadHost(cfg *config) (time.Duration, error) {
	resp, err := httpClient.Post(strings.TrimSuffix(cfg.baseURL(), "/")+"/api/reload", "application/json", nil)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	var out struct {
		MS  float64 `json:"ms"`
		Err string  `json:"err"`
	}
	json.NewDecoder(resp.Body).Decode(&out)
	if out.Err != "" {
		return 0, fmt.Errorf("%s", out.Err)
	}
	return time.Duration(out.MS * float64(time.Millisecond)), nil
}

// setChild records the running host so an interrupt can stop it.
func (g *gen) setChild(cmd *exec.Cmd, parentEnd *os.File) {
	g.mu.Lock()
	g.child = cmd
	g.parentEnd = parentEnd
	g.mu.Unlock()
}

// waitSession waits for the host to publish where it listens. The OS picks the
// port when -addr ends in :0, so the endpoint cannot be assumed.
func waitSession(path string, d time.Duration) string {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(path); err == nil {
			var s struct {
				URL string `json:"url"`
			}
			if json.Unmarshal(b, &s) == nil && s.URL != "" {
				return s.URL
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	return ""
}

// childNow returns the running host, if any.
func (g *gen) childNow() *exec.Cmd {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.child
}

// stopChild kills the running host, if any.
func (g *gen) stopChild() {
	g.mu.Lock()
	cmd, end := g.child, g.parentEnd
	g.child, g.parentEnd = nil, nil
	g.mu.Unlock()
	if cmd != nil && cmd.Process != nil {
		cmd.Process.Kill()
		cmd.Wait()
	}
	if end != nil {
		end.Close()
	}
}

// watchInterrupts makes Ctrl+C leave nothing behind: without this the host
// child outlives the tool and holds the port (and the exe) on Windows.
func (g *gen) watchInterrupts() {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-ch
		g.stopChild()
		fmt.Println("\n  preview stopped")
		os.Exit(0)
	}()
}

func indent(s string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i, l := range lines {
		lines[i] = "    " + l
	}
	return strings.Join(lines, "\n")
}

// clip trims a compiler dump to something a browser banner can show.
func clip(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) <= max {
		return s
	}
	return s[:max] + "\n… (truncated)"
}

func relTo(root, p string) string {
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return p
	}
	if rel == "." {
		return "."
	}
	return "./" + filepath.ToSlash(rel)
}

// waitChange blocks until a watched .go file changes, or the host exits.
func waitChange(root string, tag string, interval time.Duration, cmd *exec.Cmd) {
	before := snapshot(watchFiles(root))
	for {
		if cmd != nil && cmd.ProcessState != nil {
			return
		}
		time.Sleep(interval)
		after := snapshot(watchFiles(root))
		if len(after) != len(before) {
			fmt.Printf("%s  + %s\n", tag, filepath.Base(after[len(after)-1].path))
			return
		}
		changed := false
		for i, a := range after {
			if i < len(before) && !a.mt.Equal(before[i].mt) {
				fmt.Printf("%s  change in %s\n", tag, filepath.Base(a.path))
				changed = true
				break
			}
		}
		if changed {
			return
		}
	}
}

type stamp struct {
	path string
	mt   time.Time
}

func snapshot(files []string) []stamp {
	var s []stamp
	for _, f := range files {
		if fi, err := os.Stat(f); err == nil {
			s = append(s, stamp{f, fi.ModTime()})
		}
	}
	return s
}

// watchFiles lists the project's .go files, skipping generated output,
// dependencies and test data.
func watchFiles(root string) []string {
	var out []string
	filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() {
			if path == root {
				return nil
			}
			name := info.Name()
			if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
				return filepath.SkipDir
			}
			switch name {
			case "vendor", "node_modules", "testdata":
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(path, ".go") {
			out = append(out, path)
		}
		return nil
	})
	return out
}

// pushBuildErr pushes a compiler dump to the browser banner of a running host.
func pushBuildErr(base, msg string) {
	body, _ := json.Marshal(map[string]string{"err": msg})
	resp, err := httpClient.Post(strings.TrimSuffix(base, "/")+"/api/builderr", "application/json", strings.NewReader(string(body)))
	if err == nil {
		resp.Body.Close()
	}
}

func openBrowser(url string) {
	time.Sleep(700 * time.Millisecond) // let the host come up
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	_ = cmd.Run()
}
