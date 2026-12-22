package frame

// walk.go: AST → Node model.
//
// The walker understands the idioms mygo view code actually uses:
//   - builder chains:  row := ui.Row(c).Gap(8).AlignItems(ui.Center)
//   - children:        row.Children(func() { … })   and trailing func args
//   - local recursion: View → pageColumn → pageBody → sample pages
//   - control flow:    if / for / switch stay in the tree as labeled blocks

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"os"
	"strconv"
	"strings"

	"golang.org/x/tools/go/packages"
)

// Node is one element of the view model.
type Node struct {
	Kind     string // container,text,comp,cond,loop,case,ph,page
	Tag      string // resolved call for attribution: "ui.Row", "ant.Button"
	Comp     string // renderer key: row,col,box,text,button,input,tag,…
	Attr     map[string]string
	Classes  []string
	Text     string
	Label    string // source text of a condition / loop header
	Args     string // summarized args for placeholders
	Children []*Node
	Dyn      bool              // runtime-dependent somewhere inside
	Live     *compState        // page root only: the cells this page declares
	lit      *ast.CompositeLit // a slice literal bound to this name (items := []T{…})

	// Live parts, compiled for the page runtime (see live.go). A node with
	// any of these re-renders when the state it reads changes.
	//
	//   Cond    JS boolean: only the matching branch is shown
	//   TextJS  JS string: the node's text, re-evaluated on every change
	//   Count   JS number: iterations of a loop
	//   OnClick JS statements run when the control is activated
	//   Bind    name of the cell a text input writes into (two-way)
	//   Cell    the ui.Local cell a text node reads (*x)
	Cond, TextJS, Count, OnClick, OnChange, Bind, Cell string
}

type scope struct {
	parent *scope
	vars   map[string]*Node
	a      *analyzer
	pkg    *packages.Package
	state  *compState // the page's declared state cells and handlers
	// ctxVar is the name of the enclosing v0 view's *ui.Context parameter
	// ("c" in the gallery): a bare identifier of that name at a component
	// call's head is the context argument, not a label.
	ctxVar string
	// jsLocals maps event-handler parameters (e.g. the v in OnChange(func(v string)))
	// to JS names available inside that generated handler only.
	jsLocals map[string]string
	// cellScope distinguishes local state declarations of separate helper
	// invocations. cellAlias maps a Go variable name in this scope to the
	// unique compState key declared at its source position.
	cellScope string
	cellAlias map[string]string
}

func (s *scope) child() *scope {
	alias := map[string]string{}
	for k, v := range s.cellAlias {
		alias[k] = v
	}
	return &scope{parent: s, vars: map[string]*Node{}, a: s.a, pkg: s.pkg, state: s.state, ctxVar: s.ctxVar, jsLocals: s.jsLocals, cellScope: s.cellScope, cellAlias: alias}
}

func (s *scope) varScope() *scope {
	return s.child()
}

func (s *scope) jsLocal(name string) (string, bool) {
	for cur := s; cur != nil; cur = cur.parent {
		if v, ok := cur.jsLocals[name]; ok {
			return v, true
		}
	}
	return "", false
}

func (s *scope) get(name string) (*Node, bool) {
	for cur := s; cur != nil; cur = cur.parent {
		if n, ok := cur.vars[name]; ok {
			return n, true
		}
	}
	return nil, false
}

type walker struct {
	a        *analyzer
	fset     *token.FileSet
	visiting map[string]bool
	scopeSeq int
	// srcCache holds the bytes of source files exprText has already read:
	// conditions and loop headers are rendered per expression, and re-reading
	// the file from disk each time dominated walk time on large views.
	srcCache map[string][]byte
}

func (w *walker) nextCellScope() string {
	w.scopeSeq++
	return fmt.Sprintf("q%d_", w.scopeSeq)
}

func (a *analyzer) newWalker() *walker {
	return &walker{a: a, fset: a.fset, visiting: map[string]bool{}, srcCache: map[string][]byte{}}
}

