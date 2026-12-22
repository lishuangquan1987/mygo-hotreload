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
	"sync/atomic"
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
	navFile string
	hostPkg string
	// target is the package pattern to build ("./gallery", "./.mygopreview/lib").
	target string
	// proj is what this generator previews, and tag prefixes its log lines
	// when several projects run in one process.
	proj *project
	tag  string
	// views are the named views the generated entry registers for runtime
	// switching (Options.Views): the designer's editor picks one by name.
	views []viewInfo
	// crossViews are same-module views in other packages: the entry imports
	// those packages and registers their functions too, so the editor can
	// switch to a sample page while the preview was started for the app.
	crossViews []crossView
	// built is the source snapshot the running binary was made from, content
	// the text of those files (for in-place string patches), and wake carries
	// the page's rebuild requests into the supervisor.
	built   []stamp
	content map[string][]byte
	wake    chan wakeEvent
	// child is the running preview host and parentEnd the write end of its
	// stdin pipe: closing it tells the host the tool is gone. childGone is
	// closed by the reaper — the single cmd.Wait caller — once the process is
	// collected; liveness is checked against it instead of racing on
	// cmd.ProcessState underneath the Wait. Guarded because a signal handler
	// may stop the child while the supervisor rebuilds.
	mu        sync.Mutex
	child     *exec.Cmd
	childGone chan struct{}
	parentEnd *os.File

	// baseOverlay is the generated entry/main overlay before literal
	// instrumentation. instOverlay adds the instrumented copies and helper
	// files; manifest describes them (see instrument.go). Guarded by srcMu:
	// the prebuilder snapshots them on its own goroutine.
	srcMu           sync.Mutex
	baseOverlay     map[string]string
	instOverlay     map[string]string
	transformedMain string
	manifest        map[string]fileSites
	instrumented    bool
	instStamp       string
	// noValues mirrors config.noValues for the supervisor loop.
	noValues bool
	// lastMainOut and lastEntry are the generated files' last written bytes:
	// unchanged content is not rewritten (keeps Go build cache hits).
	lastMainOut []byte
	lastEntry   []byte
	// entryConfig is the config snapshot the last generated entry was built
	// from. Prebuild needs it to regenerate an entry when a buffered main.go
	// changes window dimensions or removes func main.
	entryConfig *config
	// pre is the editor-driven speculative build cache (see prebuild.go).
	// preEpoch changes whenever the saved sources or base overlay change:
	// a speculative build started against an older epoch is discarded
	// instead of being installed for a save that has already moved on.
	pre      *prebuildState
	preEpoch int64
	// bufOverride makes a speculative clone read what-if buffer content
	// instead of what is on disk; buildOut redirects its output exe.
	bufOverride map[string][]byte
	buildOut    string
	// timing records the phases of the rebuild round the supervisor is
	// running now (nil between rounds and on speculative prebuild clones).
	timing *roundTimes
	// roundSnapshot is the source snapshot the current round started from;
	// instrumentation reuses it instead of reading the tree again.
	roundSnapshot map[string][]byte
	startHintDone bool
	// checkEpoch is the listing key the cached checks and sites belong to;
	// written remembers the hash of what this generator last wrote where.
	checkEpoch string
	written    map[string]string
}

// wakeEvent is a generic wake (zero dead) or a host death tied to the exact
// child instance. A death queued while that child was being replaced must not
// wake the fresh host into a redundant reload; the child channel lets the
// waiter discard stale deaths without losing a real death of the new child.
type wakeEvent struct {
	dead chan struct{}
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
		navFile: filepath.Join(dir, "nav.json"),
		hostPkg: hostPkg,
		wake:    make(chan wakeEvent, 1),
	}
}

