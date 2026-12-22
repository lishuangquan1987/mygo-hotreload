package main

// Project preparation: find the view, generate the tiny wrapper package that
// imports it, and make hostlib resolvable from the project. This is the same
// contract as cmd/mygo-preview, kept here so `golive` is a single binary with
// no checkout next to it (hostlib is vendored into the project on first run).

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
)

// an exported no-arg function declaration
var funcRe = regexp.MustCompile(`(?m)^func\s+([A-Z]\w*)\s*\(\s*\)\s*\{`)

type candidate struct {
	dir, pkg, name, file string
	score                int
}

// viewSet is the package that holds the views, plus every view in it.
type viewSet struct {
	dir   string
	pkg   string
	names []string // best first
}

// findViews walks the module (skipping the generated wrapper) for exported
// no-arg functions whose body builds ui.* elements in a non-main package.
//
// A project has more than one screen, so this does not pick a winner and throw
// the rest away. It scores every candidate, keeps the ones living in the same
// package as the best-scoring one, and hands them all to the wrapper, which
// registers them in a map. Switching screens later is then a map lookup plus a
// tree rebuild — no compile, no process.
func findViews(cfg *config) (*viewSet, error) {
	var cands []candidate
	root := cfg.dir
	filepath.WalkDir(root, func(path string, d fs.DirEntry, werr error) error {
		if werr != nil || !d.IsDir() {
			return nil
		}
		switch d.Name() {
		case "mygopreview", ".git", "node_modules", "vendor", "testdata":
			// "mygopreview" keeps skipping legacy output from older runs;
			// dot-prefixed dirs are already skipped below.
			return filepath.SkipDir
		}
		pkgName, hasMain := packageInfo(path)
		if pkgName == "" || (pkgName == "main" && hasMain) {
			return nil // a main package cannot be imported by the wrapper
		}
		for _, f := range goFiles(path) {
			b, rerr := os.ReadFile(f)
			if rerr != nil || !strings.Contains(string(b), "mygo/ui") {
				continue
			}
			src := string(b)
			for _, m := range funcRe.FindAllStringSubmatch(src, -1) {
				idx := strings.Index(src, m[0])
				body := src[idx:]
				if next := strings.Index(body[1:], "\nfunc "); next >= 0 {
					body = body[:next+1]
				}
				if len(body) > 2000 {
					body = body[:2000]
				}
				if !strings.Contains(body, "ui.") {
					continue
				}
				cands = append(cands, candidate{
					dir: path, pkg: pkgName, name: m[1], file: filepath.Base(f),
					score: viewScore(m[1], f, body),
				})
			}
		}
		return nil
	})
	if len(cands) == 0 {
		return nil, fmt.Errorf("no view function found in %s", root)
	}
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].score > cands[j].score })

	chosen := cands[0].dir
	if cfg.view != "" {
		chosen = ""
		for _, c := range cands {
			if c.name == cfg.view {
				chosen = c.dir
				break
			}
		}
		if chosen == "" {
			return nil, fmt.Errorf("view %q not found (candidates: %v)", cfg.view, names(cands))
		}
	}

	vs := &viewSet{dir: chosen}
	seen := map[string]bool{}
	if cfg.view != "" {
		vs.names = append(vs.names, cfg.view) // the one you asked for comes first
		seen[cfg.view] = true
	}
	for _, c := range cands {
		if c.dir != chosen {
			continue
		}
		vs.pkg = c.pkg
		if seen[c.name] {
			continue
		}
		seen[c.name] = true
		vs.names = append(vs.names, c.name)
	}
	return vs, nil
}

// viewScore prefers funcs named like a view, living in a ui/ dir, whose body
// is big and uses containers (a real screen) rather than one stray ui.Call.
func viewScore(name, path string, body string) int {
	s := 0
	switch {
	case strings.HasSuffix(name, "View"), strings.HasSuffix(name, "Screen"), name == "App":
		s += 100
	case strings.HasPrefix(name, "New"), strings.HasPrefix(name, "Build"):
		s += 30
	}
	if strings.Contains(filepath.ToSlash(path), "/ui/") {
		s += 40
	}
	s += min(len(body)/80, 40)
	for _, k := range []string{"ui.Column", "ui.Row", "ui.Text", "ui.Stack"} {
		if strings.Contains(body, k) {
			s += 12
		}
	}
	return s
}