// walkFunc renders one view function's body into nodes.
func (w *walker) walkFunc(v *viewFunc) *Node {
	root := &Node{Kind: "page", Comp: "page", Tag: v.name}
	sc := &scope{vars: map[string]*Node{}, a: w.a, pkg: v.pkg, ctxVar: paramNames(v.decl), state: newCompState(),
		cellAlias: map[string]string{}}
	w.stmts(v.decl.Body.List, root, sc)
	root.Live = sc.state
	return root
}

// paramNames returns the view's first parameter name ("c" for a v0 view,
// "" for a v1 view that takes nothing).
func paramNames(fd *ast.FuncDecl) string {
	if fd.Type.Params != nil && len(fd.Type.Params.List) > 0 && len(fd.Type.Params.List[0].Names) > 0 {
		return fd.Type.Params.List[0].Names[0].Name
	}
	return ""
}

func (w *walker) stmts(stmts []ast.Stmt, parent *Node, sc *scope) {
	for _, s := range stmts {
		w.stmt(s, parent, sc)
	}
}

func (w *walker) stmt(s ast.Stmt, parent *Node, sc *scope) {
	switch st := s.(type) {
	case *ast.AssignStmt:
		// saved := ui.Local(row, "key", func() bool { return false })
		// declares a state cell the rest of the view reads through *saved.
		// saved := ui.NewSignal(false) is the v1 form: a Signal reads as a
		// value and writes through .Set/.Update.
		if len(st.Lhs) == 1 && len(st.Rhs) == 1 {
			if id, ok := st.Lhs[0].(*ast.Ident); ok {
				if w.declareLocal(id.Name, st.Rhs[0], sc) {
					return
				}
				if w.declareSignal(id.Name, st.Rhs[0], sc) {
					return
				}
			}
		}
		for i, rhs := range st.Rhs {
			// items := []ant.StepItem{…} is not an element; it is data a
			// later ant.Steps(c, cur, items) renders. Remember the literal
			// under the name so the component walker can find it.
			if lit, ok := rhs.(*ast.CompositeLit); ok && len(st.Lhs) == 1 && i == 0 {
				if id, ok := st.Lhs[0].(*ast.Ident); ok && id.Name != "_" {
					sc.vars[id.Name] = &Node{Kind: "data", Tag: "slice", lit: lit}
					continue
				}
			}
			call, ok := rhs.(*ast.CallExpr)
			if !ok {
				continue
			}
			n, kids := w.chain(call, sc)
			if n == nil {
				continue
			}
			n.Children = append(n.Children, kids...)
			parent.Children = append(parent.Children, n)
			if i == 0 && len(st.Lhs) == 1 {
				if id, ok := st.Lhs[0].(*ast.Ident); ok && id.Name != "_" {
					sc.vars[id.Name] = n
				}
			}
		}
	case *ast.ExprStmt:
		// ui.Show(sig, func() { … }) — the v1 conditional: the block shows
		// while the signal is truthy, the counterpart of v0's `if *saved`.
		if call, ok := st.X.(*ast.CallExpr); ok && w.isUIShow(call, sc) {
			w.emitShow(call, parent, sc)
			return
		}
		if call, ok := st.X.(*ast.CallExpr); ok {
			n, kids := w.chain(call, sc)
			if n == nil {
				return
			}
			n.Children = append(n.Children, kids...)
			parent.Children = append(parent.Children, n)
		}
	case *ast.IfStmt:
		if st.Init != nil {
			w.stmt(st.Init, parent, sc)
		}
		// `if ui.Button(c, "Save").Clicked() { … }` builds the control AND
		// tests it: emit the control (with the guard attached), not just a
		// cond node — otherwise the button vanishes from the wireframe.
		if g, ok := w.guardComponent(st.Cond, sc); ok {
			n := g
			n.Label = w.exprText(st.Cond)
			if js, ok := w.expr(st.Cond, sc); ok {
				n.Cond = js // a live guard when the condition compiles
			}
			n.Dyn = true // a runtime-tested control is never fully static
			then := &Node{Kind: "case", Label: "then"}
			w.walkBlock(st.Body, then, sc)
			n.Children = append(n.Children, then)
			if st.Else != nil {
				els := &Node{Kind: "case", Label: "else"}
				if b, ok := st.Else.(*ast.BlockStmt); ok {
					w.walkBlock(b, els, sc)
				} else {
					w.stmt(st.Else, els, sc)
				}
				n.Children = append(n.Children, els)
			}
			// The body is what the click does: compile the state moves it
			// makes, the same way a builder-method handler is compiled.
			if js, ok, partial := w.stmtsJSPartial(st.Body.List, sc); ok {
				if n.OnClick != "" {
					// A builder chain may already have registered an OnClick
					// before the terminal .Clicked(); both run in Go.
					n.OnClick += "\n" + js
				} else {
					n.OnClick = js
				}
				if partial || n.Attr["data-partial"] != "" {
					n.Attr["data-partial"] = "1"
				}
			} else {
				n.Args = strings.TrimSpace(n.Args + " «onClick»")
			}
			parent.Children = append(parent.Children, n)
			w.a.st.Cond++
			return
		}
		n := &Node{Kind: "cond", Label: w.exprText(st.Cond)}
		if js, ok := w.expr(st.Cond, sc); ok {
			n.Cond = js // a live guard: the page shows the branch that is true now
			n.Dyn = true
		}
		then := &Node{Kind: "case", Label: "then"}
		w.walkBlock(st.Body, then, sc)
		n.Children = append(n.Children, then)
		if st.Else != nil {
			els := &Node{Kind: "case", Label: "else"}
			if b, ok := st.Else.(*ast.BlockStmt); ok {
				w.walkBlock(b, els, sc)
			} else {
				w.stmt(st.Else, els, sc)
			}
			n.Children = append(n.Children, els)
		}
		parent.Children = append(parent.Children, n)
		w.a.st.Cond++
	case *ast.ForStmt:
		n := &Node{Kind: "loop", Label: w.exprText(st.Cond)}
		w.setLoopCount(n, st, sc)
		w.walkBlock(st.Body, n, sc)
		parent.Children = append(parent.Children, n)
		w.a.st.Loop++
	case *ast.RangeStmt:
		n := &Node{Kind: "loop", Label: w.rangeLabel(st)}
		if js, ok := w.rangeCount(st.X, sc); ok {
			n.Count = js
		}
		w.walkBlock(st.Body, n, sc)
		parent.Children = append(parent.Children, n)
		w.a.st.Loop++
	case *ast.SwitchStmt:
		for _, c := range st.Body.List {
			cc, ok := c.(*ast.CaseClause)
			if !ok {
				continue
			}
			label := "default"
			if len(cc.List) > 0 {
				label = w.exprText(cc.List[0])
			}
			n := &Node{Kind: "case", Label: label}
			w.stmts(cc.Body, n, sc)
			parent.Children = append(parent.Children, n)
		}
		w.a.st.Cond++
	}
}