// setup writes everything that depends on the project layout: the private
// modfile, the vendored host, the generated entry and the overlay.
func (g *gen) setup(cfg *config, p *project) error {
	t := time.Now()
	if err := os.MkdirAll(filepath.Join(g.dir, "app"), 0o755); err != nil {
		return err
	}
	// A private copy of go.mod/go.sum keeps the project's own files untouched
	// while the preview adds the host requirement.
	if err := copyFileIfChanged(filepath.Join(g.root, "go.mod"), g.modfile); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(g.root, "go.sum")); err == nil {
		if err := copyFileIfChanged(filepath.Join(g.root, "go.sum"), g.sumfile); err != nil {
			return err
		}
	}
	g.phase("准备.modfile", t)
	t = time.Now()
	gen2, version, err := vendorHostlib(g.root, g.modfile, filepath.Join(g.dir, "hostlib"), g.hostPkg)
	if err != nil {
		return err
	}
	g.phase("准备.vendor", t)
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
	t := time.Now()
	src, err := os.ReadFile(p.mainFile)
	if err != nil {
		return err
	}
	mainDst := filepath.Join(g.dir, "app", "main_preview.go.txt")
	out, info, err := transformMain(src, p.mainFile)
	if err != nil {
		return fmt.Errorf("rewrite %s: %w", filepath.Base(p.mainFile), err)
	}
	// The transformed copy depends only on main.go: rewriting it every round
	// changes the overlay's content hash and can invalidate the Go build
	// cache entry for the main package on an unrelated edit.
	if !bytes.Equal(out, g.lastMainOut) {
		if err := os.WriteFile(mainDst, out, 0o644); err != nil {
			return err
		}
		g.lastMainOut = append(g.lastMainOut[:0], out...)
	}
	g.phase("准备.main", t)
	cfg.mainInfo = info
	if info.Width > 0 && !cfg.sizeSet {
		cfg.width = info.Width
	}
	if info.Height > 0 && !cfg.sizeSet {
		cfg.height = info.Height
	}
	if !cfg.titleSet {
		if info.Title != "" {
			cfg.title = info.Title
		} else {
			cfg.title = filepath.Base(p.pkgDir)
		}
	}

	t = time.Now()
	entryDst := filepath.Join(g.dir, "app", "entry.go.txt")
	entry := g.appEntry(cfg, p)
	if !bytes.Equal(entry, g.lastEntry) {
		if err := os.WriteFile(entryDst, entry, 0o644); err != nil {
			return err
		}
		g.lastEntry = append(g.lastEntry[:0], entry...)
	}
	ov := overlayJSON{Replace: map[string]string{
		p.mainFile: mainDst,
		filepath.Join(p.pkgDir, "zz_preview_entry.go"): entryDst,
	}}
	b, err := json.MarshalIndent(ov, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFileIfChanged(g.overlay, b); err != nil {
		return err
	}
	g.phase("准备.entry", t)
	t = time.Now()
	target := packagePattern(g.root, p.pkgDir)
	views := p.allViews(p.refreshParsedSnap(nil, g.roundSnapshot))
	g.phase("准备.views", t)
	t = time.Now()
	crossViews := collectCrossViewsSnapshot(g.root, p.path, p.pkgDir, g.roundSnapshot)
	g.phase("准备.cross", t)
	cfgSnap := *cfg
	g.srcMu.Lock()
	g.baseOverlay = ov.Replace
	g.transformedMain = p.mainFile
	g.preEpoch++
	g.target = target
	g.views = views
	g.crossViews = crossViews
	g.entryConfig = &cfgSnap
	g.srcMu.Unlock()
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
	if err := writeFileIfChanged(g.overlay, []byte(`{"Replace":{}}`)); err != nil {
		return err
	}
	src := g.libEntry(cfg, p)
	if err := writeFileIfChanged(filepath.Join(dir, "main.go"), src); err != nil {
		return err
	}
	// Do NOT reset the instrumentation state here every round: the library
	// entry is regenerated on every tick, but the running host still has the
	// value table from the last build and needs manifest/instOverlay for the
	// design-value fast path.
	g.srcMu.Lock()
	g.baseOverlay = map[string]string{}
	g.transformedMain = ""
	g.target = "./.mygopreview/lib"
	g.views = p.allViews(p.refreshParsedSnap(nil, g.roundSnapshot))
	g.preEpoch++ // the generated entry may have changed; discard old prebuilds
	g.srcMu.Unlock()
	return nil
}

