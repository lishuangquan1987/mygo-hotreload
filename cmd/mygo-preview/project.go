package main

import (
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// project is what the tool learned about the target module.
type project struct {
	root    string // module root (the dir holding go.mod)
	path    string // module path from go.mod
	pkgDir  string // package to preview
	pkgName string
	isMain  bool
	view    viewInfo
	// mainFile declares func main (package main only); empty when there is none.
	mainFile string
	// parsed are the package's parsed files, kept so callers can enumerate
	// everything in it (allViews for the generated entry's view registry).
	parsed []parsedFile
}

// viewInfo locates the root view of a package.
type viewInfo struct {
	// Kind is "method" (func (r *T) View(...)) or "func" (a package function).
	Kind string
	// Name is the method or function name.
	Name string
	// Recv is the receiver type for Kind == "method".
	Recv string
	// Ctor is a `func New…() *Recv` constructor, when one exists.
	Ctor string
	// UsesContext reports whether the view takes *ui.Context (mygo v0.x).
	UsesContext bool
}

// allViews lists every view in the package the tool can reference from the
// generated entry: exported package functions taking *ui.Context (mygo v0.x)
// or nothing (v1.x), plus View methods whose receiver has a constructor. The
// generated entry registers them under their package-qualified names, so
// POST /api/view can switch between them while the designer edits.
func (p *project) allViews(parsedFiles []parsedFile) []viewInfo {
	var out []viewInfo
	seen := map[string]bool{}
	add := func(v viewInfo) {
		key := v.Kind + "/" + v.Recv + "." + v.Name
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, v)
	}
	for _, pf := range parsedFiles {
		for _, d := range pf.file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok {
				continue
			}
			v, ok := viewInfoFor(pf.file, fn)
			if !ok {
				continue
			}
			if v.Kind == "method" {
				v.Ctor = findCtor(parsedFiles, v.Recv)
			}
			add(v)
		}
	}
	return out
}

// crossView is a view in another package of the same module: the generated
// entry imports that package (aliased to its directory stem) and registers
// the function so /api/view can switch to it. This is what makes "cursor in
// samples/button.Basic" work while the preview was started for gallery.
type crossView struct {
	Alias   string // import alias inside the generated entry
	Name    string // registered key: Alias.Func
	Func    string // the view function's name inside that package
	Dir     string // the package directory (for the import path)
	Ident   string // qualified reference: Alias.Func
	modPath string // the module path (import path base)
}

// collectCrossViews scans the module for other packages with view functions.
// Only plain exported functions are collected: method views belong to their
// app type, which the entry cannot construct for other packages. The self
// package is skipped (allViews already covered it).
func collectCrossViews(root, modPath, selfDir string) []crossView {
	return crossViews(root, modPath, selfDir, nil, nil)
}

// collectCrossViewsSnapshot is collectCrossViews answered from a snapshot
// the round already took: the module's files come from it, not from disk.
func collectCrossViewsSnapshot(root, modPath, selfDir string, snap map[string][]byte) []crossView {
	return crossViews(root, modPath, selfDir, nil, snap)
}

// collectCrossViewsOverlay is collectCrossViews with unsaved buffer text
// overlaid on the files it inspects (used by speculative prebuilds: a buffered
// new exported view must enter the entry's registry, not just its compiled
// package).
func collectCrossViewsOverlay(root, modPath, selfDir string, override map[string][]byte) []crossView {
	return crossViews(root, modPath, selfDir, override, nil)
}