// setLoopCount compiles a conventional counting for loop
// (`for i := start; i < end; i++`) to the page runtime. The init and post
// statements are checked too: ignoring a non-zero start or a non-unit step
// would render the wrong number of rows while claiming to be live.
func (w *walker) setLoopCount(n *Node, st *ast.ForStmt, sc *scope) {
	as, ok := st.Init.(*ast.AssignStmt)
	if !ok || as.Tok != token.DEFINE || len(as.Lhs) != 1 || len(as.Rhs) != 1 {
		return
	}
	loopVar, ok := as.Lhs[0].(*ast.Ident)
	if !ok {
		return
	}
	start, ok := intLiteral(as.Rhs[0])
	if !ok {
		return
	}
	bin, ok := st.Cond.(*ast.BinaryExpr)
	if !ok || (bin.Op != token.LSS && bin.Op != token.LEQ) {
		return
	}
	lhs, ok := bin.X.(*ast.Ident)
	if !ok || lhs.Name != loopVar.Name {
		return
	}
	unitStep := false
	switch post := st.Post.(type) {
	case *ast.IncDecStmt:
		id, ok := post.X.(*ast.Ident)
		unitStep = ok && id.Name == loopVar.Name && post.Tok == token.INC
	case *ast.AssignStmt:
		id, ok := post.Lhs[0].(*ast.Ident)
		if ok && id.Name == loopVar.Name && post.Tok == token.ADD_ASSIGN && len(post.Rhs) == 1 {
			if one, ok := intLiteral(post.Rhs[0]); ok && one == 1 {
				unitStep = true
			}
		}
	}
	if !unitStep {
		return
	}
	endJS, ok := w.expr(bin.Y, sc)
	if !ok {
		return
	}
	if start == 0 && bin.Op == token.LSS {
		n.Count = endJS
		return
	}
	adj := start
	if bin.Op == token.LEQ {
		adj--
	}
	n.Count = fmt.Sprintf("Math.max(0, (%s) - %d)", endJS, adj)
}

