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
	Cond, TextJS, Count, OnClick, Bind, Cell string
}

type scope struct {
	parent *scope
	vars   map[string]*Node
	a      *analyzer
	pkg    *packages.Package
	state  *compState // the page's declared state cells and handlers
}

func (s *scope) child() *scope {
	return &scope{parent: s, vars: map[string]*Node{}, a: s.a, pkg: s.pkg, state: s.state}
}

func (s *scope) varScope() *scope {
	return &scope{parent: s, vars: map[string]*Node{}, a: s.a, pkg: s.pkg, state: s.state}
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
}

func (a *analyzer) newWalker() *walker {
	return &walker{a: a, fset: a.fset, visiting: map[string]bool{}}
}

// walkFunc renders one view function's body into nodes.
func (w *walker) walkFunc(v *viewFunc) *Node {
	root := &Node{Kind: "page", Comp: "page", Tag: v.name}
	sc := &scope{vars: map[string]*Node{}, a: w.a, pkg: v.pkg, state: newCompState()}
	w.stmts(v.decl.Body.List, root, sc)
	root.Live = sc.state
	return root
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
		if len(st.Lhs) == 1 && len(st.Rhs) == 1 {
			if id, ok := st.Lhs[0].(*ast.Ident); ok && w.declareLocal(id.Name, st.Rhs[0], sc) {
				return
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
		w.setLoopCount(n, st.Cond, sc)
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

// setLoopCount compiles `i < n` of a counting for loop to the page runtime
// when n is a literal or a state cell, so the loop shows the right number
// of iterations (and re-counts when the cell changes).
func (w *walker) setLoopCount(n *Node, cond ast.Expr, sc *scope) {
	bin, ok := cond.(*ast.BinaryExpr)
	if !ok || bin.Op != token.LSS {
		return
	}
	if js, ok := w.expr(bin.Y, sc); ok {
		n.Count = js
	}
}

func (w *walker) walkBlock(b *ast.BlockStmt, parent *Node, sc *scope) {
	if b == nil {
		return
	}
	w.stmts(b.List, parent, sc)
}

type methodCall struct {
	sel  string
	args []ast.Expr
}

// chain decomposes a call chain and emits its node. Builder variables mutate
// their node in place (already emitted), everything else emits now.
func (w *walker) chain(call *ast.CallExpr, sc *scope) (*Node, []*Node) {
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

// uiSkip lists native factories that produce no visual output.
var uiSkip = map[string]bool{
	"Local": true, "FocusedValue": true, "DragOver": true, "Drop": true,
	"Theme": true, "Preferences": true, "Now": true, "Clipboard": true,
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
	named, ok := tv.Type.(*types.Named)
	if !ok {
		return false
	}
	obj := named.Obj()
	return obj != nil && obj.Pkg() != nil &&
		obj.Pkg().Path() == sc.a.uiPath && obj.Name() == "Element"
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
	return id.Name, sel.Sel.Name, path == w.a.uiPath, true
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
	w.walkDeclBody(vf, root)
	return root, nil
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
	b, err := os.ReadFile(start.Filename)
	if err != nil || start.Offset >= len(b) || end.Offset > len(b) {
		return ""
	}
	return strings.ReplaceAll(strings.TrimSpace(string(b[start.Offset:end.Offset])), "\n", " ")
}

func (w *walker) walkDeclBody(v *viewFunc, parent *Node) {
	sc := &scope{vars: map[string]*Node{}, a: w.a, pkg: v.pkg}
	w.stmts(v.decl.Body.List, parent, sc)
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

// resolveFunc finds the declaration of a called function that lives in the
// analyzed app packages.
func (a *analyzer) resolveFunc(p *packages.Package, call *ast.CallExpr) (string, *viewFunc, bool) {
	var name string
	var hasRecv bool
	var obj types.Object
	switch fun := call.Fun.(type) {
	case *ast.Ident:
		name = fun.Name
		obj = p.TypesInfo.Uses[fun]
	case *ast.SelectorExpr:
		name = fun.Sel.Name
		hasRecv = true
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
	if fn.Signature().Params().Len() != 1 || fn.Signature().Results().Len() != 0 {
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
			if !ok || fd.Body == nil || fd.Name.Name != name {
				continue
			}
			if hasRecv != (fd.Recv != nil && len(fd.Recv.List) > 0) {
				continue
			}
			return path, &viewFunc{pkg: app, decl: fd, name: path + "." + name, recv: recvName(fd)}, true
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

var _ = strings.Contains