// rewriteEntry regenerates the app-mode entry once the OS has assigned the
// real listen address on first start. Without this every later rebuild
// would regenerate the entry with the original cfg.addr (often port 0 on a
// reused preview), bind a fresh random port, and leave the open page and
// the speculative prebuild cache pointing at the old one.
func (g *gen) rewriteEntry(cfg *config) error {
	if g.transformedMain == "" || g.proj == nil || !g.proj.isMain {
		return nil
	}
	entry := g.appEntry(cfg, g.proj)
	if bytes.Equal(entry, g.lastEntry) {
		return nil
	}
	entryDst := filepath.Join(g.dir, "app", "entry.go.txt")
	if err := os.WriteFile(entryDst, entry, 0o644); err != nil {
		return err
	}
	g.lastEntry = append(g.lastEntry[:0], entry...)
	cfgSnap := *cfg
	g.srcMu.Lock()
	g.preEpoch++
	g.entryConfig = &cfgSnap
	g.srcMu.Unlock()
	// Keep the overlay in sync with the regenerated entry.
	replace := g.instOverlay
	if replace == nil {
		replace = g.baseOverlay
	}
	return g.writeOverlay(replace)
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

// viewsRegistry renders the Options.Views map: every view the designer can
// switch to from the editor. Keys are the view identifiers the tool's -at
// command resolves to: the bare function name for package functions,
// "Recv.Name" for methods (viewAt produces exactly these shapes). Functions
// whose name collides with another registered view are skipped — an ambiguous
// key would silently preview the wrong one. Package functions are referenced
// directly; a View method is referenced through the instance the entry already
// built for the root view (same receiver type), because that is the instance
// the app itself would show.
func (g *gen) viewsRegistry(p *project, prefix string) string {
	if len(g.views) == 0 {
		return ""
	}
	// The receiver the root view's prelude built, if any: method views on the
	// same type reuse that instance.
	rootRecv := ""
	if p.view.Kind == "method" {
		rootRecv = p.view.Recv
	}
	var b strings.Builder
	b.WriteString("\t\tViews: map[string]any{\n")
	emitted := 0
	seen := map[string]bool{}
	for _, v := range g.views {
		var key, expr string
		switch {
		case v.Kind == "func":
			key = v.Name
			expr = prefix + v.Name
		case v.Recv == rootRecv:
			key = v.Recv + "." + v.Name
			expr = "app." + v.Name
		default:
			continue // a method on another type: no instance to call it on
		}
		if seen[key] {
			continue // ambiguous identifier: skipping beats guessing
		}
		seen[key] = true
		fmt.Fprintf(&b, "\t\t\t%q: %s,\n", key, expr)
		emitted++
	}
	for _, cv := range g.crossViews {
		if seen[cv.Name] {
			continue
		}
		seen[cv.Name] = true
		fmt.Fprintf(&b, "\t\t\t%q: %s,\n", cv.Name, cv.Ident)
		emitted++
	}
	b.WriteString("\t\t},\n")
	if emitted == 0 {
		return ""
	}
	return b.String()
}

// crossImports renders the import block for the cross-package views: one
// aliased import per package that contributed at least one view.
func (g *gen) crossImports() string {
	if len(g.crossViews) == 0 {
		return ""
	}
	seen := map[string]bool{}
	var b strings.Builder
	for _, cv := range g.crossViews {
		if seen[cv.Alias] {
			continue
		}
		seen[cv.Alias] = true
		rel, err := filepath.Rel(g.root, cv.Dir)
		importPath := cv.modPath
		if err == nil && rel != "." {
			importPath += "/" + filepath.ToSlash(rel)
		}
		fmt.Fprintf(&b, "\t%s %q\n", cv.Alias, importPath)
	}
	return b.String()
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
	b.WriteString("\thost \"" + g.hostPkg + "\"\n")
	b.WriteString(g.crossImports())
	b.WriteString(")\n\n")
	b.WriteString("func main() {\n\truntime.LockOSThread()\n")
	if cfg.mainInfo.HasMain {
		b.WriteString("\t// Everything the app's main() does before opening its window:\n")
		b.WriteString("\t// sample registration, locale setup, data loading.\n")
		b.WriteString("\tpreviewMain()\n")
	}
	b.WriteString("\t" + prelude)
	b.WriteString("host.Serve(host.Options{\n")
	b.WriteString("\t\tView:   " + expr + ",\n")
	b.WriteString(g.viewsRegistry(p, ""))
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
	fmt.Fprintf(&b, "\t\tNavFile:    %q,\n", g.navFile)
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
	b.WriteString(g.crossImports())
	b.WriteString("\tview \"" + importPath + "\"\n)\n\n")
	b.WriteString("func main() {\n\truntime.LockOSThread()\n")
	b.WriteString("\t" + prelude)
	b.WriteString("host.Serve(host.Options{\n\t\tView:   " + expr + ",\n")
	b.WriteString(g.viewsRegistry(p, "view."))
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
	fmt.Fprintf(&b, "\t\tNavFile:    %q,\n", g.navFile)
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
	if g.buildOut != "" {
		next = g.buildOut
	}
	os.MkdirAll(filepath.Dir(next), 0o755)
	// -buildvcs=false: the preview is not a release artefact, and stamping
	// vcs.revision/modified into every rebuild costs three git invocations
	// (for-each-ref, log, cat-file) per save. -ldflags=-w drops DWARF and -s
	// the symbol table, which a preview never needs: together ~25% off an
	// incremental rebuild on the Gallery (2.85s -> 2.14s measured), and a
	// smaller image for a real-time scanner to check before first launch.
	// Debug symbols in the user's own flags are left alone: these only apply
	// when the project sets none.
	args := []string{"build", "-buildvcs=false", "-ldflags=-s -w", "-modfile=" + g.modfile, "-o", next}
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

// writeFileIfChanged writes only when the content differs. Rewriting a file
// with the same bytes costs a disk write and a file-watch or antivirus
// notification, and nothing else.
func writeFileIfChanged(path string, data []byte) error {
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, data) {
		return nil
	}
	return os.WriteFile(path, data, 0o644)
}

// copyFileIfChanged is copyFile through writeFileIfChanged.
func copyFileIfChanged(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return writeFileIfChanged(dst, data)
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
	g.noValues = cfg.noValues
	if g.pre == nil {
		// The cache is process-local (in memory), so on-disk leftovers from a
		// previous run are unreachable dead weight.
		_ = os.RemoveAll(filepath.Join(g.dir, "prebuild"))
		_ = os.RemoveAll(filepath.Join(g.dir, "adopted"))
		g.pre = newPrebuildState()
		defer g.stopPrebuild()
	}
	// Publish the control endpoint only after the fields its handlers read
	// (noValues, pre) are initialised.
	cfg.control = g.startControl()
	g.built = snapshot(watchFiles(g.root))
	// Prefer change events over clock-based polling: an in-place overwrite of
	// the same length may not move LastWriteTime on NTFS, which is precisely the
	// edit the in-place text patch exists for. The poller stays as a fallback.
	watcher, werr := newSourceWatcher(g.root, cfg.interval)
	if werr != nil {
		fmt.Printf("%s  文件事件不可用（%v），退回按时间戳轮询\n", g.tag, werr)
	}
	defer func() {
		if watcher != nil {
			watcher.Close()
		}
	}()
	first := true
	// retrySetup skips one round of waiting: after a setup failure we give the
	// editor a settle window and try again before going back to sleep.
	retrySetup := false
	// What the fallback ticker compares against: the sources of the last round
	// we attempted (successful or not). Comparing against the last successful
	// build made a persistent compile error look dirty every 2 seconds and
	// rebuilt forever.
	observed := g.sourcesSnapshot()
	for {
		// A fresh recorder per round: the log line at the end says where the
		// time went, compile and everything else separately.
		g.timing = newRoundTimes()
		if !first && !retrySetup {
			if watcher != nil {
				waitWorkEvents(cfg.root, g.tag, g.wake, g.currentGone, watcher, func() bool {
					// fsnotify is the primary detector here; the ticker is
					// only the safety net for lost events, so an idle tick
					// stats the tree and reads every source only when a stamp
					// moved (a full content read every 2 s is disk traffic the
					// editor and the compiler feel).
					if firstChange(g.built, snapshot(watchFiles(g.root))) == "" {
						return false
					}
					return !sameSourceContent(g.sourcesSnapshot(), observed)
				}, g.timing)
			} else {
				waitWork(cfg.root, g.tag, cfg.interval, g.wake, g.currentGone, g.timing)
			}
		}
		wasRetry := retrySetup
		retrySetup = false
		// Regenerate the entry and overlay every round: main.go may have
		// changed shape, and the modfile must track the project's go.mod.
		// Capture the source bytes before setup/build reads them. Recording
		// bytes from *after* the build would mark a save that landed while
		// compiling as already built and silently lose it.
		tRound := time.Now()
		roundContent := g.sourcesSnapshot()
		g.roundSnapshot = roundContent
		g.phase("快照.读取", tRound)
		observed = roundContent
		alive := g.hostAlive()
		t := time.Now()
		sourcesSame := !first && alive && !g.sourcesChangedFrom(roundContent)
		g.phase("快照.比对", t)
		// Literal-only edits do not need the expensive per-round setup (project
		// parse, all-views scan, cross-package discovery, entry regeneration).
		// Try the value table against the last build FIRST; structural edits
		// fail this check cheaply and continue to setup below.
		if !first && alive && !sourcesSame && g.instrumented && g.instOverlay != nil {
			t = time.Now()
			if g.applyValueFastPath(cfg, roundContent) {
				g.phase("热值.判定", t)
				continue
			}
			g.phase("热值.判定", t)
		}
		if err := g.setup(cfg, g.proj); err != nil {
			if first {
				return err // nothing is serving yet: a startup failure is fatal
			}
			// A broken save (a transient syntax error in main.go, say) must
			// not kill the tool: the reload contract says the last good build
			// keeps serving and the error shows up as a banner. The previous
			// overlay, entry and modfile are all still on disk, so the running
			// host keeps its build. One quick retry covers a file still being
			// written; after that, wait for the next save.
			fmt.Printf("%s  setup failed (last good build keeps serving):\n%s\n", g.tag, indent(clip(err.Error(), 1200)))
			fmt.Println(g.roundLine("本轮未完成", tRound))
			pushBuildErr(cfg.baseURL(), clip(err.Error(), 4000))
			time.Sleep(cfg.interval)
			// One quick retry covers a file still being written; after that
			// go back to waiting for the next save instead of hammering setup
			// every interval forever on persistent syntax errors.
			retrySetup = !wasRetry
			continue
		}
		// (sourcesSame was computed before the fast value path above.)
		if sourcesSame {
			// Asked to refresh, but no Go file changed: rebuild the view tree
			// inside the running host. Milliseconds, and state survives.
			if d, err := reloadHost(cfg); err == nil {
				// The sources now match the last good build again: a
				// stale compile error from an intermediate broken save
				// must not stay in the banner.
				pushBuildErr(cfg.baseURL(), "")
				fmt.Printf("%s  视图已重建 %v（源码未变，未重新编译；整轮 %v）\n", g.tag, d.Round(time.Millisecond), g.timing.total().Round(time.Millisecond))
				continue
			} else if os.Getenv("MYGO_PREVIEW_VERBOSE") != "" {
				fmt.Printf("%s  原地重建失败，改走重编译：%v\n", g.tag, err)
			}
			// fall through to the recompile path below
		}

		// Literal instrumentation before a compile: rewrite safe design-time
		// literals into runtime lookups and keep the manifest the hot path
		// compares against. A project this cannot analyze still builds
		// unchanged. This runs only on the compile path, never on the fast
		// value/comment paths above.
		// An editor prebuild that matches the saved sources exactly already
		// holds the compiled exe and the instrumented overlay: reuse both and
		// skip the whole compile. (Only on real changes and when hot values
		// are enabled, which is what the prebuilder produces.)
		usePrebuild := !first && !g.noValues
		var pre *prebuildEntry
		if usePrebuild {
			if pre = g.lookupPrebuild(); pre != nil {
				if err := g.adoptPrebuild(pre); err != nil {
					verbosef("values: prebuild adoption failed, rebuilding: %v", err)
					g.finishPrebuild(pre)
					pre = nil
				} else {
					_ = g.writeOverlay(g.instOverlay)
					verbosef("values: prebuild cache hit, skipping compile")
				}
			}
		}
		if pre == nil {
			if !g.noValues {
				if err := g.instrument(cfg); err != nil {
					g.instOverlay = nil
					g.manifest = nil
					g.instrumented = false
					_ = g.writeOverlay(g.baseOverlay)
				}
			} else {
				g.instOverlay = nil
				g.manifest = nil
				g.instrumented = false
				g.instStamp = ""
				_ = g.writeOverlay(g.baseOverlay)
			}
		}

		pushBuilding(cfg, true)
		t0 := time.Now()
		var built, out string
		var err error
		if pre != nil {
			built = pre.exe
		} else {
			built, out, err = g.build()
		}
		g.phase("编译", t0)
		// A build failure on instrumented code may be the instrumenter's
		// fault (an unusual construct the type-checker allowed but the
		// compiler rejects). Retry the same sources uninstrumented before
		// reporting; if that compiles, remember the source stamp and stay
		// plain until the sources change.
		if err != nil && g.instrumented && !g.noValues && pre == nil {
			verbosef("values: instrumented build failed, retrying uninstrumented: %v", err)
			g.instOverlay = nil
			g.manifest = nil
			g.instrumented = false
			if werr := g.writeOverlay(g.baseOverlay); werr == nil {
				t2 := time.Now()
				if b2, out2, err2 := g.build(); err2 == nil {
					built, out, err = b2, out2, nil
				} else {
					out = out + "\n" + out2
					err = err2
				}
				g.phase("编译.重试", t2)
			}
		}
		if err != nil {
			if strings.TrimSpace(out) == "" {
				out = err.Error() // the command failed before it printed anything
			}
			pushBuilding(cfg, false)
			pushBuildErr(cfg.baseURL(), clip(out, 4000))
			fmt.Printf("%s  build failed (last good build keeps serving):\n%s\n", g.tag, indent(clip(out, 1200)))
			fmt.Println(g.roundLine("本轮未完成", tRound))
			first = false
			continue
		}
		tail := time.Now()
		pushBuildErr(cfg.baseURL(), "")
		dumpState(cfg)
		fetchNavLog(cfg, g.navFile)
		g.phase("换进程.状态", tail)
		t = time.Now()
		g.stopChild()
		g.phase("换进程.停止", t)
		t = time.Now()
		if err := g.install(built); err != nil {
			pushBuilding(cfg, false)
			return err
		}
		g.phase("换进程.安装", t)
		t = time.Now()
		g.srcMu.Lock()
		g.preEpoch++
		g.srcMu.Unlock()
		if pre != nil {
			// Overlays were adopted and the binary is installed now; the
			// immutable cache directory is no longer needed.
			g.finishPrebuild(pre)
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
		g.phase("换进程.准备", t)
		tStart := time.Now()
		if err := cmd.Start(); err != nil {
			g.phase("换进程.start", tStart)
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
		g.phase("换进程.start", tStart)
		g.slowStartHint(time.Since(tStart))
		gone := g.setChild(cmd, stdinW)
		g.rememberApplied(roundContent)
		// Reap the host in the background: without a Wait(), ProcessState
		// stays nil forever and the supervisor's host-exited check never
		// fires — a crashed host left the tool waiting on a dead port while
		// the browser hammered it with SYN_SENT. The wake channel is the
		// same one the page's rebuild button uses, so the supervisor treats
		// the death as work and rebuilds.
		//
		// This goroutine owns cmd.Wait: nothing else may call it, and nothing
		// may read cmd.ProcessState while it runs.
		go func(cmd *exec.Cmd, gone chan struct{}) {
			cmd.Wait()
			close(gone)
			// Only an unexpected exit is work for the supervisor. stopChild
			// clears g.child before killing the old host for a rebuild; that
			// intentional exit must not queue a wake that makes the freshly
			// started host do a redundant reload (and bump reloads/state).
			g.mu.Lock()
			unexpected := g.child == cmd
			g.mu.Unlock()
			if unexpected {
				// Never drop a death notification because a stale wake is still
				// buffered: blocking send is fine (gone is already closed, so
				// stopChild does not wait for this goroutine), and the waiter
				// drains/ignores stale events until this current one arrives.
				g.wake <- wakeEvent{dead: gone}
			}
		}(cmd, gone)
		if first {
			first = false
			tw := time.Now()
			u := waitSession(g.session, 20*time.Second)
			g.phase("宿主启动", tw)
			if u != "" {
				cfg.setURL(u)
				// Reuse the port the OS handed out, so a rebuild does not move
				// the page the browser (or an editor webview) already shows.
				cfg.addr = strings.TrimSuffix(strings.TrimPrefix(u, "http://"), "/")
				// The generated entry was written before the OS assigned the
				// port. Rewrite it now with the real address: every rebuild
				// (and every speculative prebuild) then binds the same port
				// the browser already holds, instead of a fresh random one.
				te := time.Now()
				if err := g.rewriteEntry(cfg); err != nil {
					verbosef("entry rewrite after start: %v", err)
				}
				g.phase("换进程.入口", te)
				fmt.Printf("\n  %s预览地址  %s\n", g.tag, u)
				if cfg.tag == "" {
					fmt.Printf("  改动即生效；关闭这个窗口（Ctrl+C）预览就停止。\n\n")
				}
			} else {
				cfg.setURL(cfg.baseURL())
				fmt.Printf("\n  %s预览地址  %s  (未收到宿主的会话文件)\n\n", g.tag, cfg.getURL())
			}
			if cfg.open {
				go openBrowser(cfg.getURL())
			}
			if cfg.shots != "" {
				go func() {
					time.Sleep(1200 * time.Millisecond)
					if err := walkPages(cfg); err != nil {
						log.Printf("page walk: %v", err)
					}
				}()
			}
		} else {
			tw := time.Now()
			u := waitSession(g.session, 20*time.Second)
			g.phase("宿主启动", tw)
			// Do not report a rebuild as done before the replacement host is
			// actually serving: a queued host-exit wake would otherwise race
			// the next round and hit a socket that is not listening yet.
			if u == "" {
				fmt.Printf("%s  新宿主尚未写出会话文件（继续等待其就绪）\n", g.tag)
			}
		}
		pushBuilding(cfg, false)
		fmt.Println(g.roundLine("重建完成", tRound))
		verbosef("轮次明细 %s", g.timing.detailString())
	}
}

// waitWork blocks until a watched file changes or the page asks for a
// rebuild. waitWorkEvents is waitWork driven by filesystem events instead of
// a clock. Events are already debounced by the watcher, so there is no settle
// step. A host death needs no special case: the reaper signals the same wake
// channel, so a crashed host is treated as work and rebuilt.
func waitWorkEvents(root, tag string, wake <-chan wakeEvent, currentDead func() chan struct{}, w *sourceWatcher, dirty func() bool, rt *roundTimes) {
	changed := w.changed
	// Content polling is only a safety net behind fsnotify; it catches events
	// lost after startup (watch error/overflow, deleted directory) that would
	// otherwise leave the preview silent until some unrelated save.
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case ev := <-wake:
			if ev.dead != nil && currentDead != nil && ev.dead != currentDead() {
				continue // death of a host already replaced by the current build
			}
			fmt.Printf("%s  收到重建请求\n", tag)
			return
		case name := <-changed:
			// The watcher already let the write burst settle before handing
			// the change over. That wait is latency between the save and the
			// round, so it is timed like any other phase.
			rt.add("等待.防抖", w.debounce())
			fmt.Printf("%s  change in %s\n", tag, name)
			return
		case <-ticker.C:
			if dirty != nil && dirty() {
				fmt.Printf("%s  change detected by fallback scan\n", tag)
				return
			}
		}
	}
}

func waitWork(root, tag string, interval time.Duration, wake <-chan wakeEvent, currentDead func() chan struct{}, rt *roundTimes) {
	before := snapshot(watchFiles(root))
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		select {
		case ev := <-wake:
			if ev.dead != nil && currentDead != nil && ev.dead != currentDead() {
				continue
			}
			fmt.Printf("%s  收到重建请求\n", tag)
			return
		case <-tick.C:
			after := snapshot(watchFiles(root))
			if name := firstChange(before, after); name != "" {
				// Save-as often writes a file more than once (temp file +
				// rename). Wait for the writes to settle so one save is one
				// rebuild instead of two.
				ts := time.Now()
				settle(root, interval)
				rt.add("等待.静默", time.Since(ts))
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
	if len(after) == 0 {
		if len(before) == 0 {
			return ""
		}
		// Every watched file vanishing (a directory rename, branch switch) is
		// a change, not "no change". Callers use "" exclusively for equality.
		return "(all watched Go files removed)"
	}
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
// It compares content, not modification times: on NTFS a same-length overwrite
// can leave LastWriteTime where it was, and that is exactly the edit the
// in-place text patch handles. Stat is consulted first only to skip files
// that obviously did not change (cheap), never to conclude that one did not.
func (g *gen) sourcesChanged() bool {
	if g.built == nil {
		return true
	}
	if g.content == nil {
		return true
	}
	files := watchFiles(g.root)
	if len(files) != len(g.content) {
		return true
	}
	for _, f := range files {
		before, tracked := g.content[f]
		if !tracked {
			return true
		}
		// Compare bytes. mtime is not consulted: on NTFS an in-place overwrite
		// of the same length can leave LastWriteTime where it was, and that is
		// exactly the edit the in-place text patch exists for.
		now, err := os.ReadFile(f)
		if err != nil || !bytes.Equal(before, now) {
			return true
		}
	}
	return false
}

// sourcesChangedFrom is sourcesChanged answered from a snapshot that was
// just taken, so a round reads every source once instead of once per question.
func (g *gen) sourcesChangedFrom(now map[string][]byte) bool {
	if g.built == nil || g.content == nil {
		return true
	}
	if len(now) != len(g.content) {
		return true
	}
	for f, before := range g.content {
		b, ok := now[f]
		if !ok || !bytes.Equal(before, b) {
			return true
		}
	}
	return false
}

// rememberSources records the state a successful build was made from: file
// stamps (a cheap "unchanged" shortcut) and the sources themselves, so a
// one-word edit can be patched into the running image instead of recompiling
// even when its modification time did not move.
func (g *gen) rememberSources() {
	g.rememberApplied(g.sourcesSnapshot())
}

// slowStartHint explains, once, a slow first launch of a freshly installed
// exe. On Windows a real-time scanner checks every new executable image
// before it may run, and the preview writes one per rebuild.
func (g *gen) slowStartHint(d time.Duration) {
	if d < 600*time.Millisecond || g.startHintDone {
		return
	}
	g.startHintDone = true
	fmt.Printf("%s  新预览程序首次启动用了 %v：常见原因是安全软件在扫描新生成的 exe；把项目的 .mygopreview 与 Go 构建缓存（GOCACHE）加入实时防护排除项通常可消除\n",
		g.tag, d.Round(time.Millisecond))
}

// sourcesSnapshot reads every watched source now, as this generator sees it
// (a speculative clone reads its unsaved buffers).
func (g *gen) sourcesSnapshot() map[string][]byte {
	files := watchFiles(g.root)
	content := make(map[string][]byte, len(files))
	// Reading a thousand sources is disk-latency bound: a few readers at once
	// turn hundreds of milliseconds into tens.
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 16)
	for _, f := range files {
		wg.Add(1)
		go func(f string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			b, err := g.sourceBytes(f)
			if err != nil {
				return
			}
			mu.Lock()
			content[f] = b
			mu.Unlock()
		}(f)
	}
	wg.Wait()
	return content
}

func sameSourceContent(a, b map[string][]byte) bool {
	if len(a) != len(b) {
		return false
	}
	for path, av := range a {
		if bv, ok := b[path]; !ok || !bytes.Equal(av, bv) {
			return false
		}
	}
	return true
}

// rememberApplied records a snapshot whose change was applied (or compiled):
// its stamps and its content, so the next comparison starts from it.
func (g *gen) rememberApplied(content map[string][]byte) {
	g.content = content
	files := watchFiles(g.root)
	g.built = snapshot(files)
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
		if r.Method != http.MethodPost {
			// The host calls this with POST (its /api/rebuild forwards); a
			// stray GET is not a rebuild order.
			http.Error(rw, "POST only", http.StatusMethodNotAllowed)
			return
		}
		select {
		case g.wake <- wakeEvent{}:
		default:
		}
		rw.Header().Set("Content-Type", "application/json")
		fmt.Fprint(rw, `{"ok":true}`)
	})
	// /buffer receives unsaved editor buffer text from the extension. A
	// speculative build is scheduled onto a temporary clone; nothing is
	// compiled into or written under the user's source tree.
	mux.HandleFunc("/buffer", func(rw http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(rw, "POST only", http.StatusMethodNotAllowed)
			return
		}
		if ct := strings.ToLower(r.Header.Get("Content-Type")); !strings.HasPrefix(ct, "application/json") {
			http.Error(rw, "Content-Type: application/json required", http.StatusUnsupportedMediaType)
			return
		}
		r.Body = http.MaxBytesReader(rw, r.Body, 4<<20)
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(rw, err.Error(), 413)
			return
		}
		file, text, clear, err := parseBufferRequest(body)
		if err != nil {
			http.Error(rw, err.Error(), 400)
			return
		}
		if err := g.offerBuffer(file, text, clear); err != nil {
			http.Error(rw, err.Error(), 400)
			return
		}
		rw.Header().Set("Content-Type", "application/json")
		fmt.Fprint(rw, `{"ok":true}`)
	})
	go http.Serve(ln, mux)
	return "http://" + ln.Addr().String()
}