func intLiteral(e ast.Expr) (int, bool) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.INT {
		return 0, false
	}
	v, err := strconv.ParseInt(strings.ReplaceAll(lit.Value, "_", ""), 0, 64)
	if err != nil {
		return 0, false
	}
	return int(v), true
}

func (w *walker) walkBlock(b *ast.BlockStmt, parent *Node, sc *scope) {
	if b == nil {
		return
	}
	// A Go block introduces a lexical scope: locals declared inside (signals,
	// builders, loop variables) must not overwrite the enclosing one's cell
	// aliases after the branch ends.
	w.stmts(b.List, parent, sc.child())
}

type methodCall struct {
	sel  string
	args []ast.Expr
}

// chain decomposes a call chain and emits its node. Builder variables mutate
// their node in place (already emitted), everything else emits now.
func (w *walker) chain(call *ast.CallExpr, sc *scope) (*Node, []*Node) {
	if _, ok := call.Fun.(*ast.Ident); ok {
		// Plain local function call (header()): there is no package-qualified
		// factory to resolve, but resolveFunc knows the local declaration.
		return w.localOrPh(call, sc)
	}
	var methods []methodCall
	cur := call
	for {
		sel, ok := cur.Fun.(*ast.SelectorExpr)
		if !ok {
			break
		}
		methods = append([]methodCall{{sel.Sel.Name, cur.Args}}, methods...)
		if id, ok := sel.X.(*ast.Ident); ok {
			if n, ok2 := sc.get(id.Name); ok2 {
				w.applyMethods(n, methods, sc)
				return nil, nil // builder var: mutate the node already emitted
			}
			if _, _, _, known := w.resolveCall(cur, sc); known {
				// package-qualified factory or component: ui.Row / ant.Button / …
				return w.emit(cur, methods, sc)
			}
			return w.localOrPh(cur, sc)
		}
		switch x := sel.X.(type) {
		case *ast.CallExpr:
			cur = x
		default:
			return nil, nil
		}
	}
	return w.emit(cur, methods, sc)
}

// emit builds the node for a chain rooted at cur (a factory call).
func (w *walker) emit(cur *ast.CallExpr, methods []methodCall, sc *scope) (*Node, []*Node) {
	pkgName, fnName, native, _ := w.resolveCall(cur, sc)
	if pkgName == "" {
		return nil, nil
	}
	tag := pkgName + "." + fnName
	var comp string
	if native {
		comp = uiComp(fnName)
	} else {
		comp = "ant:" + fnName
	}

	// 只有返回 ui.Element 的调用才是可视组件；其余是取值器/副作用调用。
	if !w.returnsElement(cur, sc) {
		w.a.st.CompNonVis++
		return nil, nil
	}
	w.a.st.CompTotal++

	// 精确映射表之外的组件：按签名渲染（字符串→文案，函数→子树）。
	if comp == "" || strings.HasPrefix(comp, "ant:") {
		comp = "generic"
	}
	n := &Node{Kind: "container", Tag: tag, Comp: comp, Attr: map[string]string{}}

	w.applyArgs(n, cur.Args, sc)
	w.applyMethods(n, methods, sc)
	w.a.st.CompMapped++
	return n, nil
}