// crossViews scans the module for packages with view functions. The
// directories are listed first and then read in parallel; the alias
// assignment stays sequential in walk order, so a sanitised-name collision
// always resolves to the same package.
func crossViews(root, modPath, selfDir string, override, snap map[string][]byte) []crossView {
	var dirs []string
	filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		if path != root {
			name := d.Name()
			if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
				return filepath.SkipDir
			}
			switch name {
			case "vendor", "node_modules", "testdata", "bin", "dist":
				return filepath.SkipDir
			}
		}
		if filepath.Clean(path) == filepath.Clean(selfDir) {
			return nil
		}
		dirs = append(dirs, path)
		return nil
	})
	type found struct {
		dir   string
		funcs []string
	}
	results := make([]found, len(dirs))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for i, dir := range dirs {
		wg.Add(1)
		go func(i int, dir string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			// One read per file answers everything view discovery asks of a
			// directory: build tags, the ui import, and (from the cache) the
			// parsed trees with their view functions.
			files, facts, srcs, anyUI, derr := dirSourcesSnap(dir, override, snap)
			if derr != nil || !anyUI || len(files) == 0 {
				return
			}
			var funcs []string
			for i, f := range files {
				af, views := facts[i].viewTree(f, srcs[i])
				if af == nil {
					continue
				}
				funcs = append(funcs, views...)
			}
			results[i] = found{dir: dir, funcs: funcs}
		}(i, dir)
	}
	wg.Wait()
	var out []crossView
	seenPkg := map[string]bool{}
	for _, res := range results {
		funcs := res.funcs
		if len(funcs) == 0 {
			continue
		}
		alias := pathIdent(res.dir)
		if seenPkg[alias] {
			// Sanitising can collide (foo-bar and foo_bar both become
			// foo_bar). Keep both packages with a stable hash suffix instead
			// of silently dropping one package's views.
			sum := sha1.Sum([]byte(filepath.ToSlash(res.dir)))
			alias = fmt.Sprintf("%s_%x", alias, sum[:3])
			for seenPkg[alias] {
				alias += "_"
			}
		}
		seenPkg[alias] = true
		for _, fn := range funcs {
			out = append(out, crossView{
				Alias:   alias,
				Name:    alias + "." + fn,
				Func:    fn,
				Dir:     res.dir,
				Ident:   alias + "." + fn,
				modPath: modPath,
			})
		}
	}
	return out
}

// pathIdent turns a package directory's base name into a valid Go identifier
// for use as an import alias and registry key (crossView.Alias/Name/Ident).
// Directory stems like my-tools, v1.2 or 3rdparty are not identifiers; every
// use of the alias (import line, "alias.Func" qualified reference, /api/view
// key) must agree, so one sanitised name is used everywhere.
func pathIdent(dir string) string {
	base := filepath.Base(dir)
	var b strings.Builder
	for i, r := range base {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
			b.WriteRune(r)
		case r == '_':
			b.WriteRune(r)
		case r >= '0' && r <= '9':
			if i == 0 {
				b.WriteByte('_') // a leading digit is not an identifier either
			}
			b.WriteRune(r)
		default:
			b.WriteByte('_') // '-', '.', unicode, … collapse to underscores
		}
	}
	name := b.String()
	if name == "" || name == "_" || token.Lookup(name).IsKeyword() {
		name = "pkg"
	}
	// Names the generated entry already imports/declares must not be reused
	// as a cross-package alias.
	switch {
	case name == "runtime" || name == "host" || name == "view" || name == "main" ||
		name == "app" || name == "previewMain":
		name += "_pkg"
	// A package named string/int/error/... would shadow a predeclared
	// identifier used by the generated entry (`map[string]any`, etc.).
	case types.Universe.Lookup(name) != nil:
		name += "_pkg"
	}
	return name
}

// String renders the view for logs.
func (v viewInfo) String() string {
	if v.Kind == "method" {
		return "(*" + v.Recv + ")." + v.Name
	}
	return v.Name
}

// parsedFile is one parsed source file of the target package.
type parsedFile struct {
	file *ast.File
	name string
}

// refreshParsed parses the package's current files (or an in-memory overlay
// of them) for the view registry. The startup-only p.parsed list made adding
// a view invisible and deleting one a permanent compile error.
func (p *project) refreshParsed(override map[string][]byte) []parsedFile {
	return p.refreshParsedSnap(override, nil)
}

