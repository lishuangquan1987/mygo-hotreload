// Command mygo-preview turns any mygo native-UI project into a live browser
// preview without touching its source:
//
//	mygo-preview [flags] [project-dir]
//
// What it does:
//
//  1. scans the project for the view function (an exported no-arg function
//     that builds ui.* elements) 鈥?pass -view to pick one explicitly,
//  2. generates mygopreview/main.go, a wrapper importing the view's package
//     and hostlib (the preview runtime),
//  3. wires hostlib into the project's go.mod 鈥?via a replace to the tool's
//     source checkout when available, otherwise by vendoring a copy of
//     hostlib into mygopreview/hostlib so a compiled exe needs nothing else,
//  4. builds and runs the wrapper, opening the preview in the browser,
//  5. watches the project's .go files: a change rebuilds and restarts the
//     wrapper (~1s); a build error is pushed to the browser banner and the
//     last good build keeps serving,
//  6. watches the theme file: a change hot-rebuilds the view tree inside the
//     running host 鈥?signals survive, no recompile (~4ms).
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

type config struct {
	dir      string
	view     string
	pkgDir   string // directory of the package containing the view
	addr     string
	theme    string
	hostPkg  string
	open     bool
	interval time.Duration
}

var (
	// an exported (or method-less) no-arg function declaration
	funcRe = regexp.MustCompile(`(?m)^func\s+([A-Z]\w*)\s*\(\s*\)\s*\{`)
)

func main() {
	cfg := &config{interval: 250 * time.Millisecond}
	flag.StringVar(&cfg.view, "view", "", "view function name, e.g. AppView (default: scan for it)")
	flag.StringVar(&cfg.addr, "addr", "127.0.0.1:5180", "preview listen address")
	flag.StringVar(&cfg.theme, "theme", "theme.json", "theme file to watch for hot rebuilds (relative to project)")
	flag.StringVar(&cfg.hostPkg, "hostlib", "github.com/lishuangquan1987/mygo-hotreload/hostlib", "hostlib import path")
	flag.BoolVar(&cfg.open, "open", true, "open the browser automatically")
	flag.Parse()

	cfg.dir = "."
	if flag.NArg() > 0 {
		cfg.dir = flag.Arg(0)
	}
	abs, err := filepath.Abs(cfg.dir)
	if err != nil {
		fatal("resolve project dir: %v", err)
	}
	traceFile, _ = os.Create("mygo-preview-trace.txt")
	cfg.dir = abs
	if _, err := os.Stat(filepath.Join(cfg.dir, "go.mod")); err != nil {
		fatal("%s is not a Go module (no go.mod) 鈥?run inside your mygo project", abs)
	}

	pkgDir, pkgName, view, err := findView(cfg)
	if err != nil {
		fatal("%v\n  (the view must be an exported no-arg function building ui.* elements in a non-main package; or pass -view <Name>)", err)
	}
	cfg.pkgDir, cfg.view = pkgDir, view
	fmt.Printf("mygo-preview: project %s\n  view: %s.%s (%s)\n",
		abs, pkgName, view, relToModule(cfg, pkgDir))

	if err := generateWrapper(cfg, pkgName); err != nil {
		fatal("generate wrapper: %v", err)
	}
	if err := wireHostlib(cfg); err != nil {
		fatal("go.mod: %v", err)
	}
	if err := supervise(cfg); err != nil {
		fatal("%v", err)
	}
}

var traceFile *os.File

func trace(msg string) {
	if traceFile == nil {
		return
	}
	traceFile.WriteString(time.Now().Format("15:04:05.000") + " " + msg + "\n")
	traceFile.Sync()
}

func fatal(f string, a ...any) {
	fmt.Fprintf(os.Stderr, "mygo-preview: "+f+"\n", a...)
	os.Exit(1)
}