// returnsElement reports whether a call produces a visual element.
func (w *walker) returnsElement(call *ast.CallExpr, sc *scope) bool {
	if sc.pkg == nil || sc.pkg.TypesInfo == nil {
		return true // without type info, assume visual (keeps output complete)
	}
	tv, ok := sc.pkg.TypesInfo.Types[call]
	if !ok || tv.Type == nil {
		return false // no result: a side-effect call
	}
	// Constructors may return a pointer to the element type
	// (*ui.ListElement[T,K] behind ant.List): look through the pointer.
	if pt, ok := tv.Type.(*types.Pointer); ok {
		tv.Type = pt.Elem()
	}
	named, ok := tv.Type.(*types.Named)
	if !ok {
		return false
	}
	obj := named.Obj()
	if obj == nil || obj.Pkg() == nil || obj.Pkg().Path() != sc.a.uiPath {
		return false
	}
	if obj.Name() == "Element" {
		return true
	}
	// Instantiated generic elements (ui.ListElement[T,K] behind ui.List /
	// ant.List) are visual too: any mygo ui type named *Element is one.
	return strings.HasSuffix(obj.Name(), "Element")
}

// resolveCall names the called function: (pkgName, funcName, isNative, ok).
func (w *walker) resolveCall(call *ast.CallExpr, sc *scope) (string, string, bool, bool) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return "", "", false, false
	}
	id, ok := sel.X.(*ast.Ident)
	if !ok {
		return "", "", false, false
	}
	// Without type info (a parse-only walk, as in tests) fall back to the
	// identifier: ui.* is the native layer, anything else a library pack.
	if sc.pkg == nil || sc.pkg.TypesInfo == nil {
		return id.Name, sel.Sel.Name, id.Name == "ui", true
	}
	obj, ok := sc.pkg.TypesInfo.Uses[id]
	if !ok {
		return "", "", false, false
	}
	pn, ok := obj.(*types.PkgName)
	if !ok {
		return "", "", false, false
	}
	path := pn.Imported().Path()
	// Use the package's declared name, not the local import alias: component
	// dispatch keys on "ui"/"ant" (import a ".../ant"; a.Button must still be
	// the ant mapping, not a generic placeholder).
	return pn.Imported().Name(), sel.Sel.Name, path == w.a.uiPath, true
}

// localOrPh handles calls whose callee is not a package-qualified factory:
// either a local function (recurse) or an unknown expression (drop).
func (w *walker) localOrPh(call *ast.CallExpr, sc *scope) (*Node, []*Node) {
	path, vf, ok := w.a.resolveFunc(sc.pkg, call)
	if !ok || vf == nil {
		return nil, nil
	}
	key := path + "." + funcNameOf(call)
	if w.visiting[key] {
		return nil, nil
	}
	w.visiting[key] = true
	defer delete(w.visiting, key)
	root := &Node{Kind: "page", Comp: "page", Tag: key}
	// Share the enclosing view's state: signals declared inside a helper are
	// evaluated by the page runtime, which only knows the root's cells.
	w.walkDeclBody(vf, root, sc.state)
	return root, nil
}

// guardComponent emits the visual component a condition is rooted at:
// `if ui.Button(c, "Save").Clicked() { … }` both builds the button and tests
// it, so the wireframe must render the button, not only the guard. ok is
// false when the condition has no component root (a plain state guard, a
// comparison, a method on a builder variable): the cond-node path applies.
func (w *walker) guardComponent(cond ast.Expr, sc *scope) (*Node, bool) {
	call, ok := cond.(*ast.CallExpr)
	if !ok {
		return nil, false
	}
	// Decompose the chain top-down exactly as chain() does. The last entry
	// is the factory, the first the terminal predicate (.Clicked()/…).
	var methods []methodCall
	cur := call
	for {
		sel, ok := cur.Fun.(*ast.SelectorExpr)
		if !ok {
			return nil, false
		}
		methods = append([]methodCall{{sel.Sel.Name, cur.Args}}, methods...)
		x, isCall := sel.X.(*ast.CallExpr)
		if !isCall {
			break
		}
		cur = x
	}
	// The chain must end at a package-qualified factory (ui.Button / ant.X):
	// `if b.Clicked()` on a builder variable has no component root here —
	// that node was already emitted where the variable was built.
	if len(methods) < 2 {
		return nil, false
	}
	// Only predicates that actually mean "activated by a click" may turn the
	// then-block into an OnClick handler. A terminal .Focused() / .Disabled()
	// is a condition, not a click action.
	terminal := methods[len(methods)-1].sel
	if terminal != "Clicked" && terminal != "Pressed" {
		return nil, false
	}
	if pkgName, _, _, known := w.resolveCall(cur, sc); !known || pkgName == "" {
		return nil, false
	}
	methods = methods[:len(methods)-1] // drop the terminal predicate
	n, kids := w.emit(cur, methods, sc)
	if n == nil {
		return nil, false
	}
	n.Children = append(n.Children, kids...)
	return n, true
}

