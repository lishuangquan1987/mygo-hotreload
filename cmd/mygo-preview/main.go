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
	"encoding/json"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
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
	titleSet bool // -title explicitly supplied: never overwrite from main.go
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
	// noValues disables literal instrumentation (-hotvalues=false).
	noValues bool
}

// urlMu guards config.url: the workspace opener goroutine (runWorkspace)
// reads it while each project's supervisor writes it, and a string field is
// not safe to touch from two goroutines. A package-level mutex instead of a
// field keeps config copyable by value.
var urlMu sync.Mutex

// setURL records where the running host listens.
func (c *config) setURL(u string) {
	urlMu.Lock()
	c.url = u
	urlMu.Unlock()
}

// getURL reports where the running host listens ("" when unknown yet).
func (c *config) getURL() string {
	urlMu.Lock()
	defer urlMu.Unlock()
	return c.url
}

// baseURL is where the running preview can be reached.
func (c *config) baseURL() string {
	if u := c.getURL(); u != "" {
		return u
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
	flag.BoolVar(&noValuesFlag, "hotvalues", true, "rewrite safe literals for runtime value swaps (disable to compare builds)")
	flag.StringVar(&cfg.shots, "shots", "", "capture a PNG per page into this dir after startup")
	flag.StringVar(&cfg.pages, "pages", "", "comma-separated labels to click for -shots (e.g. \"Button,Card\")")
	flag.Float64Var(&widthFlag, "w", 0, "window width in DIPs (default: the app's WindowOptions)")
	flag.Float64Var(&heightFlag, "h", 0, "window height in DIPs (default: the app's WindowOptions)")
	flag.StringVar(&cfg.title, "title", "", "window title shown in the browser (default: the app's)")
	flag.BoolVar(&listViews, "list", false, "list every previewable view as JSON and exit (for editor plugins)")
	flag.StringVar(&atFile, "at", "", "`at FILE LINE`: switch the running preview to the view containing that line")
	flag.IntVar(&atLine, "line", 0, "the line for -at")
	flag.Parse()
	cfg.noValues = !noValuesFlag
	cfg.titleSet = cfg.title != ""

	// `mygo-preview -at FILE -line N`: the editor's cursor sits inside some
	// view function; resolve which one and switch the running preview to it.
	// The preview must already be running (its session.json names the port);
	// this command never compiles anything, so it is fast enough to bind to a
	// key.
	if atFile != "" {
		runAt(atFile, atLine)
		return
	}

	dirs := flag.Args()
	if len(dirs) == 0 {
		dirs = []string{"."}
	}

	if listViews {
		runListViews(dirs)
		return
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
				if u := jobs[0].cfg.getURL(); u != "" {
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
	noValuesFlag bool
	widthFlag    float64
	heightFlag   float64
	listViews    bool
	// -at/-line drive the `at` command: switch the running preview to the
	// view under the editor's cursor (see runAt).
	atFile string
	atLine int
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

// viewEntry is one line of -list output: what a plugin needs to map "the file
// I am editing" to "the view to preview". File is the absolute path of the
// file declaring the view, so the mapping is a plain lookup.
type viewEntry struct {
	Name   string `json:"name"` // e.g. mygo-antdesign/samples/button.Basic
	Pkg    string `json:"pkg"`  // package directory, absolute
	File   string `json:"file"` // declaring file, absolute
	Line   int    `json:"line"` // the `func` declaration line: an editor can jump straight to it
	Kind   string `json:"kind"` // "func" | "method"
	IsMain bool   `json:"isMain"`
	Recv   string `json:"recv,omitempty"` // receiver type for method views
	// Key is the Options.Views key the host actually registers for this view
	// when the directory passed to -list is previewed. Empty when the view
	// is not switchable through /api/view (non-root receiver, collision, or
	// no previewable app package).
	Key string `json:"key,omitempty"`
}

func listViewKey(pkgDir, kind, recv, name string) string {
	return pkgDir + "\x00" + kind + "\x00" + recv + "\x00" + name
}

// runListViews prints every view the tool can preview in the given projects.
// It reuses the same detection rules as a real preview, so what it lists is
// what `-pkg … -view …` accepts.
func runListViews(dirs []string) {
	if len(dirs) == 0 {
		dirs = []string{"."}
	}
	var out []viewEntry
	for _, d := range dirs {
		abs, err := filepath.Abs(d)
		if err != nil {
			continue
		}
		root, modPath, err := moduleOf(abs)
		if err != nil {
			continue
		}
		// The host registry is relative to the selected app package. Reproduce
		// its exact keys (root funcs/methods plus cross-package aliases and
		// collisions) instead of making editors re-implement the naming.
		keyFor := map[string]string{}
		if p, perr := findProject(root, modPath, ""); perr == nil {
			rootRecv := ""
			if p.view.Kind == "method" {
				rootRecv = p.view.Recv
			}
			seen := map[string]bool{}
			for _, v := range p.allViews(p.refreshParsed(nil)) {
				var key string
				switch {
				case v.Kind == "func":
					key = v.Name
				case v.Recv == rootRecv:
					key = v.Recv + "." + v.Name
				}
				if key == "" || seen[key] {
					continue
				}
				seen[key] = true
				keyFor[listViewKey(p.pkgDir, v.Kind, v.Recv, v.Name)] = key
			}
			for _, cv := range collectCrossViews(root, p.path, p.pkgDir) {
				if seen[cv.Name] {
					continue
				}
				seen[cv.Name] = true
				keyFor[listViewKey(cv.Dir, "func", "", cv.Func)] = cv.Name
			}
		}
		filepath.WalkDir(root, func(path string, dent fs.DirEntry, err error) error {
			if err != nil || !dent.IsDir() {
				return nil
			}
			if path != root {
				name := dent.Name()
				if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
					return filepath.SkipDir
				}
				switch name {
				case "vendor", "node_modules", "testdata", "bin", "dist":
					return filepath.SkipDir
				}
			}
			if !importsMygoUI(path) {
				return nil
			}
			files, err := packageFiles(path)
			if err != nil || len(files) == 0 {
				return nil
			}
			fset := token.NewFileSet()
			var pkgName string
			var isMain bool
			var parsed [](*ast.File)
			for _, f := range files {
				af, ferr := parser.ParseFile(fset, f, nil, parser.SkipObjectResolution)
				if ferr != nil {
					continue
				}
				if pkgName == "" {
					pkgName = af.Name.Name
				}
				if af.Name.Name == "main" {
					isMain = true
				}
				if af.Name.Name == pkgName {
					parsed = append(parsed, af)
				}
			}
			for i, af := range parsed {
				for _, decl := range af.Decls {
					fn, ok := decl.(*ast.FuncDecl)
					if !ok {
						continue
					}
					v, ok := viewInfoFor(af, fn)
					if !ok {
						continue
					}
					pkgPath := modPath
					if rel, rerr := filepath.Rel(root, path); rerr == nil && rel != "." {
						pkgPath += "/" + filepath.ToSlash(rel)
					}
					entry := viewEntry{
						Name:   pkgPath + "." + fn.Name.Name,
						Pkg:    path,
						File:   files[findFileIndex(files, fset, af)],
						Line:   fset.Position(fn.Pos()).Line,
						Kind:   v.Kind,
						IsMain: isMain,
						Recv:   v.Recv,
					}
					entry.Key = keyFor[listViewKey(path, v.Kind, v.Recv, fn.Name.Name)]
					out = append(out, entry)
					_ = i
				}
			}
			return nil
		})
	}
	if out == nil {
		out = []viewEntry{}
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

// findFileIndex maps a parsed file back to its path in the input list.
func findFileIndex(files []string, fset *token.FileSet, af *ast.File) int {
	pos := fset.Position(af.Pos())
	for i, f := range files {
		if f == pos.Filename {
			return i
		}
	}
	return 0
}