// findView walks the module (skipping the wrapper dir) for an exported
// no-arg function whose body builds ui.* elements, in a non-main package.
func findView(cfg *config) (dir, pkg, view string, err error) {
	var candidates []struct{ dir, pkg, name string }
	moduleRoot := cfg.dir
	filepath.WalkDir(moduleRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		switch d.Name() {
		case "mygopreview", ".git", "node_modules", "vendor", "testdata":
			return filepath.SkipDir
		}
		pkgName, hasMain := packageInfo(path)
		if pkgName == "" || pkgName == "main" && hasMain {
			return nil // a main package cannot be imported by the wrapper
		}
		for _, f := range goFiles(path) {
			b, err := os.ReadFile(f)
			if err != nil || !strings.Contains(string(b), "mygo/ui") {
				continue
			}
			for _, m := range funcRe.FindAllStringSubmatch(string(b), -1) {
				// score only this function's body: up to the next func
				idx := strings.Index(string(b), m[0])
				body := string(b)[idx:]
				if next := strings.Index(body[1:], "\nfunc "); next >= 0 {
					body = body[:next+1]
				}
				if len(body) > 800 {
					body = body[:800]
				}
				if strings.Count(body, "ui.") >= 2 {
					candidates = append(candidates, struct{ dir, pkg, name string }{path, pkgName, m[1]})
				}
			}
		}
		return nil
	})
	if len(candidates) == 0 {
		return "", "", "", fmt.Errorf("no view function found in %s", moduleRoot)
	}
	if cfg.view != "" {
		for _, c := range candidates {
			if c.name == cfg.view {
				return c.dir, c.pkg, c.name, nil
			}
		}
		return "", "", "", fmt.Errorf("view %q not found (candidates: %v)", cfg.view, names(candidates))
	}
	c := candidates[0]
	return c.dir, c.pkg, c.name, nil
}

func names(cands []struct{ dir, pkg, name string }) []string {
	var out []string
	for _, c := range cands {
		out = append(out, c.name)
	}
	return out
}

func goFiles(dir string) []string {
	entries, _ := os.ReadDir(dir)
	var out []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".go") && !strings.HasSuffix(e.Name(), "_test.go") {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out
}

// packageInfo returns the package name and whether the dir has func main.
func packageInfo(dir string) (string, bool) {
	pkg, main := "", false
	for _, f := range goFiles(dir) {
		b, _ := os.ReadFile(f)
		for _, line := range strings.Split(string(b), "\n") {
			t := strings.TrimSpace(line)
			if pkg == "" && strings.HasPrefix(t, "package ") {
				pkg = strings.TrimPrefix(t, "package ")
			}
			if strings.HasPrefix(t, "func main(") {
				main = true
			}
		}
	}
	return pkg, main
}

func modulePath(dir string) string {
	b, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "module ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "module "))
		}
	}
	return ""
}

func relToModule(cfg *config, dir string) string {
	rel, err := filepath.Rel(cfg.dir, dir)
	if err != nil || rel == "." {
		return "module root"
	}
	return "./" + filepath.ToSlash(rel)
}

// wrapperSource generates the bridge: package main importing the view's
// package (by its module-relative path) and hostlib.
func wrapperSource(cfg *config, pkg string) []byte {
	importPath := modulePath(cfg.dir)
	if rel := relToModule(cfg, cfg.pkgDir); rel != "module root" {
		importPath += strings.TrimPrefix(rel, ".")
	}
	return []byte(fmt.Sprintf(`// Code generated by mygo-preview; DO NOT EDIT.
// Serves %s.%s in the live preview host. Re-run mygo-preview to regenerate.

package main

import (
	host "%s"
	view "%s"
)

func main() {
	host.Serve(host.Options{
		View:      view.%s,
		Width:     900,
		Height:    620,
		Addr:      %q,
		ThemeFile: %q,
		OnReload:  view.LoadTheme,
	})
}
`, pkg, cfg.view, cfg.hostPkg, importPath, cfg.view, cfg.addr, cfg.theme))
}

func generateWrapper(cfg *config, pkg string) error {
	dir := filepath.Join(cfg.dir, "mygopreview")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	src := wrapperSource(cfg, pkg)
	wrapper := filepath.Join(dir, "main.go")
	if old, err := os.ReadFile(wrapper); err == nil && bytes.Equal(old, src) {
		return nil
	}
	return os.WriteFile(wrapper, src, 0o644)
}

