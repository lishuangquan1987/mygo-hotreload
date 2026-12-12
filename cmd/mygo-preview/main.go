// Command mygo-preview previews a mygo native-UI project in a browser while
// you design it: no app bundle, no window server, no full build of the app.
//
//	mygo-preview [flags] [project-dir]
//
// It points at any mygo project — a package main window app, or a library of
// views — and serves its real UI, rendered headlessly by ui.Tester on the CPU,
// with clicks, drags, wheel and keyboard wired straight into the element tree.
// Saving a .go file rebuilds just that package and restarts the host with the
// previous build still serving until the new one links; saving the theme file
// rebuilds the view tree in place in milliseconds, keeping all state.
//
// The project is never modified. Everything the preview needs lives in
// .mygopreview/, a dot directory the go tool ignores:
//
//	.mygopreview/preview.mod    the project's go.mod + the vendored host
//	.mygopreview/hostlib/       a private copy of the host, with the driver
//	                            matching this project's mygo generation
//	.mygopreview/app/           generated entry + rewritten main.go (overlay)
//	.mygopreview/overlay.json   go build -overlay payload
//
// A package main project is previewed without copying its sources: the entry
// file is injected and its own main.go rewritten through the overlay, so the
// package keeps its imports, its internal packages and its build tags.
package main

import (
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type config struct {
	dir      string
	root     string
	modPath  string
	mode     string
	view     string
	pkg      string
	addr     string
	theme    string
	hostPkg  string
	open     bool
	interval time.Duration
	width    float32
	height   float32
	title    string
	sizeSet  bool
	shots    string
	pages    string

	mygoGen     mygoGen
	mygoVersion string
	mainInfo    mainInfo

	// session is the file the host writes when it starts (URL, size, pid),
	// and url is what it reported — needed when -addr asked the OS for a port.
	session string
	url     string

	// control is the tool's own endpoint the host calls to request a rebuild.
	control string
	// project names this preview in the switcher; registry is the directory
	// every preview on the machine publishes itself into.
	project  string
	registry string
	// tag prefixes log lines when several projects are previewed at once.
	tag string
}

// baseURL is where the running preview can be reached.
func (c *config) baseURL() string {
	if c.url != "" {
		return c.url
	}
	return "http://" + c.addr
}

var httpClient = http.Client{Timeout: 10 * time.Second}

func main() {
	cfg := &config{interval: 150 * time.Millisecond}
	flag.StringVar(&cfg.mode, "mode", "auto", "auto | lib (always wrap the view in a generated main) | design (interpret the source, no build)")
	flag.StringVar(&cfg.view, "view", "", "view function or method name (default: detect)")
	flag.StringVar(&cfg.pkg, "pkg", "", "package directory to preview (default: the module's app package)")
	flag.StringVar(&cfg.addr, "addr", "127.0.0.1:5180", "listen address")
	flag.StringVar(&cfg.theme, "theme", "", "theme/config file to watch for in-place hot rebuilds (relative to the project)")
	flag.StringVar(&cfg.hostPkg, "hostlib", hostPkgDefault, "host package path (kept in the generated modfile)")
	flag.BoolVar(&cfg.open, "open", true, "open the browser automatically")
	flag.StringVar(&cfg.shots, "shots", "", "capture a PNG per page into this dir after startup")
	flag.StringVar(&cfg.pages, "pages", "", "comma-separated labels to click for -shots (e.g. \"Button,Card\")")
	flag.Float64Var(&widthFlag, "w", 0, "window width in DIPs (default: the app's WindowOptions)")
	flag.Float64Var(&heightFlag, "h", 0, "window height in DIPs (default: the app's WindowOptions)")
	flag.StringVar(&cfg.title, "title", "", "window title shown in the browser (default: the app's)")
	flag.Parse()

	dirs := flag.Args()
	if len(dirs) == 0 {
		dirs = []string{"."}
	}
	multi := len(dirs) > 1
	cfg.registry = registryDir()
	if multi {
		// Per-project view selection does not exist: each project finds its own.
		if cfg.pkg != "" || cfg.view != "" {
			fmt.Fprintln(os.Stderr, "mygo-preview: -pkg/-view apply to a single project; ignoring them")
		}
		if cfg.shots != "" {
			fmt.Fprintln(os.Stderr, "mygo-preview: -shots needs one project; ignoring it")
		}
	}

	var jobs []job
	for i, d := range dirs {
		c := *cfg
		abs, err := filepath.Abs(d)
		if err != nil {
			fatal("resolve %s: %v", d, err)
		}
		c.dir = abs
		root, modPath, err := moduleOf(abs)
		if err != nil {
			fatal("%v", err)
		}
		c.root, c.modPath = root, modPath
		if c.theme != "" && !filepath.IsAbs(c.theme) {
			c.theme = filepath.Join(root, c.theme)
		}
		if multi {
			c.addr = nextAddr(cfg.addr, i)
			c.pkg, c.view, c.shots, c.pages = "", "", "", ""
			c.open = false
			c.tag = "[" + projectName(&c, filepath.Base(abs)) + "] "
		}
		p, err := findProject(c.root, c.modPath, c.pkg)
		if err != nil {
			fatal("%v", err)
		}
		c.project = projectName(&c, filepath.Base(p.pkgDir))
		jobs = append(jobs, job{cfg: &c, proj: p})
	}

	if len(jobs) == 1 {
		runOne(jobs[0])
		return
	}
	runWorkspace(jobs, cfg)
}

// job is one project to preview: its own config, module and view.
type job struct {
	cfg  *config
	proj *project
}

// runOne previews a single project and blocks.
func runOne(j job) {
	if j.cfg.mode == "design" {
		runDesign(j.cfg, j.proj)
		return
	}
	if j.cfg.mode == "lib" {
		j.proj.isMain = false
	}
	if j.cfg.mode != "lib" && j.proj.isMain && j.proj.mainFile != "" {
		if err := runApp(j.cfg, j.proj); err != nil {
			fatal("%v", err)
		}
		return
	}
	if err := runLibrary(j.cfg, j.proj); err != nil {
		fatal("%v", err)
	}
}

// runWorkspace previews several projects at once: one supervisor per project,
// each with its own .mygopreview/, build and port. They register themselves,
// so every preview page lists the others in its project switcher.
func runWorkspace(jobs []job, cfg *config) {
	fmt.Printf("mygo-preview: %d projects\n", len(jobs))
	var wg sync.WaitGroup
	var mu sync.Mutex
	failed := 0
	for _, j := range jobs {
		j := j
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := startOne(j); err != nil {
				mu.Lock()
				failed++
				f := failed
				mu.Unlock()
				fmt.Fprintf(os.Stderr, "%sstopped: %v\n", j.cfg.tag, err)
				if f == len(jobs) {
					os.Exit(1)
				}
			}
		}()
	}
	if cfg.open {
		go func() {
			// Open the first project to come up; the switcher carries the rest.
			for i := 0; i < 240; i++ {
				time.Sleep(250 * time.Millisecond)
				if u := jobs[0].cfg.url; u != "" {
					openBrowser(u)
					return
				}
			}
		}()
	}
	wg.Wait()
}

