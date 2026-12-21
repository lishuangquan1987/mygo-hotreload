package main

import (
	"crypto/sha1"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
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
			if !ok || fn.Name == nil || !fn.Name.IsExported() || fn.Body == nil {
				continue
			}
			usesCtx, arity := viewParams(fn.Type.Params)
			if arity > 1 {
				continue
			}
			if fn.Recv != nil && len(fn.Recv.List) > 0 {
				if fn.Name.Name == "View" && usesCtx {
					recv := typeName(fn.Recv.List[0].Type)
					ctor := p.view.Ctor
					if ctor == "" && recv == p.view.Recv {
						ctor = p.view.Ctor
					}
					add(viewInfo{Kind: "method", Name: fn.Name.Name, Recv: recv, Ctor: ctor, UsesContext: usesCtx})
				}
				continue
			}
			if usesCtx || arity == 0 {
				// A no-arg function is only a view if it builds UI *and*
				// returns nothing: NewApp() *App assembles an instance and is
				// the app's constructor, not something to preview.
				if arity == 0 && fn.Type.Results != nil && len(fn.Type.Results.List) > 0 {
					continue
				}
				add(viewInfo{Kind: "func", Name: fn.Name.Name, UsesContext: usesCtx})
			}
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
	return collectCrossViewsOverlay(root, modPath, selfDir, nil)
}

// collectCrossViewsOverlay is collectCrossViews with unsaved buffer text
// overlaid on the files it inspects (used by speculative prebuilds: a buffered
// new exported view must enter the entry's registry, not just its compiled
// package).
func collectCrossViewsOverlay(root, modPath, selfDir string, override map[string][]byte) []crossView {
	read := func(path string) ([]byte, error) {
		if b, ok := override[filepath.Clean(path)]; ok {
			return b, nil
		}
		return os.ReadFile(path)
	}
	var out []crossView
	seenPkg := map[string]bool{}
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
		if filepath.Clean(path) == filepath.Clean(selfDir) || !importsMygoUIOverlay(path, override) {
			return nil
		}
		files, err := packageFilesOverlay(path, override)
		if err != nil || len(files) == 0 {
			return nil
		}
		fset := token.NewFileSet()
		var pkgName string
		var funcs []string
		for _, f := range files {
			src, rerr := read(f)
			if rerr != nil {
				continue
			}
			af, ferr := parser.ParseFile(fset, f, src, parser.SkipObjectResolution)
			if ferr != nil {
				continue
			}
			if pkgName == "" {
				pkgName = af.Name.Name
			}
			for _, decl := range af.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Name == nil || !fn.Name.IsExported() || fn.Body == nil || fn.Recv != nil {
					continue
				}
				usesCtx, arity := viewParams(fn.Type.Params)
				if arity > 1 {
					continue
				}
				// A view function either takes *ui.Context (renders and
				// returns nothing) or is a builder: func(c *ui.Context)
				// ui.Element — it RETURNS the element it built. Both shapes
				// are switchable; what must be rejected is anything else
				// (func() error is the app's start-up function, and calling
				// it as a view would run the whole application).
				takesCtx := usesCtx && arity == 1
				if takesCtx {
					funcs = append(funcs, fn.Name.Name)
					continue
				}
				if arity == 0 && fn.Type.Results != nil && len(fn.Type.Results.List) == 0 && buildsUI(fn) {
					funcs = append(funcs, fn.Name.Name)
				}
			}
		}
		if len(funcs) == 0 {
			return nil
		}
		alias := pathIdent(path)
		if seenPkg[alias] {
			// Sanitising can collide (foo-bar and foo_bar both become
			// foo_bar). Keep both packages with a stable hash suffix instead
			// of silently dropping one package's views.
			sum := sha1.Sum([]byte(filepath.ToSlash(path)))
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
				Dir:     path,
				Ident:   alias + "." + fn,
				modPath: modPath,
			})
		}
		return nil
	})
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
			usesCtx, arity := viewParams(fn.Type.Params)
			if arity > 1 {
				continue // a view takes no arguments, or exactly a *ui.Context
			}
			if fn.Recv != nil && len(fn.Recv.List) > 0 {
				recv := typeName(fn.Recv.List[0].Type)
				score := 0
				if fn.Name.Name == "View" {
					score += 20
				}
				if usesCtx {
					score += 5
				}
				// A method that returns anything is an action, not a view:
				// (*T).Run() error is the app's start-up function, and calling
				// it as a view would run the whole application.
				if fn.Type.Results != nil && len(fn.Type.Results.List) > 0 {
					score = 0
				}
				if score > 0 {
					cands = append(cands, candidate{
						v:     viewInfo{Kind: "method", Name: fn.Name.Name, Recv: recv, UsesContext: usesCtx},
						score: score,
					})
				}
				continue
			}
			if usesCtx {
				cands = append(cands, candidate{
					v:     viewInfo{Kind: "func", Name: fn.Name.Name, UsesContext: true},
					score: 20,
				})
				continue
			}
			if arity == 0 && buildsUI(fn) {
				// Same rule for plain functions: Run() error opens the window
				// and blocks on the app loop; it must never be the view.
				if fn.Type.Results != nil && len(fn.Type.Results.List) > 0 {
					continue
				}
				score := 5
				if strings.HasSuffix(fn.Name.Name, "View") || fn.Name.Name == "App" {
					score += 10
				}
				cands = append(cands, candidate{v: viewInfo{Kind: "func", Name: fn.Name.Name}, score: score})
			}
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
				len(fn.Type.Results.List) > 0 && buildsUI(fn) {
				appRuns = append(appRuns, fn.Name.Name+"()")
				continue
			}
			// (*T).view(c *ui.Context): a private method with the right
			// signature — the view exists but the type is not reachable.
			if fn.Recv != nil && len(fn.Recv.List) > 0 && fn.Name.Name == "view" {
				if usesCtx, _ := viewParams(fn.Type.Params); usesCtx {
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

// viewParams reports whether a view takes *ui.Context and its arity.
func viewParams(params *ast.FieldList) (usesCtx bool, arity int) {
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
				usesCtx = true
			}
		}
	}
	return usesCtx, arity
}