// refreshParsedSnap is refreshParsed with the package's files read from a
// snapshot the round already took.
func (p *project) refreshParsedSnap(override, snap map[string][]byte) []parsedFile {
	files, facts, srcs, _, err := dirSourcesSnap(p.pkgDir, override, snap)
	if err != nil {
		return nil
	}
	var parsed []parsedFile
	for i, f := range files {
		af, _ := facts[i].viewTree(f, srcs[i])
		if af == nil || af.Name.Name != p.pkgName {
			continue
		}
		parsed = append(parsed, parsedFile{file: af, name: f})
	}
	return parsed
}

// moduleOf walks up from dir to the nearest go.mod and parses its module path.
func moduleOf(dir string) (root, path string, err error) {
	d, err := filepath.Abs(dir)
	if err != nil {
		return "", "", err
	}
	for {
		if b, err := os.ReadFile(filepath.Join(d, "go.mod")); err == nil {
			return d, modulePath(string(b)), nil
		}
		parent := filepath.Dir(d)
		if parent == d {
			return "", "", fmt.Errorf("%s is not inside a Go module (no go.mod)", dir)
		}
		d = parent
	}
}

// modulePath extracts the module path from go.mod text.
func modulePath(gomod string) string {
	for _, line := range strings.Split(gomod, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "module ") {
			return strings.Trim(strings.TrimSpace(strings.TrimPrefix(line, "module ")), `"`)
		}
	}
	return ""
}

// analyze inspects one package directory: its name, whether it has func main,
// and the view it exposes.
func analyze(dir, modPath string) (*project, error) {
	files, err := packageFiles(dir)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("no Go files in %s", dir)
	}
	p := &project{root: filepath.Dir(dir), pkgDir: dir, path: modPath}

	fset := token.NewFileSet()
	var parsedFiles []parsedFile
	for _, f := range files {
		af, err := parser.ParseFile(fset, f, nil, parser.SkipObjectResolution)
		if err != nil {
			continue
		}
		if p.pkgName == "" {
			p.pkgName = af.Name.Name
		}
		if af.Name.Name != p.pkgName {
			continue
		}
		pf := parsedFile{file: af, name: f}
		parsedFiles = append(parsedFiles, pf)
		p.parsed = append(p.parsed, pf)
		if af.Name.Name == "main" {
			p.isMain = true
			for _, d := range af.Decls {
				if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.Name == "main" {
					p.mainFile = f
				}
			}
		}
	}
	if p.pkgName == "" {
		return nil, fmt.Errorf("no Go files in %s", dir)
	}

	// View candidates, best first: a *T.View method, then an exported
	// function taking *ui.Context, then an exported no-arg builder.
	type candidate struct {
		v     viewInfo
		score int
	}
	var cands []candidate
	for _, pf := range parsedFiles {
		for _, d := range pf.file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Name == nil || !fn.Name.IsExported() || fn.Body == nil {
				continue
			}
			v, valid := viewInfoFor(pf.file, fn)
			if !valid {
				continue
			}
			if fn.Recv != nil && len(fn.Recv.List) > 0 {
				score := 0
				if v.Name == "View" {
					score += 20
				}
				if v.UsesContext {
					score += 5
				}
				if score > 0 {
					cands = append(cands, candidate{v: v, score: score})
				}
				continue
			}
			if v.UsesContext {
				cands = append(cands, candidate{v: v, score: 20})
				continue
			}
			score := 5
			if strings.HasSuffix(fn.Name.Name, "View") || fn.Name.Name == "App" {
				score += 10
			}
			cands = append(cands, candidate{v: v, score: score})
		}
	}
	if len(cands) == 0 {
		return nil, fmt.Errorf("%w in %s: %s", errNoView, dir, nearMissHint(parsedFiles, dir))
	}
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].score > cands[j].score })
	p.view = cands[0].v
	if p.view.Kind == "method" {
		p.view.Ctor = findCtor(parsedFiles, p.view.Recv)
	}
	return p, nil
}

