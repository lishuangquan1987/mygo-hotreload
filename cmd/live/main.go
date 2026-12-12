// Command live is a gopls-shaped preview server for mygo native-UI projects.
//
//	golive [flags] [project-dir]
//
// The shape it copies from gopls is not the compiler — it is the lifecycle:
//
//   - one resident process owns the door (the browser-facing port) for the
//     whole session; the renderer behind it is swappable,
//   - file changes arrive as events (fsnotify), not as a polling loop,
//   - work is done ahead of time (files change -> warm build) and applied on
//     demand (press r -> swap), so the visible switch costs one process start,
//   - what the browser keeps (connection, scroll, focus) survives every swap,
//     because the connection terminates in this process, not in the renderer,
//   - every result is pushed over one SSE stream instead of being polled.
//
// What it cannot copy: gopls never runs your program, it only type-checks it,
// so it can substitute data. Go compiles to machine code, so a logic change
// still has to be compiled and the process still replaced — but that gap is
// now the only cost, and it is hidden behind a keypress.
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
)

type config struct {
	dir     string
	view    string
	pkgDir  string // directory of the package holding the view
	addr    string // the port this process owns for the whole session
	theme   string
	hostPkg string
	open    bool
	auto    bool // apply warm builds automatically instead of waiting for r
	width   float64
	height  float64
}

func main() {
	log.SetFlags(log.Ltime | log.Lmicroseconds)
	cfg := &config{}
	flag.StringVar(&cfg.view, "view", "", "view function name (default: scan for `func Xxx()` building ui.*)")
	flag.StringVar(&cfg.addr, "addr", "127.0.0.1:5180", "address the preview server owns")
	flag.StringVar(&cfg.theme, "theme", "theme.json", "theme file: a change hot-rebuilds the view in ~4ms, no recompile")
	flag.StringVar(&cfg.hostPkg, "hostlib", "github.com/lishuangquan1987/mygo-hotreload/hostlib", "hostlib import path")
	flag.BoolVar(&cfg.open, "open", true, "open the browser on start")
	flag.BoolVar(&cfg.auto, "auto", false, "apply warm builds automatically (default: wait for r)")
	flag.Float64Var(&cfg.width, "w", 900, "window width in DIPs")
	flag.Float64Var(&cfg.height, "h", 620, "window height in DIPs")
	flag.Parse()

	cfg.dir = "."
	if flag.NArg() > 0 {
		cfg.dir = flag.Arg(0)
	}
	abs, err := filepath.Abs(cfg.dir)
	if err != nil {
		fatal("resolve project dir: %v", err)
	}
	cfg.dir = abs
	if _, err := os.Stat(filepath.Join(cfg.dir, "go.mod")); err != nil {
		fatal("%s is not a Go module (no go.mod)", abs)
	}

	vs, err := findViews(cfg)
	if err != nil {
		fatal("%v\n  (a view is an exported no-arg function building ui.* elements in a non-main package; pass -view <Name>)", err)
	}
	cfg.pkgDir, cfg.view = vs.dir, vs.names[0]
	fmt.Printf("golive: %s\n  package %s (%s)\n  views   %s\n",
		abs, vs.pkg, relToModule(cfg, vs.dir), strings.Join(vs.names, ", "))

	if err := generateWrapper(cfg, vs.pkg, vs.names); err != nil {
		fatal("generate wrapper: %v", err)
	}
	if err := wireHostlib(cfg); err != nil {
		fatal("go.mod: %v", err)
	}

	if err := newServer(cfg, vs.names).Run(); err != nil {
		fatal("%v", err)
	}
}

func fatal(f string, a ...any) {
	fmt.Fprintf(os.Stderr, "golive: "+f+"\n", a...)
	os.Exit(1)
}
