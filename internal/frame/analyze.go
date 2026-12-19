// Package frame turns mygo view code into a static HTML site without
// compiling the project.
//
// The app's packages are loaded with go/types (dependencies stay compiled),
// every view function (func(*ui.Context)) is discovered, its call tree is
// walked into a Node model, and that model is rendered as HTML.
//
// Honesty rules: runtime state is never guessed — dynamic text and unknown
// branches render as labeled placeholders; every run reports coverage so the
// user always knows how much of a page is real.
package frame

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/tools/go/packages"
)

// Options configures a run.
type Options struct {
	Project string // app module directory
	Pattern string // package patterns (default: ./...)
	Out     string // output directory
	Title   string
	UIPkg   string // mygo ui import path (default: github.com/egoist/mygo/ui)
	Check   bool   // after rendering, diff the wireframe against the real UI
}

// Stats summarizes a run. Coverage is exact: every component call and every
// style-method call lands in exactly one bucket, so the sum is the total.
type Stats struct {
	Views       int
	CompTotal   int // visual component factory calls
	CompMapped  int // rendered (bespoke mapping or signature-driven)
	CompNonVis  int // calls that return no Element: skipped by design
	StyleCalls  int
	StyleCSS    int
	StyleIgnore int // behavior/accessibility methods: no visual effect
	Cond        int
	Loop        int
	LoadMS      float64
	WalkMS      float64
	RenderMS    float64
}

type viewFunc struct {
	pkg    *packages.Package
	decl   *ast.FuncDecl
	name   string
	recv   string
	export bool
}

type analyzer struct {
	opts   Options
	fset   *token.FileSet
	pkgs   []*packages.Package
	views  []*viewFunc
	uiPath string
	st     Stats
	// signals holds the struct-field signals a constructor wires up
	// (a.page = ui.NewSignal(0) → key "a.page", init "0"): the state a
	// view reads before any view code runs.
	signals map[string]string
}

