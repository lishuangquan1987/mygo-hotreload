package main

import (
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
		parsedFiles = append(parsedFiles, parsedFile{file: af, name: f})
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
				score := 5
				if strings.HasSuffix(fn.Name.Name, "View") || fn.Name.Name == "App" {
					score += 10
				}
				cands = append(cands, candidate{v: viewInfo{Kind: "func", Name: fn.Name.Name}, score: score})
			}
		}
	}
	if len(cands) == 0 {
		return nil, fmt.Errorf("no view found in %s: expected func (r *T) View(c *ui.Context), func XxxView(c *ui.Context) or a no-arg ui.* builder", dir)
	}
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].score > cands[j].score })
	p.view = cands[0].v
	if p.view.Kind == "method" {
		p.view.Ctor = findCtor(parsedFiles, p.view.Recv)
	}
	return p, nil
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
		if skippedByTag(full) {
			continue
		}
		out = append(out, full)
	}
	return out, nil
}

// skippedByTag drops files whose build constraints clearly exclude this host
// (js/wasm builds, ignore).
func skippedByTag(path string) bool {
	b, err := os.ReadFile(path)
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
	for _, dir := range dirs {
		if !importsMygoUI(dir) {
			continue
		}
		p, err := analyze(dir, modPath)
		if err != nil {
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
	return nil, fmt.Errorf("no previewable package under %s", root)
}

// importsMygoUI reports whether the package imports mygo's ui package.
func importsMygoUI(dir string) bool {
	files, err := packageFiles(dir)
	if err != nil {
		return false
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		if strings.Contains(string(b), `"github.com/egoist/mygo/ui"`) {
			return true
		}
	}
	return false
}