// errNoView marks the "no usable view" failure, so the caller can tell it
// apart from a package that simply has nothing to preview.
var errNoView = errors.New("no view found")

// nearMissHint explains what the package does contain, when the usual view
// shapes are absent: an app assembled inside Run() (whose view is a private
// method on a type only Run builds) is a real shape mygo apps use, and the
// fix differs from a plain "nothing here".
func nearMissHint(parsedFiles []parsedFile, dir string) string {
	var appRuns []string
	var privateViews []string
	for _, pf := range parsedFiles {
		for _, d := range pf.file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil || fn.Name == nil {
				continue
			}
			// func Run() error { ... mygo.App.WhenReady ... NewWindow }: the
			// view is assembled inside; the tool cannot call Run as a view.
			if fn.Recv == nil && fn.Name.IsExported() && fn.Type.Results != nil &&
				len(fn.Type.Results.List) > 0 && buildsUIInFile(pf.file, fn) {
				appRuns = append(appRuns, fn.Name.Name+"()")
				continue
			}
			// (*T).view(c *ui.Context): a private method with the right
			// signature — the view exists but the type is not reachable.
			if fn.Recv != nil && len(fn.Recv.List) > 0 && fn.Name.Name == "view" {
				if usesCtx, _ := viewParamsInFile(pf.file, fn.Type.Params); usesCtx {
					recv := typeName(fn.Recv.List[0].Type)
					privateViews = append(privateViews, "("+recv+").view")
				}
			}
		}
	}
	base := "expected func (r *T) View(c *ui.Context), func XxxView(c *ui.Context) or a no-arg ui.* builder"
	if len(appRuns) > 0 {
		hint := base
		if len(privateViews) > 0 {
			hint += fmt.Sprintf("；但发现 %s（在 %s 里组装），它的实例由 Run 构建，预览工具拿不到——这类项目请先用 mygo dev 验证真机行为",
				strings.Join(privateViews, "、"), strings.Join(appRuns, "、"))
		}
		return hint
	}
	return base
}

// uiImportAliases returns the local names under which this file imports
// mygo's ui package. Anything whose path ends in /ui is treated as the UI
// package; the standard unaliased name is the fallback for synthetic sources.
func uiImportAliases(file *ast.File) map[string]bool {
	out := map[string]bool{}
	if file != nil {
		for _, imp := range file.Imports {
			p, err := strconv.Unquote(imp.Path.Value)
			if err != nil || path.Base(p) != "ui" {
				continue
			}
			name := "ui"
			if imp.Name != nil {
				if imp.Name.Name == "_" || imp.Name.Name == "." {
					continue
				}
				name = imp.Name.Name
			}
			out[name] = true
		}
	}
	if len(out) == 0 {
		out["ui"] = true
	}
	return out
}

// viewParams reports whether a view takes *ui.Context and its arity. Kept as
// the synthetic-source wrapper for tests/hints; real files use
// viewParamsInFile so an import alias is recognised.
func viewParams(params *ast.FieldList) (usesCtx bool, arity int) {
	return viewParamsFor(params, map[string]bool{"ui": true})
}

func viewParamsInFile(file *ast.File, params *ast.FieldList) (usesCtx bool, arity int) {
	return viewParamsFor(params, uiImportAliases(file))
}

func viewParamsFor(params *ast.FieldList, aliases map[string]bool) (usesCtx bool, arity int) {
	if params == nil {
		return false, 0
	}
	for _, f := range params.List {
		n := len(f.Names)
		if n == 0 {
			n = 1
		}
		arity += n
		if star, ok := f.Type.(*ast.StarExpr); ok {
			if sel, ok := star.X.(*ast.SelectorExpr); ok && sel.Sel.Name == "Context" && arity == 1 {
				if id, ok := sel.X.(*ast.Ident); ok && aliases[id.Name] {
					usesCtx = true
				}
			}
		}
	}
	return usesCtx, arity
}