// pushBuilding tells the running host that a compile is underway.
func pushBuilding(cfg *config, on bool) {
	url := cfg.getURL()
	if url == "" {
		return
	}
	body, _ := json.Marshal(map[string]bool{"building": on})
	resp, err := httpClient.Post(strings.TrimSuffix(url, "/")+"/api/building", "application/json", strings.NewReader(string(body)))
	if err == nil {
		resp.Body.Close()
	}
}

// dumpState asks the running host to save the app's state, so the build that
// replaces it can pick up where it left off (only for apps implementing
// StateSaver).
func dumpState(cfg *config) {
	url := cfg.getURL()
	if url == "" {
		return
	}
	resp, err := httpClient.Post(strings.TrimSuffix(url, "/")+"/api/dump", "application/json", nil)
	if err != nil {
		return
	}
	resp.Body.Close()
}

// fetchNavLog takes the running host's navigation log and writes it where the
// next host will replay it (hostlib's NavFile, consumed once like StateFile).
// Best effort in both directions: a host without a log (first run) or a
// failed write simply means the next preview starts at the home page, as it
// always has.
func fetchNavLog(cfg *config, navFile string) {
	verbose := os.Getenv("MYGO_PREVIEW_VERBOSE") != ""
	url := cfg.getURL()
	if url == "" || navFile == "" {
		if verbose {
			fmt.Printf("navlog: skip (url=%q navFile=%q)\n", url, navFile)
		}
		return
	}
	resp, err := httpClient.Get(strings.TrimSuffix(url, "/") + "/api/navlog")
	if err != nil {
		if verbose {
			fmt.Printf("navlog: GET failed: %v\n", err)
		}
		return
	}
	defer resp.Body.Close()
	var out struct {
		Labels []string `json:"labels"`
	}
	json.NewDecoder(resp.Body).Decode(&out)
	// The view the designer switched to by name (editor cursor): restored
	// exactly on the next host, ahead of the label replay.
	var viewName string
	if sr, err := httpClient.Get(strings.TrimSuffix(url, "/") + "/api/stats"); err == nil {
		var st struct {
			View string `json:"view"`
		}
		json.NewDecoder(sr.Body).Decode(&st)
		sr.Body.Close()
		viewName = st.View
	}
	if len(out.Labels) == 0 && viewName == "" {
		if verbose {
			fmt.Printf("navlog: host returned nothing to remember\n")
		}
		return
	}
	body, _ := json.Marshal(map[string]any{"labels": out.Labels, "view": viewName})
	tmp := navFile + ".tmp"
	if err := os.WriteFile(tmp, body, 0o644); err != nil {
		if verbose {
			fmt.Printf("navlog: write failed: %v\n", err)
		}
		return
	}
	if err := os.Rename(tmp, navFile); err != nil {
		if verbose {
			fmt.Printf("navlog: rename failed: %v\n", err)
		}
		return
	}
	if verbose {
		fmt.Printf("navlog: saved %d label(s), view %q\n", len(out.Labels), viewName)
	}
}