func funcNameOf(call *ast.CallExpr) string {
	switch f := call.Fun.(type) {
	case *ast.Ident:
		return f.Name
	case *ast.SelectorExpr:
		return f.Sel.Name
	}
	return "?"
}

// rangeLabel renders a range statement's header text.
func (w *walker) rangeLabel(st *ast.RangeStmt) string {
	if st.X != nil {
		return "range " + w.exprText(st.X)
	}
	return "range …"
}

// exprText renders an expression's source text for labels (conditions/loops).
func (w *walker) exprText(e ast.Expr) string {
	if e == nil {
		return ""
	}
	start := w.fset.Position(e.Pos())
	end := w.fset.Position(e.End())
	if start.Filename != end.Filename {
		return ""
	}
	b := w.fileBytes(start.Filename)
	if b == nil || start.Offset >= len(b) || end.Offset > len(b) {
		return ""
	}
	return strings.ReplaceAll(strings.TrimSpace(string(b[start.Offset:end.Offset])), "\n", " ")
}

// fileBytes reads a source file once per run and caches its bytes.
func (w *walker) fileBytes(name string) []byte {
	if w.srcCache == nil {
		w.srcCache = map[string][]byte{}
	}
	if b, ok := w.srcCache[name]; ok {
		return b
	}
	b, err := os.ReadFile(name)
	w.srcCache[name] = b
	if err != nil {
		return nil
	}
	return b
}

func (w *walker) walkDeclBody(v *viewFunc, parent *Node, state *compState) {
	if state == nil {
		state = newCompState()
	}
	sc := &scope{vars: map[string]*Node{}, a: w.a, pkg: v.pkg, ctxVar: paramNames(v.decl), state: state,
		cellScope: w.nextCellScope(), cellAlias: map[string]string{}}
	w.stmts(v.decl.Body.List, parent, sc)
}

// isUIShow reports whether the call is ui.Show(sig, body) — the v1 conditional
// block wired to a signal.
func (w *walker) isUIShow(call *ast.CallExpr, sc *scope) bool {
	_, fnName, native, _ := w.resolveCall(call, sc)
	return native && fnName == "Show"
}

// emitShow renders ui.Show(sig, func() { … }) as a live conditional whose
// guard is the signal's cell read. Degenerate calls (ui.Show() with nothing
// to show) render an honest empty branch instead of panicking.
func (w *walker) emitShow(call *ast.CallExpr, parent *Node, sc *scope) {
	n := &Node{Kind: "cond"}
	if len(call.Args) >= 1 {
		n.Label = w.exprText(call.Args[0])
		if js, ok := w.expr(call.Args[0], sc); ok {
			n.Cond = js
			n.Dyn = true
		}
	}
	then := &Node{Kind: "case", Label: "then"}
	if len(call.Args) >= 2 {
		if fn, ok := call.Args[1].(*ast.FuncLit); ok {
			w.walkBlock(fn.Body, then, sc)
		}
	}
	n.Children = append(n.Children, then)
	if len(call.Args) >= 3 {
		otherwise := &Node{Kind: "case", Label: "else"}
		for _, arg := range call.Args[2:] {
			if fn, ok := arg.(*ast.FuncLit); ok {
				w.walkBlock(fn.Body, otherwise, sc)
			}
		}
		n.Children = append(n.Children, otherwise)
	}
	parent.Children = append(parent.Children, n)
	w.a.st.Cond++
}