// viewInfoFor is the single view-signature decision used by root discovery,
// the named-view registry, cross-package discovery and -list. The supported
// shapes are the Tester's: func(*ui.Context[)], func(*ui.Context) ui.Element,
// func(), and func() ui.Element. Methods must be named View.
func viewInfoFor(file *ast.File, fn *ast.FuncDecl) (viewInfo, bool) {
	if fn == nil || fn.Name == nil || !fn.Name.IsExported() || fn.Body == nil {
		return viewInfo{}, false
	}
	aliases := uiImportAliases(file)
	usesCtx, arity := viewParamsInFile(file, fn.Type.Params)
	if arity > 1 || (arity == 1 && !usesCtx) {
		return viewInfo{}, false
	}
	if _, ok := viewResultFor(fn.Type.Results, aliases); !ok {
		return viewInfo{}, false
	}
	if fn.Recv != nil && len(fn.Recv.List) > 0 {
		if fn.Name.Name != "View" {
			return viewInfo{}, false
		}
		recv := typeName(fn.Recv.List[0].Type)
		if recv == "" || recv == "_" {
			return viewInfo{}, false
		}
		return viewInfo{Kind: "method", Name: fn.Name.Name, Recv: recv, UsesContext: usesCtx}, true
	}
	// A zero-arg function with no direct UI construction is an arbitrary
	// action (Reset/Close). Requiring ui construction keeps those out of the
	// switchable view set.
	if arity == 0 && !buildsUIInFile(file, fn) {
		return viewInfo{}, false
	}
	return viewInfo{Kind: "func", Name: fn.Name.Name, UsesContext: usesCtx}, true
}

// viewResultFor accepts no result or exactly one ui.Element result.
func viewResultFor(results *ast.FieldList, aliases map[string]bool) (isElement bool, ok bool) {
	if results == nil || len(results.List) == 0 {
		return false, true
	}
	n := 0
	for _, f := range results.List {
		if len(f.Names) == 0 {
			n++
		} else {
			n += len(f.Names)
		}
	}
	if n != 1 || len(results.List) != 1 {
		return false, false
	}
	sel, ok := results.List[0].Type.(*ast.SelectorExpr)
	if ok && sel.Sel.Name == "Element" {
		if id, ok := sel.X.(*ast.Ident); ok && aliases[id.Name] {
			return true, true
		}
	}
	return false, false
}

// buildsUI reports whether fn's body builds ui.* elements.
func buildsUI(fn *ast.FuncDecl) bool {
	return buildsUIInFile(nil, fn)
}

