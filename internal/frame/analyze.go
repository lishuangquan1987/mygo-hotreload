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
	"encoding/json"
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"math"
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
	// pkgSignals holds only package-level `var x = ui.NewSignal(...)` vars,
	// never struct-field aliases: a local variable called `size` must not
	// collide with a field `size` some constructor wired.
	pkgSignals map[string]string
	// fieldSignals keys a constructor-wired field by its declared owner type,
	// so ordinary fields with the same name are not mistaken for signals.
	fieldSignals map[string]string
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
			if err == nil {
				err = cerr
			}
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
	a.pkgSignals = map[string]string{}
	a.fieldSignals = map[string]string{}
	record := func(key string, call *ast.CallExpr) {
		init := "null"
		if len(call.Args) == 1 {
			if v, ok := a.staticInit(call.Args[0]); ok {
				init = v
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
					if !a.isUISignalCall(p, call) {
						return true
					}
					record(recv.Name+"."+sel.Sel.Name, call)
					if p.TypesInfo != nil && p.TypesInfo.TypeOf(sel.X) != nil {
						a.fieldSignals[fieldSignalKey(p.TypesInfo.TypeOf(sel.X), sel.Sel.Name)] = a.signals[recv.Name+"."+sel.Sel.Name]
					}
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
						if key == nil || !ok || !a.isUISignalCall(p, call) {
							continue
						}
						record(recv+"."+key.Name, call)
						if p.TypesInfo != nil && p.TypesInfo.TypeOf(lit) != nil {
							a.fieldSignals[fieldSignalKey(p.TypesInfo.TypeOf(lit), key.Name)] = a.signals[recv+"."+key.Name]
						}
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
						if call, ok := vsValue.(*ast.CallExpr); ok && a.isUISignalCall(p, call) {
							record(vs.Names[i].Name, call)
							// Package-level names collide across packages; key the
							// package-signal table by import path as well as name.
							a.pkgSignals[p.PkgPath+"\x00"+vs.Names[i].Name] = a.signals[vs.Names[i].Name]
						}
					}
				}
			}
		}
	}
}