// applyArgs interprets a factory's positional arguments.
func (w *walker) applyArgs(n *Node, args []ast.Expr, sc *scope) {
	if len(args) > 0 {
		n.Args = shortArgs(args)
	}
	buildComponent(n, args, sc, w)
}

// applyMethods maps builder methods to node attributes and children.
func (w *walker) applyMethods(n *Node, methods []methodCall, sc *scope) {
	for _, m := range methods {
		switch m.sel {
		case "Children", "AddChildren", "AppendChild", "SetChildren":
			for _, a := range m.args {
				if fn, ok := a.(*ast.FuncLit); ok {
					w.walkBlock(fn.Body, n, sc)
				}
			}
			continue
		case "Style":
			// v1 builder: .Style(s.Of(s.Width(190), s.Height(s.Fill), …)) —
			// every s.* call inside is a style; unwrap the s.Of(...) layers
			// and run each through the same style table the v0 methods use.
			w.applyStyleGroup(m.args, n, sc)
			continue
		case "OnClick", "OnChange":
			// The builder-method form of a handler (.OnClick(func() { … })).
			// Same treatment as the trailing ant.OnClick(…) option: compile
			// the body so clicking the control moves the same state.
			w.compileHandlers(n, m.sel, m.args, sc)
			continue
		case "Disabled":
			if len(m.args) > 0 {
				if v, ok := evalExpr(m.args[0], sc, w); ok {
					setDisabled(n, v != "false")
				}
			}
			continue
		}
		w.a.st.StyleCalls++
		if css, ok := styleCSS(m.sel, m.args, sc, w); ok {
			for k, v := range css {
				n.Attr[k] = v
			}
			w.a.st.StyleCSS++
		} else {
			w.a.st.StyleIgnore++ // behavior/accessibility: no visual effect
		}
	}
}

// compileHandlers compiles handler func literals (OnClick/OnChange args)
// into the node's OnClick statements — shared by the builder-method form
// (walk.go) and the trailing-option form (comp.go). Statements the compiler
// does not understand are left out, marked data-partial; a handler with
// nothing compilable stays honest as a «onClick» argument.
func (w *walker) compileHandlers(n *Node, kind string, args []ast.Expr, sc *scope) {
	for _, h := range args {
		fn, ok := h.(*ast.FuncLit)
		if !ok {
			continue
		}
		hsc := sc
		if fn.Type.Params != nil && len(fn.Type.Params.List) > 0 && len(fn.Type.Params.List[0].Names) > 0 {
			hsc = sc.child()
			hsc.jsLocals = map[string]string{}
			for k, v := range sc.jsLocals {
				hsc.jsLocals[k] = v
			}
			if name := fn.Type.Params.List[0].Names[0].Name; name != "" && name != "_" {
				hsc.jsLocals[name] = "__event"
			}
		}
		if js, ok, partial := w.stmtsJSPartial(fn.Body.List, hsc); ok {
			if kind == "OnChange" {
				if n.OnChange == "" {
					n.OnChange = js
				} else {
					n.OnChange = n.OnChange + ";" + js
				}
			} else if n.OnClick == "" {
				n.OnClick = js
			} else {
				n.OnClick = n.OnClick + ";" + js
			}
			if partial {
				// Statements were left out: the control moves the
				// state it can, and says the rest is not reproduced.
				n.Dyn = true
				n.Attr["data-partial"] = "1"
			}
		} else {
			n.Dyn = true
			if kind == "OnChange" {
				n.Args = strings.TrimSpace(n.Args + " «onChange»")
			} else {
				n.Args = strings.TrimSpace(n.Args + " «onClick»")
			}
		}
	}
}

// applyStyleGroup walks a v1 style group: s.Of(a, b, …), s.When(cond, s.Of(…)),
// and any directly nested s.* calls; each style call lands in the node's attrs.
func (w *walker) applyStyleGroup(args []ast.Expr, n *Node, sc *scope) {
	for _, a := range args {
		w.styleExpr(a, n, sc)
	}
}