func buildsUIInFile(file *ast.File, fn *ast.FuncDecl) bool {
	aliases := map[string]bool{"ui": true, "ant": true, "s": true}
	if file != nil {
		aliases = map[string]bool{}
		for _, imp := range file.Imports {
			p, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				continue
			}
			switch path.Base(p) {
			case "ui", "ant", "style":
				name := path.Base(p)
				if imp.Name != nil {
					if imp.Name.Name == "_" || imp.Name.Name == "." {
						continue
					}
					name = imp.Name.Name
				}
				aliases[name] = true
			}
		}
		if len(aliases) == 0 {
			aliases = map[string]bool{"ui": true, "ant": true, "s": true}
		}
	}
	found := false
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if found {
			return false
		}
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if id, ok := sel.X.(*ast.Ident); ok {
			if aliases[id.Name] {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

// typeName unwraps *T / T to the bare type name.
func typeName(e ast.Expr) string {
	switch t := e.(type) {
	case *ast.StarExpr:
		return typeName(t.X)
	case *ast.Ident:
		return t.Name
	case *ast.SelectorExpr:
		return t.Sel.Name
	}
	return ""
}

// findCtor looks for `func New…() *T` so the preview can build the view
// object without naming its (often unexported-state) type.
func findCtor(files []parsedFile, recv string) string {
	best := ""
	for _, pf := range files {
		for _, d := range pf.file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || fn.Type.Results == nil || fn.Body == nil {
				continue
			}
			if len(fn.Type.Results.List) != 1 {
				continue
			}
			star, ok := fn.Type.Results.List[0].Type.(*ast.StarExpr)
			if !ok || typeName(star) != recv {
				continue
			}
			if !fn.Name.IsExported() {
				continue
			}
			if fn.Type.Params != nil && len(fn.Type.Params.List) > 0 {
				continue // calling a constructor with required args cannot be generated
			}
			if strings.HasPrefix(fn.Name.Name, "New") {
				return fn.Name.Name
			}
			if best == "" {
				best = fn.Name.Name
			}
		}
	}
	return best
}

// packageFiles lists the package's buildable .go files: no tests, and none
// excluded by an obvious //go:build tag (wasm/ignore).
func packageFiles(dir string) ([]string, error) {
	return packageFilesOverlay(dir, nil)
}

func packageFilesOverlay(dir string, override map[string][]byte) ([]string, error) {
	paths, _, _, _, err := dirSources(dir, override)
	return paths, err
}

// readSource yields a file as discovery sees it: an unsaved buffer, then a
// snapshot the round took, then the disk.
func readSource(path string, override, snap map[string][]byte) ([]byte, error) {
	if override != nil {
		if b, ok := override[filepath.Clean(path)]; ok {
			return b, nil
		}
	}
	if snap != nil {
		if b, ok := snap[path]; ok {
			return b, nil
		}
	}
	return os.ReadFile(path)
}

// dirSources lists a directory's buildable Go files with their bytes and
// facts, each file read once: the build-tag decision, the ui import and
// (from the cache) the parsed tree all come out of that one read.
func dirSources(dir string, override map[string][]byte) (paths []string, facts []*fileFacts, srcs [][]byte, anyUI bool, err error) {
	return dirSourcesSnap(dir, override, nil)
}

func dirSourcesSnap(dir string, override, snap map[string][]byte) (paths []string, facts []*fileFacts, srcs [][]byte, anyUI bool, err error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, nil, false, err
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		full := filepath.Join(dir, e.Name())
		b, rerr := readSource(full, override, snap)
		if rerr != nil {
			continue
		}
		f := factsFor(full, b)
		if !f.tagged {
			continue
		}
		paths = append(paths, full)
		facts = append(facts, f)
		srcs = append(srcs, b)
		if f.ui {
			anyUI = true
		}
	}
	return paths, facts, srcs, anyUI, nil
}

// skippedByTag drops files whose build constraints clearly exclude this host
// (js/wasm builds, ignore).
func skippedByTag(path string) bool {
	return skippedByTagOverlay(path, nil)
}

func skippedByTagOverlay(path string, override map[string][]byte) bool {
	ctx := build.Default
	if override != nil {
		ctx.OpenFile = func(p string) (io.ReadCloser, error) {
			clean := filepath.Clean(p)
			if b, ok := override[clean]; ok {
				return io.NopCloser(bytes.NewReader(b)), nil
			}
			if b, ok := override[path]; ok && filepath.Clean(path) == clean {
				return io.NopCloser(bytes.NewReader(b)), nil
			}
			return os.Open(p)
		}
	}
	ok, err := ctx.MatchFile(filepath.Dir(path), filepath.Base(path))
	if err != nil {
		return true
	}
	return !ok
}