// wireHostlib makes hostlib resolvable from the project:
//   - replace directive to the tool's source checkout (go run from a repo),
//   - else $MYGO_PREVIEW_HOME,
//   - else vendor a copy of hostlib into mygopreview/hostlib with its own
//     go.mod and a replace 鈥?works from a standalone compiled exe.
func wireHostlib(cfg *config) error {
	gomod := filepath.Join(cfg.dir, "go.mod")
	b, _ := os.ReadFile(gomod)
	text := string(b)
	replaceLine := "replace " + cfg.hostPkg + " => ./mygopreview/hostlib"
	if strings.Contains(text, replaceLine) {
		// wired by a previous run: make sure the vendored sources exist
		dst := filepath.Join(cfg.dir, "mygopreview", "hostlib")
		missing := false
		if _, err := os.Stat(filepath.Join(dst, "go.mod")); err != nil {
			missing = true
		}
		for _, f := range goFiles(hostlibSourceDirOrBundled()) {
			if _, err := os.Stat(filepath.Join(dst, filepath.Base(f))); err != nil {
				missing = true
			}
		}
		if !missing {
			return nil
		}
		// fall through and re-vendor
		text = strings.Replace(text, "\n"+replaceLine, "", 1)
		if err := os.WriteFile(gomod, []byte(text), 0o644); err != nil {
			return err
		}
	}

	src := hostlibSourceDirOrBundled()
	if src == "" {
		return fmt.Errorf("hostlib source not found: set MYGO_PREVIEW_HOME to the mygo-hotreload checkout")
	}

	// Copy hostlib into the project as a local module and replace it.
	dst := filepath.Join(cfg.dir, "mygopreview", "hostlib")
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	for _, f := range goFiles(src) {
		data, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dst, filepath.Base(f)), data, 0o644); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(dst, "go.mod"), []byte("module "+cfg.hostPkg+"\n\ngo 1.27\n"), 0o644); err != nil {
		return err
	}
	if !strings.Contains(text, replaceLine) {
		text += "\n" + replaceLine + "\n"
	}
	if err := os.WriteFile(gomod, []byte(text), 0o644); err != nil {
		return err
	}
	if out, err := goCmd(cfg.dir, "mod", "tidy"); err != nil {
		return fmt.Errorf("go mod tidy: %v\n%s", err, out)
	}
	fmt.Println("  hostlib vendored to mygopreview/hostlib (replace directive added)")
	return nil
}

func goCmd(dir string, args ...string) (string, error) {
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// hostlibSourceDirOrBundled finds the hostlib package directory (the one
// holding host.go): the tool's checkout when run from one, $MYGO_PREVIEW_HOME,
// or a hostlib dir shipped beside the exe.
func hostlibSourceDirOrBundled() string {
	candidates := []string{}
	if wd, _ := os.Getwd(); wd != "" {
		candidates = append(candidates, filepath.Join(wd, "hostlib"))
	}
	if env := os.Getenv("MYGO_PREVIEW_HOME"); env != "" {
		candidates = append(candidates, env)
	}
	if exeDir := myExeDir(); exeDir != "" {
		candidates = append(candidates, filepath.Join(exeDir, "hostlib"))
	}
	for _, c := range candidates {
		if _, err := os.Stat(filepath.Join(c, "host.go")); err == nil {
			return c
		}
	}
	return ""
}

// hostlibSourceDir is kept for messages; the lookup is hostlibSourceDirOrBundled.
func hostlibSourceDir() string { return hostlibSourceDirOrBundled() }

func myExeDir() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return filepath.Dir(exe)
}