// startOne is runOne without the fatal exits, for the multi-project case.
func startOne(j job) error {
	applySize(j.cfg)
	if j.cfg.mode == "design" {
		runDesign(j.cfg, j.proj)
		return nil
	}
	if j.cfg.mode == "lib" {
		j.proj.isMain = false
	}
	if j.cfg.mode != "lib" && j.proj.isMain && j.proj.mainFile != "" {
		return runApp(j.cfg, j.proj)
	}
	return runLibrary(j.cfg, j.proj)
}

// projectName is how a project appears in the switcher: module base plus the
// package, when the preview is not the module root.
func projectName(cfg *config, fallback string) string {
	base := cfg.modPath
	if i := strings.LastIndexByte(base, '/'); i >= 0 {
		base = base[i+1:]
	}
	if base == "" {
		base = fallback
	}
	rel, err := filepath.Rel(cfg.root, cfg.dir)
	if err == nil && rel != "." {
		base += "/" + filepath.ToSlash(rel)
	}
	return base
}

// nextAddr gives each project in a workspace its own port: the base port plus
// its index, or an OS-assigned one when the base asked for :0.
func nextAddr(addr string, i int) string {
	if i == 0 {
		return addr
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	n, err := strconv.Atoi(port)
	if err != nil || n == 0 {
		return addr
	}
	return net.JoinHostPort(host, strconv.Itoa(n+i))
}

// registryDir is where every preview on this machine publishes itself.
func registryDir() string {
	if d := os.Getenv("MYGO_PREVIEW_REGISTRY"); d != "" {
		return d
	}
	base, err := os.UserCacheDir()
	if err != nil {
		base = os.TempDir()
	}
	return filepath.Join(base, "mygo-preview", "previews")
}

var (
	widthFlag  float64
	heightFlag float64
)

// applySize resolves the preview size: flags win, then the app's own
// WindowOptions (filled in by setup), then a neutral default.
func applySize(cfg *config) {
	cfg.sizeSet = widthFlag > 0 || heightFlag > 0
	cfg.width, cfg.height = 900, 620
	if widthFlag > 0 {
		cfg.width = float32(widthFlag)
	}
	if heightFlag > 0 {
		cfg.height = float32(heightFlag)
	}
}

// runLibrary previews a package that is not a main package: the generated
// entry imports it, so no overlay is involved.
func runLibrary(cfg *config, p *project) error {
	applySize(cfg)
	g := newGen(cfg.root, cfg.hostPkg)
	g.proj, g.tag = p, cfg.tag
	if cfg.view != "" {
		p.view.Name = cfg.view
	}
	if _, _, err := viewExpr(p, "view."); err != nil {
		return err
	}
	if err := g.setup(cfg, p); err != nil {
		return err
	}
	fmt.Printf("%smygo-preview: %s (%s)\n", cfg.tag, p.pkgDir, relTo(cfg.root, p.pkgDir))
	fmt.Printf("%s  view:      %s   (mygo %s API)\n", cfg.tag, p.view.String(), cfg.mygoGen)
	fmt.Printf("%s  entry:     %s\n", cfg.tag, relTo(cfg.root, filepath.Join(g.dir, "lib", "main.go")))
	fmt.Printf("%s  window:    %gx%g DIP   %q\n", cfg.tag, cfg.width, cfg.height, cfg.title)
	return g.supervise(cfg)
}

func fatal(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "mygo-preview: "+format+"\n", a...)
	os.Exit(1)
}