func names(cands []candidate) []string {
	out := make([]string, 0, len(cands))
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

func packageInfo(dir string) (string, bool) {
	pkg, hasMain := "", false
	for _, f := range goFiles(dir) {
		b, _ := os.ReadFile(f)
		for _, line := range strings.Split(string(b), "\n") {
			t := strings.TrimSpace(line)
			if pkg == "" && strings.HasPrefix(t, "package ") {
				pkg = strings.TrimPrefix(t, "package ")
			}
			if strings.HasPrefix(t, "func main(") {
				hasMain = true
			}
		}
	}
	return pkg, hasMain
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

// hasReloadHook reports whether the view package exposes LoadTheme, which the
// host calls before every rebuild so external data (theme.json, content
// files) is re-read without recompiling.
func hasReloadHook(dir string) bool {
	for _, f := range goFiles(dir) {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		if regexp.MustCompile(`(?m)^func\s+LoadTheme\s*\(\s*\)`).Match(b) {
			return true
		}
	}
	return false
}

// wrapperSource generates the bridge: a map of every view in the package, a
// dispatch function the host calls, and a OnReload hook that re-reads which
// view is selected. The listen address comes from the environment because the
// supervisor starts a fresh wrapper per build on a random port.
func wrapperSource(cfg *config, pkg string, names []string) []byte {
	importPath := modulePath(cfg.dir)
	if rel := relToModule(cfg, cfg.pkgDir); rel != "module root" {
		importPath += strings.TrimPrefix(rel, ".")
	}
	var entries strings.Builder
	for _, n := range names {
		fmt.Fprintf(&entries, "\t%q: view.%s,\n", n, n)
	}
	onReload := "pickView"
	if hasReloadHook(cfg.pkgDir) {
		onReload = "func() { pickView(); view.LoadTheme() }"
	}
	return []byte(fmt.Sprintf(`// Code generated by golive; DO NOT EDIT.
// Every view golive found in %s, switched at runtime by the supervisor.

package main

import (
	"os"
	"strings"

	host "%s"
	view "%s"
)

var views = map[string]func(){
%s}

// the supervisor writes the selected view name here; reading it on every
// rebuild is what makes a screen switch cost ~8ms instead of a compile
var viewFile = os.Getenv("GOLIVE_VIEWFILE")

var current = func() string {
	if name := os.Getenv("GOLIVE_VIEW"); name != "" {
		if _, ok := views[name]; ok {
			return name
		}
	}
	return %q
}()

func dispatch() { views[current]() }

func pickView() {
	if viewFile == "" {
		return
	}
	b, err := os.ReadFile(viewFile)
	if err != nil {
		return
	}
	if name := strings.TrimSpace(string(b)); name != "" {
		if _, ok := views[name]; ok {
			current = name
		}
	}
}

func main() {
	addr := os.Getenv("GOLIVE_ADDR")
	if addr == "" {
		addr = "127.0.0.1:5180"
	}
	host.Serve(host.Options{
		View:      dispatch,
		Width:     %.0f,
		Height:    %.0f,
		Addr:      addr,
		OnReload:  %s,
	})
}
`, pkg, cfg.hostPkg, importPath, entries.String(), names[0], cfg.width, cfg.height, onReload))
}

func generateWrapper(cfg *config, pkg string, names []string) error {
	// Everything golive writes lives under .mygopreview/ (dot-prefixed, so
	// the go tool ignores it and the target project's files stay untouched —
	// the same standard cmd/mygo-preview holds).
	dir := filepath.Join(cfg.dir, ".mygopreview")
	if err := os.MkdirAll(filepath.Join(dir, ".live"), 0o755); err != nil {
		return err
	}
	src := wrapperSource(cfg, pkg, names)
	p := filepath.Join(dir, "main.go")
	if old, err := os.ReadFile(p); err == nil && bytes.Equal(old, src) {
		return nil
	}
	return os.WriteFile(p, src, 0o644)
}

// wireHostlib makes hostlib resolvable from the project WITHOUT touching the
// project's go.mod or running go mod tidy: the wrapper builds with a private
// modfile (.mygopreview/live.mod) that is the project's go.mod plus a
// require+replace of the vendored hostlib — the same -modfile trick
// cmd/mygo-preview uses. The vendored copy lives under .mygopreview/hostlib.
func wireHostlib(cfg *config) error {
	dst := filepath.Join(cfg.dir, ".mygopreview", "hostlib")
	src := hostlibSourceDir()
	if !hostlibVendored(dst, src) {
		if src == "" {
			return fmt.Errorf("hostlib source not found: set MYGO_PREVIEW_HOME to the mygo-hotreload checkout")
		}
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
		fmt.Println("  hostlib vendored to .mygopreview/hostlib")
	}

	// The private modfile: the project's go.mod content plus our require and
	// replace, rewritten every run so it tracks the project's own go.mod.
	b, err := os.ReadFile(filepath.Join(cfg.dir, "go.mod"))
	if err != nil {
		return err
	}
	text := string(b)
	rel, err := filepath.Rel(cfg.dir, dst)
	if err != nil {
		rel = dst
	}
	rel = "./" + filepath.ToSlash(rel)
	requireLine := "require " + cfg.hostPkg + " v0.0.0"
	replaceLine := "replace " + cfg.hostPkg + " => " + rel
	if !strings.Contains(text, requireLine) {
		text += "\n" + requireLine + "\n"
	}
	if !strings.Contains(text, replaceLine) {
		// Drop a stale replace (e.g. a different checkout) before adding ours.
		re := regexp.MustCompile(`(?m)^replace\s+` + regexp.QuoteMeta(cfg.hostPkg) + `\s+=>.*$`)
		text = re.ReplaceAllString(text, "")
		text += "\n" + replaceLine + "\n"
	}
	modfile := filepath.Join(cfg.dir, ".mygopreview", "live.mod")
	sumfile := filepath.Join(cfg.dir, ".mygopreview", "live.sum")
	// -modfile makes the go command read live.sum instead of go.sum. Without
	// the project's existing checksums, an offline / sumdb-restricted first
	// build fails even when every module is already cached.
	if srcSum, err := os.ReadFile(filepath.Join(cfg.dir, "go.sum")); err == nil {
		if old, rerr := os.ReadFile(sumfile); rerr != nil || string(old) != string(srcSum) {
			if err := os.WriteFile(sumfile, srcSum, 0o644); err != nil {
				return err
			}
		}
	} else if os.IsNotExist(err) {
		_ = os.Remove(sumfile)
	} else {
		return err
	}
	if old, err := os.ReadFile(modfile); err == nil && string(old) == text {
		return nil
	}
	return os.WriteFile(modfile, []byte(text), 0o644)
}

// hostlibVendored reports whether dst holds byte-for-byte copies of the
// current hostlib source. Checking only three file names left a project on a
// stale host after the tool or hostlib was upgraded.
func hostlibVendored(dst, src string) bool {
	want := "module "
	if src != "" {
		files := goFiles(src)
		if len(files) == 0 {
			return false
		}
		for _, f := range files {
			a, err := os.ReadFile(f)
			if err != nil {
				return false
			}
			b, err := os.ReadFile(filepath.Join(dst, filepath.Base(f)))
			if err != nil || !bytes.Equal(a, b) {
				return false
			}
		}
		want = "module "
	} else {
		for _, f := range []string{"host.go", "page.go", "driver.go"} {
			if _, err := os.Stat(filepath.Join(dst, f)); err != nil {
				return false
			}
		}
	}
	mod, err := os.ReadFile(filepath.Join(dst, "go.mod"))
	return err == nil && strings.HasPrefix(string(mod), want) &&
		strings.Contains(string(mod), "go 1.27")
}

func goCmd(dir string, args ...string) (string, error) {
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// hostlibSourceDir finds the hostlib package dir: a checkout next to the
// tool, $MYGO_PREVIEW_HOME, or a hostlib dir shipped beside the exe.
func hostlibSourceDir() string {
	var cands []string
	if wd, _ := os.Getwd(); wd != "" {
		cands = append(cands, filepath.Join(wd, "hostlib"))
	}
	if env := os.Getenv("MYGO_PREVIEW_HOME"); env != "" {
		cands = append(cands, filepath.Join(env, "hostlib"), env)
	}
	if exe, err := os.Executable(); err == nil {
		cands = append(cands, filepath.Join(filepath.Dir(exe), "hostlib"))
	}
	for _, c := range cands {
		if _, err := os.Stat(filepath.Join(c, "host.go")); err == nil {
			return c
		}
	}
	return ""
}

func exeName() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}