func fieldSignalKey(t types.Type, field string) string {
	if ptr, ok := t.(*types.Pointer); ok {
		t = ptr.Elem()
	}
	if named, ok := t.(*types.Named); ok && named.Obj() != nil {
		path := ""
		if named.Obj().Pkg() != nil {
			path = named.Obj().Pkg().Path()
		}
		return path + "." + named.Obj().Name() + "." + field
	}
	return types.TypeString(t, nil) + "." + field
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

// isUISignalCall uses the resolved function's package path so an aliased
// import (`import u ".../ui"; u.NewSignal(...)`) is recognised too.
func (a *analyzer) isUISignalCall(p *packages.Package, call *ast.CallExpr) bool {
	csel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || (csel.Sel.Name != "NewSignal" && csel.Sel.Name != "Signal") {
		return false
	}
	if p != nil && p.TypesInfo != nil {
		if fn, ok := p.TypesInfo.Uses[csel.Sel].(*types.Func); ok && fn.Pkg() != nil {
			return fn.Pkg().Path() == a.uiPath
		}
	}
	return isUISignalNew(call)
}

// staticInit evaluates a compile-time constant initializer and returns a JSON
// value. The page embeds these bytes inside a JSON array in data-state: raw
// Go syntax (1 + 2, 1_000, 'x') is not JSON and makes JSON.parse disable every
// live interaction on the page.
func (a *analyzer) staticInit(expr ast.Expr) (string, bool) {
	if a == nil || expr == nil {
		return "", false
	}
	for _, p := range a.pkgs {
		if p == nil || p.TypesInfo == nil {
			continue
		}
		tv, ok := p.TypesInfo.Types[expr]
		if !ok || tv.Value == nil {
			continue
		}
		return constantJSON(tv.Value)
	}
	// Tests (and syntax-only passes) have no TypesInfo; fold simple constant
	// expressions anyway so a literal initializer remains usable.
	if v, ok := syntaxConst(expr); ok {
		return constantJSON(v)
	}
	return "", false
}

func syntaxConst(e ast.Expr) (v constant.Value, ok bool) {
	defer func() {
		if recover() != nil {
			v, ok = nil, false
		}
	}()
	return syntaxConstInner(e)
}

func syntaxConstInner(e ast.Expr) (constant.Value, bool) {
	switch x := e.(type) {
	case *ast.ParenExpr:
		return syntaxConstInner(x.X)
	case *ast.BasicLit:
		v := constant.MakeFromLiteral(x.Value, x.Kind, 0)
		return v, v.Kind() != constant.Unknown
	case *ast.Ident:
		switch x.Name {
		case "true":
			return constant.MakeBool(true), true
		case "false":
			return constant.MakeBool(false), true
		}
	case *ast.UnaryExpr:
		v, ok := syntaxConstInner(x.X)
		if !ok {
			return nil, false
		}
		switch x.Op {
		case token.SUB, token.ADD:
			return constant.UnaryOp(x.Op, v, 0), true
		case token.NOT:
			return constant.UnaryOp(x.Op, v, 0), true
		}
	case *ast.BinaryExpr:
		a, aok := syntaxConstInner(x.X)
		b, bok := syntaxConstInner(x.Y)
		if !aok || !bok {
			return nil, false
		}
		switch x.Op {
		case token.ADD, token.SUB, token.MUL, token.QUO, token.REM,
			token.EQL, token.NEQ, token.LSS, token.LEQ, token.GTR, token.GEQ,
			token.LAND, token.LOR:
			return constant.BinaryOp(a, x.Op, b), true
		}
	}
	return nil, false
}

func constantJSON(v constant.Value) (string, bool) {
	switch v.Kind() {
	case constant.Bool:
		return strconv.FormatBool(constant.BoolVal(v)), true
	case constant.String:
		b, err := json.Marshal(constant.StringVal(v))
		return string(b), err == nil
	case constant.Int:
		if i, ok := constant.Int64Val(v); ok {
			return strconv.FormatInt(i, 10), true
		}
		if u, ok := constant.Uint64Val(v); ok {
			return strconv.FormatUint(u, 10), true
		}
	case constant.Float:
		f, ok := constant.Float64Val(v)
		if !ok || math.IsInf(f, 0) || math.IsNaN(f) {
			return "", false
		}
		b, err := json.Marshal(f)
		return string(b), err == nil
	}
	return "", false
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
	type candidate struct {
		pkg     *packages.Package
		decl    *ast.FuncDecl
		fn      *types.Func
		name    string
		recv    string
		export  bool
		context bool
	}
	type fnNode struct {
		pkg  *packages.Package
		decl *ast.FuncDecl
		fn   *types.Func
	}
	var cands []*candidate
	var allFns []*fnNode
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
				// Helpers with parameters are not page candidates, but a view can
				// build its whole UI by calling one; keep them in the reachability
				// graph below.
				allFns = append(allFns, &fnNode{pkg: p, decl: fn, fn: tf})
				if fn.Name.Name == "main" || fn.Name.Name == "init" {
					continue // process lifecycle, not a renderable view
				}
				sig := tf.Signature()
				if sig.Results().Len() != 0 {
					continue
				}
				ctxOnly := false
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
					ctxOnly = true
				} else if sig.Params().Len() != 0 {
					// v1 views take nothing; anything else is not a view.
					continue
				}
				recv := recvName(fn)
				name := p.PkgPath + "." + fn.Name.Name
				if recv != "" {
					name = p.PkgPath + "." + recv + "." + fn.Name.Name
				}
				cands = append(cands, &candidate{
					pkg: p, decl: fn, fn: tf, name: name, recv: recv,
					export: fn.Name.IsExported(), context: ctxOnly,
				})
			}
		}
	}
	// v0 signatures are unambiguous. A v1 function has the same signature as
	// dozens of exported lifecycle helpers (func initialize()), so require
	// that it (transitively) builds a visual ui.Element: a pure non-view
	// function must not become a renderable page or a side-effecting -check
	// target.
	good := map[string]bool{}
	callsGood := func(fd *ast.FuncDecl, p *packages.Package) bool {
		found := false
		ast.Inspect(fd.Body, func(n ast.Node) bool {
			if found {
				return false
			}
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			obj := calledFrameFunc(p, call.Fun)
			if obj != nil && good[obj.FullName()] {
				found = true
				return false
			}
			return true
		})
		return found
	}
	hasUI := func(fd *ast.FuncDecl, p *packages.Package) bool {
		found := false
		ast.Inspect(fd.Body, func(n ast.Node) bool {
			if found {
				return false
			}
			if call, ok := n.(*ast.CallExpr); ok {
				if tv, foundTV := p.TypesInfo.Types[call]; foundTV && frameUIElementType(tv.Type, a.uiPath) {
					found = true
					return false
				}
			}
			return true
		})
		return found
	}
	for _, c := range cands {
		if c.context {
			good[c.fn.FullName()] = true
		}
	}
	for _, f := range allFns {
		if hasUI(f.decl, f.pkg) {
			good[f.fn.FullName()] = true
		}
	}
	for changed := true; changed; {
		changed = false
		for _, f := range allFns {
			if good[f.fn.FullName()] {
				continue
			}
			if callsGood(f.decl, f.pkg) {
				good[f.fn.FullName()] = true
				changed = true
			}
		}
	}
	for _, c := range cands {
		if !good[c.fn.FullName()] {
			continue
		}
		a.views = append(a.views, &viewFunc{
			pkg: c.pkg, decl: c.decl, name: c.name, recv: c.recv, export: c.export,
		})
	}
	sort.Slice(a.views, func(i, j int) bool { return a.views[i].name < a.views[j].name })
	a.st.Views = len(a.views)
}

func calledFrameFunc(p *packages.Package, fun ast.Expr) *types.Func {
	for {
		switch x := fun.(type) {
		case *ast.ParenExpr:
			fun = x.X
			continue
		case *ast.IndexExpr:
			fun = x.X
			continue
		case *ast.IndexListExpr:
			fun = x.X
			continue
		}
		break
	}
	if p.TypesInfo == nil {
		return nil
	}
	var obj types.Object
	switch x := fun.(type) {
	case *ast.Ident:
		obj = p.TypesInfo.Uses[x]
	case *ast.SelectorExpr:
		if sel, ok := p.TypesInfo.Selections[x]; ok && sel != nil {
			obj = sel.Obj()
		} else {
			obj = p.TypesInfo.Uses[x.Sel]
		}
	}
	fn, _ := obj.(*types.Func)
	return fn
}

func frameUIElementType(t types.Type, uiPath string) bool {
	if ptr, ok := t.(*types.Pointer); ok {
		t = ptr.Elem()
	}
	named, ok := t.(*types.Named)
	if !ok || named.Obj() == nil || named.Obj().Pkg() == nil {
		return false
	}
	return named.Obj().Pkg().Path() == uiPath && strings.Contains(named.Obj().Name(), "Element")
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