// buildsUI reports whether fn's body builds ui.* elements.
func buildsUI(fn *ast.FuncDecl) bool {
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
			switch id.Name {
			case "ui", "ant", "s":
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
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		full := filepath.Join(dir, e.Name())
		if skippedByTagOverlay(full, override) {
			continue
		}
		out = append(out, full)
	}
	return out, nil
}

// skippedByTag drops files whose build constraints clearly exclude this host
// (js/wasm builds, ignore).
func skippedByTag(path string) bool {
	return skippedByTagOverlay(path, nil)
}

func skippedByTagOverlay(path string, override map[string][]byte) bool {
	b, err := func() ([]byte, error) {
		if b, ok := override[filepath.Clean(path)]; ok {
			return b, nil
		}
		return os.ReadFile(path)
	}()
	if err != nil {
		return true
	}
	text := string(b)
	if i := strings.Index(text, "\npackage "); i >= 0 {
		text = text[:i]
	}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "//go:build") {
			expr := strings.TrimSpace(strings.TrimPrefix(line, "//go:build"))
			if strings.Contains(expr, "wasm") || strings.Contains(expr, "ignore") {
				return true
			}
		}
	}
	return false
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
	files, err := packageFilesOverlay(dir, override)
	if err != nil {
		return false
	}
	for _, f := range files {
		var b []byte
		var err error
		if ob, ok := override[filepath.Clean(f)]; ok {
			b = ob
		} else {
			b, err = os.ReadFile(f)
		}
		if err != nil {
			continue
		}
		if strings.Contains(string(b), `"github.com/egoist/mygo/ui"`) {
			return true
		}
	}
	return false
}