// styleExpr extracts the styles of one style expression: a call s.X(…) is a
// style method; s.Of(…)/s.When(…) recurse into their arguments.
func (w *walker) styleExpr(e ast.Expr, n *Node, sc *scope) {
	call, ok := e.(*ast.CallExpr)
	if !ok {
		return
	}
	pkgName, fnName, _, _ := w.resolveCall(call, sc)
	if pkgName == "" {
		return
	}
	// ui.Element.Direction is RTL/LTR layout direction, not a style-package
	// flex-direction combinator (its enum value would otherwise become
	// `flex-direction: 0/1`). Only the style package's Direction maps to CSS.
	if fnName == "Direction" && sc.pkg != nil && pkgName != "style" {
		w.a.st.StyleCalls++
		w.a.st.StyleIgnore++
		return
	}
	switch fnName {
	case "Of", "Hover", "Pressed", "Focused", "FocusVisible", "Disabled",
		"Checked", "Invalid", "FocusWithin", "GroupHover", "GroupPressed",
		"GroupFocusWithin", "Enter", "Exit", "When", "If":
		// Combinators: their arguments are more style expressions. The
		// states (hover &c.) are designer-relevant, so their styles land in
		// the same attrs.
		for _, a := range call.Args {
			w.styleExpr(a, n, sc)
		}
		return
	}
	w.a.st.StyleCalls++
	if css, ok := styleCSS(fnName, call.Args, sc, w); ok {
		for k, v := range css {
			n.Attr[k] = v
		}
		w.a.st.StyleCSS++
	} else {
		w.a.st.StyleIgnore++ // behavior/accessibility: no visual effect
	}
}

// resolveFunc finds the declaration of a called function that lives in the
// analyzed app packages.
func (a *analyzer) resolveFunc(p *packages.Package, call *ast.CallExpr) (string, *viewFunc, bool) {
	var obj types.Object
	switch fun := call.Fun.(type) {
	case *ast.Ident:
		obj = p.TypesInfo.Uses[fun]
	case *ast.SelectorExpr:
		if sel, ok2 := p.TypesInfo.Selections[fun]; ok2 {
			obj = sel.Obj()
		} else {
			obj = p.TypesInfo.Uses[fun.Sel]
		}
	default:
		return "", nil, false
	}
	fn, ok := obj.(*types.Func)
	if !ok || fn.Pkg() == nil {
		return "", nil, false
	}
	sig := fn.Signature()
	// v0 views take one *ui.Context; v1 views take nothing. Both recurse.
	if sig.Params().Len() > 1 || sig.Results().Len() != 0 {
		return "", nil, false
	}
	path := fn.Pkg().Path()
	var app *packages.Package
	for _, p2 := range a.pkgs {
		if p2.PkgPath == path {
			app = p2
			break
		}
	}
	if app == nil {
		return path, nil, false
	}
	for _, f := range app.Syntax {
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			// Match the exact declaration object by position: matching only
			// by name/receiver-presence picked the wrong receiver type when
			// two same-package types define similarly named methods.
			if !ok || fd.Body == nil || fd.Name == nil || fd.Name.Pos() != fn.Pos() {
				continue
			}
			return path, &viewFunc{pkg: app, decl: fd, name: path + "." + fn.Name(), recv: recvName(fd)}, true
		}
	}
	return path, nil, false
}

// shortArgs summarizes a call's arguments for placeholder text.
func shortArgs(args []ast.Expr) string {
	var b strings.Builder
	for i, a := range args {
		if i > 0 {
			b.WriteString(", ")
		}
		s := ""
		switch x := a.(type) {
		case *ast.BasicLit:
			s = x.Value
		case *ast.Ident:
			s = x.Name
		case *ast.SelectorExpr:
			s = fmt.Sprintf("%v", x)
		case *ast.FuncLit:
			s = "func(…) { … }"
		default:
			s = "…"
		}
		if len(s) > 40 {
			s = s[:40] + "…"
		}
		b.WriteString(s)
	}
	return b.String()
}