// Run analyzes the project and writes the site to opts.Out.
func Run(opts Options) (*Stats, error) {
	if opts.UIPkg == "" {
		opts.UIPkg = "github.com/egoist/mygo/ui"
	}
	if opts.Pattern == "" {
		opts.Pattern = "./..."
	}
	if opts.Title == "" {
		opts.Title = filepath.Base(opts.Project)
	}
	if abs, err := filepath.Abs(opts.Project); err == nil {
		opts.Project = abs
	}
	if abs, err := filepath.Abs(opts.Out); err == nil {
		opts.Out = abs
	}
	a := &analyzer{opts: opts, fset: token.NewFileSet()}

	t0 := time.Now()
	cfg := &packages.Config{
		Fset: a.fset,
		Mode: packages.NeedName | packages.NeedSyntax | packages.NeedTypes |
			packages.NeedTypesInfo | packages.NeedDeps | packages.NeedImports | packages.NeedModule,
		Dir:   opts.Project,
		Tests: false,
	}
	pkgs, err := packages.Load(cfg, opts.Pattern)
	if err != nil {
		return nil, err
	}
	app := filepath.Clean(opts.Project)
	for _, p := range pkgs {
		if p.Module == nil || p.Module.Dir == "" {
			continue
		}
		if !sameDir(p.Module.Dir, app) {
			continue // mygo/ui, ant, std: compiled, not analyzed
		}
		a.pkgs = append(a.pkgs, p)
	}
	sort.Slice(a.pkgs, func(i, j int) bool { return a.pkgs[i].PkgPath < a.pkgs[j].PkgPath })
	if len(a.pkgs) == 0 {
		return nil, fmt.Errorf("no packages matched %s under %s", opts.Pattern, app)
	}
	a.st.LoadMS = ms(time.Since(t0))
	if uiP := findUIPath(a.pkgs); uiP != "" {
		a.uiPath = uiP
	}

	t1 := time.Now()
	a.discoverSignals()
	a.collect()
	a.st.WalkMS = ms(time.Since(t1))

	t2 := time.Now()
	err = a.render()
	a.st.RenderMS = ms(time.Since(t2))
	if opts.Check {
		if cerr := a.Check(); cerr != nil {
			fmt.Fprintf(os.Stderr, "frame check: %v\n", cerr)
		}
	}
	return &a.st, err
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

// discoverSignals scans the analyzed packages for `x.field = ui.NewSignal(lit)`
// assignments (constructor form of the v1 state) so views reading x.field
// render live cells with the right initial value.
func (a *analyzer) discoverSignals() {
	a.signals = map[string]string{}
	for _, p := range a.pkgs {
		for _, f := range p.Syntax {
			ast.Inspect(f, func(n ast.Node) bool {
				assign, ok := n.(*ast.AssignStmt)
				if !ok || len(assign.Lhs) != 1 || len(assign.Rhs) != 1 {
					return true
				}
				sel, ok := assign.Lhs[0].(*ast.SelectorExpr)
				if !ok {
					return true
				}
				recv, ok := sel.X.(*ast.Ident)
				if !ok {
					return true
				}
				call, ok := assign.Rhs[0].(*ast.CallExpr)
				if !ok {
					return true
				}
				csel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || (csel.Sel.Name != "NewSignal" && csel.Sel.Name != "Signal") {
					return true
				}
				if pkg, _ := csel.X.(*ast.Ident); pkg == nil || pkg.Name != "ui" {
					return true
				}
				key := recv.Name + "." + sel.Sel.Name
				init := "null"
				if len(call.Args) == 1 {
					if lit, ok := call.Args[0].(*ast.BasicLit); ok {
						init = lit.Value
					}
				}
				a.signals[key] = init
				return true
			})
		}
	}
}

func sameDir(a, b string) bool {
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	if err1 == nil && err2 == nil {
		a, b = ra, rb
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

// findUIPath returns the mygo ui import path as seen by the analyzed packages.
func findUIPath(pkgs []*packages.Package) string {
	for _, p := range pkgs {
		for path := range p.Imports {
			if strings.HasSuffix(path, "/ui") && strings.Contains(path, "mygo") {
				return path
			}
		}
	}
	return "github.com/egoist/mygo/ui"
}

// collect finds view functions of both mygo generations:
//   - v0: funcs/methods taking exactly one *ui.Context, returning nothing
//   - v1: funcs/methods taking no arguments, returning nothing
//
// Test files are skipped.
func (a *analyzer) collect() {
	for _, p := range a.pkgs {
		for _, f := range p.Syntax {
			for _, d := range f.Decls {
				fn, ok := d.(*ast.FuncDecl)
				if !ok || fn.Body == nil {
					continue
				}
				tf, ok := p.TypesInfo.Defs[fn.Name].(*types.Func)
				if !ok {
					continue
				}
				sig := tf.Signature()
				if sig.Results().Len() != 0 {
					continue
				}
				// v0: the one parameter is *ui.Context.
				if sig.Params().Len() == 1 {
					pt, ok := sig.Params().At(0).Type().(*types.Pointer)
					if !ok {
						continue
					}
					named, ok := pt.Elem().(*types.Named)
					if !ok || named.Obj() == nil || named.Obj().Pkg() == nil {
						continue
					}
					if named.Obj().Pkg().Path() != a.uiPath {
						continue
					}
				} else if sig.Params().Len() != 0 {
					// v1 views take nothing; anything else is not a view.
					continue
				}
				recv := recvName(fn)
				name := p.PkgPath + "." + fn.Name.Name
				if recv != "" {
					name = p.PkgPath + "." + recv + "." + fn.Name.Name
				}
				a.views = append(a.views, &viewFunc{
					pkg: p, decl: fn, name: name, recv: recv, export: fn.Name.IsExported(),
				})
			}
		}
	}
	sort.Slice(a.views, func(i, j int) bool { return a.views[i].name < a.views[j].name })
	a.st.Views = len(a.views)
}

func recvName(fd *ast.FuncDecl) string {
	if fd.Recv != nil && len(fd.Recv.List) > 0 {
		if t, ok := fd.Recv.List[0].Type.(*ast.StarExpr); ok {
			if id, ok := t.X.(*ast.Ident); ok {
				return id.Name
			}
		}
		if id, ok := fd.Recv.List[0].Type.(*ast.Ident); ok {
			return id.Name
		}
	}
	return ""
}
