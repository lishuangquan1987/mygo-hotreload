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
	"strconv"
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

// discoverSignals scans the analyzed packages for the constructor forms of
// the v1 state, so views reading them render live cells with the right
// initial value:
//   - `x.field = ui.NewSignal(lit)` assignments → key "x.field"
//   - `&App{page: ui.NewSignal(0), …}` — wherever it appears: a package var,
//     or the composite literal a constructor returns → key "recv.field"
//   - package-level `var clicks = ui.NewSignal(0)` → key "clicks"
func (a *analyzer) discoverSignals() {
	a.signals = map[string]string{}
	record := func(key string, call *ast.CallExpr) {
		init := "null"
		if len(call.Args) == 1 {
			if lit, ok := call.Args[0].(*ast.BasicLit); ok {
				init = signalInit(lit)
			}
		}
		a.signals[key] = init
	}
	for _, p := range a.pkgs {
		for _, f := range p.Syntax {
			for _, d := range f.Decls {
				// (a) assignments x.field = ui.NewSignal(lit), wherever they
				// appear (a constructor body, an if-init) …
				ast.Inspect(d, func(n ast.Node) bool {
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
					if !isUISignalNew(call) {
						return true
					}
					record(recv.Name+"."+sel.Sel.Name, call)
					return true
				})
				// … and (b) every composite literal anywhere in the decl
				// (a package var or the literal a constructor returns):
				// &App{page: ui.NewSignal(0), …} → key "recv.field", plus the
				// bare "field" alias: views read the field through whatever
				// receiver name their method declares, which the AST scan
				// cannot know; signalCell falls back to the bare-field key.
				ast.Inspect(d, func(n ast.Node) bool {
					lit, ok := n.(*ast.CompositeLit)
					if !ok {
						return true
					}
					recv := "a"
					if unary, ok2 := lit.Type.(*ast.StarExpr); ok2 {
						if id, ok3 := unary.X.(*ast.Ident); ok3 {
							recv = strings.ToLower(id.Name[:1]) + id.Name[1:]
						}
					} else if id, ok2 := lit.Type.(*ast.Ident); ok2 {
						recv = strings.ToLower(id.Name[:1]) + id.Name[1:]
					}
					for _, el := range lit.Elts {
						kv, ok := el.(*ast.KeyValueExpr)
						if !ok {
							continue
						}
						key, _ := kv.Key.(*ast.Ident)
						call, ok := kv.Value.(*ast.CallExpr)
						if key == nil || !ok || !isUISignalNew(call) {
							continue
						}
						record(recv+"."+key.Name, call)
						record(key.Name, call)
					}
					return true
				})
				// (c) package-level `var clicks = ui.NewSignal(0)`: the
				// signal variable itself, not a field of a struct.
				gd, ok := d.(*ast.GenDecl)
				if !ok || gd.Tok != token.VAR {
					continue
				}
				for _, spec := range gd.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok {
						continue
					}
					for i, vsValue := range vs.Values {
						if i >= len(vs.Names) {
							break
						}
						if call, ok := vsValue.(*ast.CallExpr); ok && isUISignalNew(call) {
							record(vs.Names[i].Name, call)
						}
					}
				}
			}
		}
	}
}

// isUISignalNew reports whether the call is ui.NewSignal(...) / ui.Signal(...)
// (either generation's spelling).
func isUISignalNew(call *ast.CallExpr) bool {
	csel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || (csel.Sel.Name != "NewSignal" && csel.Sel.Name != "Signal") {
		return false
	}
	pkg, _ := csel.X.(*ast.Ident)
	return pkg != nil && pkg.Name == "ui"
}

// signalInit normalizes a literal initializer into a JSON-safe value for the
// page's data-state: string literals are unquoted and re-encoded with %q,
// numerics pass through as-is. Raw source text (backtick raw strings, rune
// literals like '0') is NOT valid JSON and would make the page's
// JSON.parse throw, killing every live expression on the page.
func signalInit(lit *ast.BasicLit) string {
	switch lit.Kind {
	case token.STRING:
		s, err := strconv.Unquote(lit.Value)
		if err != nil {
			return "null"
		}
		return strconv.Quote(s)
	case token.CHAR:
		s, err := strconv.Unquote(lit.Value)
		if err != nil || len(s) == 0 {
			return "null"
		}
		return strconv.Quote(s)
	case token.INT, token.FLOAT:
		return lit.Value
	}
	return "null"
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