// supervise builds, runs, and watches. Returns only on fatal error.
// A build goes to a temp exe first: if it fails, the running host keeps
// serving and the error shows in the browser banner; only a successful
// build replaces the host.
func supervise(cfg *config) error {
	url := "http://" + cfg.addr
	first := true
	var running *exec.Cmd
	for {
		t0 := time.Now()
		fmt.Printf("  building...\n")
		trace("buildTemp start")
		if err := buildTemp(cfg); err != nil {
			pushBuildErr(cfg.addr, err.Error())
			trace("buildTemp failed: " + firstLine(err.Error()))
			fmt.Printf("  build failed (previous build keeps serving): %v\n", firstLine(err.Error()))
			waitSourceChange(cfg, running)
			continue
		}
		pushBuildErr(cfg.addr, "")
		if first {
			fmt.Printf("  build ok in %v, starting host\n", time.Since(t0).Round(time.Millisecond))
			first = false
		}
		// stop the old host before swapping exes (Windows can't replace a
		// running exe); the gap is ~100ms after a successful build
		if running != nil {
			running.Process.Kill()
			running.Wait()
			running = nil
		}
		swapExe(cfg)
		cmd := exec.Command(wrapperBin(cfg))
		cmd.Dir = cfg.dir
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			return fmt.Errorf("start host: %v", err)
		}
		if cfg.open && first {
			go openBrowser(url)
		}
		// wait until a source file changes or the host exits on its own.
		// ProcessState is nil until Wait is called, so a live host also
		// shows nil here: decide by whether the process is still alive.
		waitSourceChange(cfg, cmd)
		alive := cmd.ProcessState == nil
		if alive {
			// a source change woke us. Keep this host serving while the
			// rebuild runs; only a successful build replaces it (below).
			trace("change with host running; rebuilding without stopping it")
			running = cmd
			continue
		}
		trace("host exited on its own")
		running = nil
		fmt.Println("  host exited, rebuilding...")
	}
}

// buildTemp builds the wrapper to mygopreview/.next.exe.
func buildTemp(cfg *config) error {
	out, err := goCmd(cfg.dir, "build", "-o", tempBin(cfg), "./mygopreview")
	if err != nil {
		return fmt.Errorf("%s", out)
	}
	return nil
}

// swapExe replaces the wrapper exe with the freshly built one.
func swapExe(cfg *config) {
	cur, next := wrapperBin(cfg), tempBin(cfg)
	if _, err := os.Stat(cur); err == nil {
		if err := os.Remove(cur); err != nil {
			fmt.Printf("  swap: remove old exe: %v\n", err)
		}
	}
	if err := os.Rename(next, cur); err != nil {
		fmt.Printf("  swap: rename exe: %v\n", err)
	}
}

func tempBin(cfg *config) string {
	return wrapperBin(cfg) + ".next"
}

func wrapperBin(cfg *config) string {
	name := "mygopreview"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(cfg.dir, "mygopreview", name)
}


func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// waitSourceChange blocks until a watched file changes (or the host process
// exits on its own). cmd may be nil when no host is running.
func waitSourceChange(cfg *config, cmd *exec.Cmd) {
	before := snapshot(watchableFiles(cfg.dir))
	for {
		if cmd != nil && cmd.ProcessState != nil {
			return // host exited on its own
		}
		time.Sleep(cfg.interval)
		after := snapshot(watchableFiles(cfg.dir))
		if len(after) != len(before) {
			fmt.Printf("  + %s\n", filepath.Base(after[len(after)-1].path))
			return
		}
		for i, a := range after {
			if !a.mt.Equal(before[i].mt) {
				trace("change detected: " + a.path)
			fmt.Printf("  change in %s\n", filepath.Base(a.path))
				return
			}
		}
	}
}

type fstamp struct {
	path string
	mt   time.Time
}

func snapshot(files []string) []fstamp {
	var s []fstamp
	for _, f := range files {
		if fi, err := os.Stat(f); err == nil {
			s = append(s, fstamp{f, fi.ModTime()})
		}
	}
	return s
}

// watchableFiles lists project .go files, skipping the generated wrapper
// directory. The theme file is deliberately excluded: the running host
// watches it itself and hot-rebuilds without a restart.
func watchableFiles(dir string) []string {
	var out []string
	filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() {
			switch info.Name() {
			case ".git", "node_modules", "vendor", "testdata":
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(path, ".go") && !strings.Contains(path, "mygopreview") {
			out = append(out, path)
		}
		return nil
	})
	return out
}

func pushBuildErr(addr, msg string) {
	body, _ := json.Marshal(map[string]string{"err": msg})
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Post("http://"+addr+"/api/builderr", "application/json", bytes.NewReader(body))
	if err == nil {
		resp.Body.Close()
	} else {
		fmt.Printf("  push builderr: %v\n", err)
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