// patchText asks the host to rewrite a changed literal in its own image.
func patchText(cfg *config, oldText, newText string) (int, time.Duration, error) {
	body, _ := json.Marshal(map[string]any{
		"pairs": []map[string]string{{"old": oldText, "new": newText}},
	})
	url := cfg.getURL()
	if url == "" {
		return 0, 0, fmt.Errorf("no host running")
	}
	resp, err := httpClient.Post(strings.TrimSuffix(url, "/")+"/api/patchtext", "application/json", bytes.NewReader(body))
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

// applyValues sends a new runtime value table to the running host and
// reports how many values it applied and the in-host view rebuild time.
func applyValues(cfg *config, updates []valueUpdate) (time.Duration, int, error) {
	if cfg.getURL() == "" {
		return 0, 0, fmt.Errorf("no running host")
	}
	epoch := nextValueEpoch()
	body, _ := json.Marshal(map[string]any{
		"epoch":  epoch,
		"values": updates,
	})
	resp, err := httpClient.Post(strings.TrimSuffix(cfg.baseURL(), "/")+"/api/values", "application/json", bytes.NewReader(body))
	if err != nil {
		return 0, 0, err
	}
	defer resp.Body.Close()
	var out struct {
		OK       bool    `json:"ok"`
		Stale    bool    `json:"stale"`
		Epoch    int64   `json:"epoch"`
		Count    int     `json:"count"`
		ReloadMS float64 `json:"reloadMs"`
		Reason   string  `json:"reason"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return 0, 0, err
	}
	if !out.OK {
		return 0, 0, fmt.Errorf("%s", out.Reason)
	}
	if out.Stale && out.Epoch == epoch && out.Epoch != 0 {
		// Retry of a request whose response was lost: the host already applied
		// this exact epoch, so this is an idempotent success.
		return 0, len(updates), nil
	}
	if out.Stale || (out.Epoch != 0 && out.Epoch != epoch) {
		return 0, 0, fmt.Errorf("host rejected stale value epoch (wanted %d, has %d)", epoch, out.Epoch)
	}
	return time.Duration(out.ReloadMS * float64(time.Millisecond)), out.Count, nil
}

// applyValueFastPath handles a literal-only save (or a comment/whitespace-only
// save) before the expensive setup pass. It reports true when the round is
// complete and the supervisor should continue with the next round.
func (g *gen) applyValueFastPath(cfg *config, roundContent map[string][]byte) bool {
	updates, changed, ok, snap := g.valueOnlyChanges(roundContent)
	if !ok {
		return false
	}
	if !changed {
		g.rememberApplied(snap)
		fmt.Printf("%s  仅注释或空白变化，无需编译（整轮 %v）\n", g.tag, g.timing.total().Round(time.Millisecond))
		return true
	}
	// Record the exact bytes the comparison consumed, not a fresh read taken
	// after the request: a save landing in between must stay a change for the
	// next round.
	if d, n, err := applyValues(cfg, updates); err == nil {
		g.rememberApplied(snap)
		fmt.Printf("%s  设计值已热更新（%d 处）宿主 %v，整轮 %v，未重编译\n", g.tag, n, d.Round(time.Millisecond), g.timing.total().Round(time.Millisecond))
		return true
	} else if os.Getenv("MYGO_PREVIEW_VERBOSE") != "" {
		fmt.Printf("%s  值热更新失败，改走重编译：%v\n", g.tag, err)
	}
	return false
}

var valueEpoch atomic.Int64

// nextValueEpoch is strictly increasing even if the wall clock goes backwards
// or the timer resolution is coarse: accepting an equal-epoch stale response
// as idempotent success is only safe if no later request can reuse that epoch.
func nextValueEpoch() int64 {
	for {
		old := valueEpoch.Load()
		n := time.Now().UnixNano()
		if n <= old {
			n = old + 1
		}
		if valueEpoch.CompareAndSwap(old, n) {
			return n
		}
	}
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

// setChild records the running host so an interrupt can stop it, and returns
// the channel the reaper closes once the process is collected.
func (g *gen) setChild(cmd *exec.Cmd, parentEnd *os.File) chan struct{} {
	gone := make(chan struct{})
	g.mu.Lock()
	g.child, g.childGone, g.parentEnd = cmd, gone, parentEnd
	g.mu.Unlock()
	return gone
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
		// A 20 ms poll keeps up to 100 ms of quantisation out of the measured
		// and the perceived host start.
		time.Sleep(20 * time.Millisecond)
	}
	return ""
}

// hostAlive reports whether the recorded host process is still running.
// The reaper owns cmd.Wait, so liveness comes from its channel rather than
// from reading cmd.ProcessState underneath it (a data race) — and the old
// two-step childNow() != nil && childNow().ProcessState == nil check could
// also panic when the signal handler nilled the child in between.
func (g *gen) hostAlive() bool {
	g.mu.Lock()
	cmd, gone := g.child, g.childGone
	g.mu.Unlock()
	if cmd == nil || gone == nil {
		return false
	}
	select {
	case <-gone:
		return false
	default:
		return true
	}
}

func (g *gen) currentGone() chan struct{} {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.childGone
}

// stopChild kills the running host, if any. The reaper owns cmd.Wait, so
// this only kills and then gives it a moment to collect the process: on
// Windows the exe stays locked until the child is fully gone, and the next
// step renames a fresh build over it.
func (g *gen) stopChild() {
	g.mu.Lock()
	cmd, end, gone := g.child, g.parentEnd, g.childGone
	g.child, g.childGone, g.parentEnd = nil, nil, nil
	g.mu.Unlock()
	if cmd != nil && cmd.Process != nil {
		cmd.Process.Kill()
	}
	if end != nil {
		end.Close()
	}
	if gone != nil {
		select {
		case <-gone:
		case <-time.After(2 * time.Second):
		}
	}
}

// watchInterrupts makes Ctrl+C leave nothing behind: without this the host
// child outlives the tool and holds the port (and the exe) on Windows.
func (g *gen) watchInterrupts() {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-ch
		g.stopPrebuild()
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

type stamp struct {
	path string
	mt   time.Time
	size int64
}

func snapshot(files []string) []stamp {
	var s []stamp
	for _, f := range files {
		if fi, err := os.Stat(f); err == nil {
			s = append(s, stamp{path: f, mt: fi.ModTime(), size: fi.Size()})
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
		base := info.Name()
		if strings.HasSuffix(base, ".go") && !strings.HasSuffix(base, "_test.go") &&
			!strings.HasPrefix(base, ".") && !strings.HasPrefix(base, "_") {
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