// findProject resolves the package to preview: an explicit -pkg, else the
// module's most view-like package.
func findProject(root, modPath, pkg string) (*project, error) {
	if pkg != "" {
		dir := pkg
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(root, pkg)
		}
		return analyze(dir, modPath)
	}
	var dirs []string
	filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		if path != root {
			name := d.Name()
			if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
				return filepath.SkipDir
			}
			switch name {
			case "vendor", "node_modules", "testdata", "bin", "dist":
				return filepath.SkipDir
			}
		}
		dirs = append(dirs, path)
		return nil
	})
	var mainBest, libBest *project
	var bestErr error
	for _, dir := range dirs {
		if !importsMygoUI(dir) {
			continue
		}
		p, err := analyze(dir, modPath)
		if err != nil {
			// Keep the most informative failure: "the view is assembled
			// inside Run()" tells the user what to do, while "no Go files"
			// from some helper package does not.
			if errors.Is(err, errNoView) && bestErr == nil {
				bestErr = err
			}
			continue
		}
		if p.isMain {
			// Prefer a package main whose view is a *T.View method: that is
			// what a real window app looks like.
			if mainBest == nil || (p.view.Kind == "method" && mainBest.view.Kind != "method") {
				mainBest = p
			}
			continue
		}
		if libBest == nil {
			libBest = p
		}
	}
	if mainBest != nil {
		return mainBest, nil
	}
	if libBest != nil {
		return libBest, nil
	}
	if bestErr != nil {
		return nil, bestErr
	}
	return nil, fmt.Errorf("no previewable package under %s", root)
}

// importsMygoUI reports whether the package imports mygo's ui package.
func importsMygoUI(dir string) bool {
	return importsMygoUIOverlay(dir, nil)
}

func importsMygoUIOverlay(dir string, override map[string][]byte) bool {
	_, _, _, any, err := dirSources(dir, override)
	return err == nil && any
}

// fileFacts is what view discovery keeps asking about one source file:
// whether it imports mygo's ui package, whether a build tag excludes it
// here and, once wanted, its parsed tree with the exported no-argument view
// functions it declares.
type fileFacts struct {
	ui     bool
	tagged bool
	mu     sync.Mutex
	loaded bool
	tree   *ast.File
	views  []string
}

// fileFactsCache keys facts by path and content. A save re-reads the module's
// files (their bytes must be hashed to know them) but only the changed
// file is parsed again: a round's view discovery costs reads, not parses.
var fileFactsCache = struct {
	mu    sync.Mutex
	byKey map[string]*fileFacts
}{byKey: map[string]*fileFacts{}}

func factsFor(path string, src []byte) *fileFacts {
	sum := sha1.Sum(src)
	key := path + "\x00" + hex.EncodeToString(sum[:])
	fileFactsCache.mu.Lock()
	if f, ok := fileFactsCache.byKey[key]; ok {
		fileFactsCache.mu.Unlock()
		return f
	}
	if len(fileFactsCache.byKey) > 20000 {
		// Every content version of every edited file leaves an entry; the
		// bound keeps a long session from growing without end.
		fileFactsCache.byKey = map[string]*fileFacts{}
	}
	fileFactsCache.mu.Unlock()
	f := &fileFacts{ui: strings.Contains(string(src), `"github.com/egoist/mygo/ui"`)}
	// The tag check reads the file through a one-entry overlay of its bytes.
	f.tagged = !skippedByTagOverlay(path, map[string][]byte{filepath.Clean(path): src})
	fileFactsCache.mu.Lock()
	fileFactsCache.byKey[key] = f
	fileFactsCache.mu.Unlock()
	return f
}

// viewTree parses the file once and lists its exported parameterless view
// functions; src is the content the facts were made from (nil reads the
// disk). A nil tree means the file does not parse.
func (f *fileFacts) viewTree(path string, src []byte) (*ast.File, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.loaded {
		f.loaded = true
		if src == nil {
			src, _ = os.ReadFile(path)
		}
		af, err := parser.ParseFile(token.NewFileSet(), path, src, parser.SkipObjectResolution)
		if err == nil {
			f.tree = af
			for _, decl := range af.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Recv != nil {
					continue
				}
				v, ok := viewInfoFor(af, fn)
				if ok && v.Kind == "func" {
					f.views = append(f.views, v.Name)
				}
			}
		}
	}
	return f.tree, f.views
}
