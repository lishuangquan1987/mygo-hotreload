package frame

// live.go: expressions and statements that depend on runtime state, compiled
// to JavaScript for the page's runtime.
//
// The wireframe is a *design-time render*, not a screenshot: a page whose
// button is wired to `if *saved` must actually react when the button is
// clicked, or the designer cannot tell whether the wiring is right. So the
// walker records the small language mygo view code uses for state —
// ui.Local cells, `*x = v` / `*x = !*x` assignments, `if *x` / `if !*x` /
// `if x != nil` guards, `for range` over a literal or a counted range — and
// this file compiles it to JS expressions the page evaluates against a plain
// state object. Everything that cannot be compiled honestly stays a labeled
// placeholder («expr»): runtime values are never invented.

import (
	"encoding/json"
	"go/ast"
	"go/token"
	"go/types"
	"strconv"
	"strings"
)

// cell is one ui.Local state cell declared in a view.
type cell struct {
	name string // JS identifier, unique per page
	key  string // the ui.Local key, for display
	init string // JS literal for the initial value
	typ  string // "string" | "bool" | "number" | "nil" | ""
}

// compState is what a page's runtime needs: the declared cells and the
// functions that update them (one per compiled handler body).
type compState struct {
	cells   []*cell
	cellsBy map[string]*cell // go variable name -> cell
	fnSeq   int
}

func newCompState() *compState {
	return &compState{cellsBy: map[string]*cell{}}
}

// declareCell registers `name = ui.Local(e, key, init)` as a state cell.
// init is the literal the view returns from the initializer.
func (cs *compState) declareCell(name, key, init string) *cell {
	if c := cs.cellsBy[name]; c != nil {
		return c
	}
	typ := "nil"
	switch {
	case init == "":
		init, typ = `""`, "string"
	case init == "true" || init == "false":
		typ = "bool"
	case init == "nil":
		typ = "nil"
	default:
		if _, err := strconv.ParseFloat(init, 64); err == nil {
			typ = "number"
		} else if strings.HasPrefix(init, `"`) {
			typ = "string"
		}
	}
	c := &cell{name: "s_" + jsSafe(name), key: key, init: init, typ: typ}
	// Compiled expressions read and write cells through the state object
	// (S.s_saved), never as parameters: new Function receives *copies* of its
	// arguments, so an assignment to a parameter would silently miss S.
	c.name = "S.s_" + jsSafe(name)
	cs.cells = append(cs.cells, c)
	cs.cellsBy[name] = c
	return c
}

// cellFor returns the cell a Go variable refers to, or nil.
func (cs *compState) cellFor(name string) *cell { return cs.cellsBy[name] }

// declareScopedCell gives a local state declaration an identity that survives
// separate helper invocations and same-name signals in other branches.
func (sc *scope) declareScopedCell(name, displayKey string, pos token.Pos, init string) *cell {
	unique := name
	if sc.cellScope != "" {
		unique = sc.cellScope + name + "@" + strconv.Itoa(int(pos))
	} else if sc.state.cellFor(name) != nil {
		// Same-named declaration in another branch of one view: keep the first
		// stable name for tests/simple pages, suffix the later declaration.
		unique = name + "@" + strconv.Itoa(int(pos))
	}
	if sc.cellAlias == nil {
		sc.cellAlias = map[string]string{}
	}
	c := sc.state.declareCell(unique, displayKey, init)
	sc.cellAlias[name] = unique
	return c
}

// declareLocal recognises `name := ui.Local(e, key, init)` and registers the
// cell. The initializer must be a func literal returning a literal; a cell
// whose initial value is computed is still declared (with null) so reads of
// *name resolve, but the page shows it as dynamic.
func (w *walker) declareLocal(name string, rhs ast.Expr, sc *scope) bool {
	call, ok := rhs.(*ast.CallExpr)
	if !ok || len(call.Args) < 3 {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Local" {
		return false
	}
	if !w.isUIFunc(sel, "Local", sc) {
		return false
	}
	key, _ := w.expr(call.Args[1], sc)
	init := "null"
	if fn, ok := call.Args[2].(*ast.FuncLit); ok && len(fn.Body.List) == 1 {
		if ret, ok := fn.Body.List[0].(*ast.ReturnStmt); ok && len(ret.Results) == 1 {
			init = w.initialValue(ret.Results[0], sc)
		}
	}
	k, _ := strconv.Unquote(key)
	if sc.state == nil {
		return false
	}
	sc.declareScopedCell(name, k, call.Pos(), init)
	return true
}

// expr compiles a Go expression to JS over the state object. ok is false
// when the expression uses something the compiler does not understand; the
// caller then renders a placeholder instead of guessing.
func (w *walker) expr(e ast.Expr, sc *scope) (js string, ok bool) {
	if e == nil {
		return "", false
	}
	if sc == nil {
		sc = &scope{a: w.a}
	}
	if sc.state == nil {
		sc.state = newCompState()
	}
	switch x := e.(type) {
	case *ast.ParenExpr:
		return w.expr(x.X, sc)
	case *ast.BasicLit:
		switch x.Kind {
		case token.STRING:
			s, err := strconv.Unquote(x.Value)
			if err != nil {
				return "", false
			}
			return strconv.Quote(s), true
		case token.INT, token.FLOAT:
			return x.Value, true
		}
	case *ast.Ident:
		switch x.Name {
		case "true", "false":
			return x.Name, true
		case "nil":
			return "null", true
		}
		if v, ok := sc.jsLocal(x.Name); ok {
			return v, true
		}
		if c := sc.cellFor(x.Name); c != nil {
			return c.name, true
		}
		// A package-level signal (var clicks = ui.NewSignal(0)): discovered
		// by discoverSignals, claimed lazily by the view that reads it —
		// the same lazy-claim rule a struct-field signal follows.
		if c := w.packageSignalCell(x, sc); c != nil {
			return c.name, true
		}
		if v, ok := w.a.staticInit(x); ok {
			// A named constant keeps its type: bool false must be the JSON
			// boolean, not the truthy JS string "false".
			return v, true
		}
		if v, ok := evalExpr(e, sc, w); ok {
			// A constant (enum, theme token) the static evaluator knows.
			if _, err := strconv.ParseFloat(v, 64); err == nil {
				return v, true
			}
			return strconv.Quote(v), true
		}
	case *ast.StarExpr:
		// *saved reads the cell; *n for a pointer-to-number is the same.
		if id, isID := x.X.(*ast.Ident); isID {
			if c := sc.cellFor(id.Name); c != nil {
				return c.name, true
			}
		}
		inner, ok := w.expr(x.X, sc)
		return inner, ok
	case *ast.UnaryExpr:
		if a, ok := w.expr(x.X, sc); ok {
			switch x.Op {
			case token.NOT:
				return "!" + a, true
			case token.SUB:
				return "-" + a, true
			}
		}
	case *ast.BinaryExpr:
		a, aok := w.expr(x.X, sc)
		b, bok := w.expr(x.Y, sc)
		if aok && bok {
			op, ok := binOp(x.Op)
			if !ok {
				return "", false // an operator the runtime cannot evaluate
			}
			if x.Op == token.QUO {
				li, lok := w.integerExpr(x.X, sc)
				ri, rok := w.integerExpr(x.Y, sc)
				if !lok || !rok {
					return "", false // unknown Go type: JS division would guess
				}
				if li && ri {
					return "Math.trunc(" + a + " / " + b + ")", true
				}
			}
			return "(" + a + " " + op + " " + b + ")", true
		}
	case *ast.CallExpr:
		return w.callExpr(x, sc)
	case *ast.SelectorExpr:
		// a.page — a struct field holding a Signal: the constructor wired it
		// (discoverSignals), so the read becomes a cell. The cell is claimed
		// lazily, only by views that actually read the field — a page never
		// inherits state it does not touch.
		if c := w.signalCell(x, sc); c != nil {
			return c.name, true
		}
		if v, ok := evalExpr(e, sc, w); ok {
			if _, err := strconv.ParseFloat(v, 64); err == nil {
				return v, true
			}
			return strconv.Quote(v), true
		}
	}
	return "", false
}

// binOp maps a Go binary operator to its JS counterpart. ok is false for
// operators a guard cannot reproduce — the caller then keeps the guard
// static instead of emitting a comment that makes `new Function` throw and
// silently disable the page's live behaviour.
func binOp(op token.Token) (string, bool) {
	switch op {
	case token.ADD:
		return "+", true
	case token.SUB:
		return "-", true
	case token.MUL:
		return "*", true
	case token.QUO:
		return "/", true
	case token.EQL:
		return "===", true
	case token.NEQ:
		return "!==", true
	case token.LSS:
		return "<", true
	case token.GTR:
		return ">", true
	case token.LEQ:
		return "<=", true
	case token.GEQ:
		return ">=", true
	case token.LAND:
		return "&&", true
	case token.LOR:
		return "||", true
	}
	return "", false
}

// callExpr compiles the calls view code writes inside state expressions:
// len(x), fmt.Sprintf with compile-time formats, strconv.Itoa / Atoi and the
// Theme().Space() helper. Anything else is not compiled.
func (w *walker) callExpr(c *ast.CallExpr, sc *scope) (string, bool) {
	if sel, ok := c.Fun.(*ast.SelectorExpr); ok {
		switch sel.Sel.Name {
		case "Sprintf":
			return w.sprintf(c.Args, sc)
		case "Itoa":
			if len(c.Args) == 1 {
				if a, ok := w.expr(c.Args[0], sc); ok {
					return "String(" + a + ")", true
				}
			}
		case "Atoi":
			if len(c.Args) == 1 {
				if a, ok := w.expr(c.Args[0], sc); ok {
					return "parseInt(" + a + ",10)", true
				}
			}
		}
	} else if id, ok := c.Fun.(*ast.Ident); ok && id.Name == "len" && len(c.Args) == 1 {
		if a, ok := w.expr(c.Args[0], sc); ok {
			t := w.exprType(c.Args[0], sc)
			if t == nil {
				return "", false
			}
			switch u := t.Underlying().(type) {
			case *types.Basic:
				if u.Info()&types.IsString == 0 {
					return "", false // scalar has no len in Go
				}
				// Go len(string) counts UTF-8 bytes; JS .length counts UTF-16
				// code units, which differs for Chinese text and emoji.
				return "new TextEncoder().encode(" + a + ").length", true
			case *types.Slice, *types.Array:
				return "(" + a + ".length)", true
			case *types.Map:
				return "Object.keys(" + a + ").length", true
			}
			return "", false
		}
	}
	// A local function call whose value the static evaluator can resolve.
	if v, ok := evalExpr(c, sc, w); ok {
		if _, err := strconv.ParseFloat(v, 64); err == nil {
			return v, true
		}
		return strconv.Quote(v), true
	}
	return "", false
}

// sprintf compiles fmt.Sprintf(format, args...) with a literal format:
// %s/%v → string interpolation, %d → number. Only unadorned verbs are
// compiled; a width/flag/precision (which would need JS formatting logic) is
// left as the honest placeholder rather than displayed with wrong text.
func (w *walker) sprintf(args []ast.Expr, sc *scope) (string, bool) {
	if len(args) == 0 {
		return "", false
	}
	format, ok := w.expr(args[0], sc)
	if !ok || !strings.HasPrefix(format, `"`) {
		return "", false
	}
	f, _ := strconv.Unquote(format)
	var parts []string
	ai := 1
	lit := ""
	for i := 0; i < len(f); {
		if f[i] != '%' {
			lit += string(f[i])
			i++
			continue
		}
		spec, verb, next, ok := formatSpecAt(f, i)
		if !ok {
			return "", false
		}
		i = next
		if verb == '%' {
			lit += "%"
			continue
		}
		if spec != "%"+string(rune(verb)) || (verb != 's' && verb != 'v' && verb != 'd') {
			return "", false
		}
		if ai >= len(args) {
			return "", false
		}
		a, ok := w.expr(args[ai], sc)
		if !ok {
			return "", false
		}
		ai++
		// Built by concatenation, not a JS template literal: a backtick in
		// this output would end the Go raw string that holds the runtime.
		parts = append(parts, strconv.Quote(lit), "("+a+")")
		lit = ""
	}
	if ai != len(args) {
		return "", false
	}
	parts = append(parts, strconv.Quote(lit))
	return strings.Join(parts, "+"), true
}

// stmtsJS compiles a handler body (the func() inside ant.OnClick) to JS
// statements. A body may mix statements the compiler understands (*n++,
// *open = !*open) with ones it does not (ant.Notify, ant.Message with a
// dynamic argument). The understood ones are compiled so the control still
// moves the state the view reads; the page marks the handler as partially
// dynamic so nobody believes the whole effect was reproduced.
func (w *walker) stmtsJS(list []ast.Stmt, sc *scope) (js string, ok bool) {
	js, ok, _ = w.stmtsJSPartial(list, sc)
	return
}

// stmtsJSPartial is stmtsJS that also reports whether some statements were
// left out (the handler is reproduced only in part).
func (w *walker) stmtsJSPartial(list []ast.Stmt, sc *scope) (js string, ok bool, partial bool) {
	var b strings.Builder
	understood := 0
	for _, st := range list {
		s, ok := w.stmtJS(st, sc)
		if !ok {
			partial = true
			continue
		}
		understood++
		b.WriteString(s + ";")
	}
	return b.String(), understood > 0, partial && understood > 0
}

func (w *walker) stmtJS(st ast.Stmt, sc *scope) (string, bool) {
	switch x := st.(type) {
	case *ast.AssignStmt:
		if len(x.Lhs) != 1 || len(x.Rhs) != 1 {
			return "", false
		}
		lhs, ok := w.assignTarget(x.Lhs[0], sc)
		if !ok {
			return "", false
		}
		switch x.Tok {
		case token.ASSIGN:
			rhs, ok := w.expr(x.Rhs[0], sc)
			if !ok {
				return "", false
			}
			return lhs + " = " + rhs, true
		case token.ADD_ASSIGN, token.SUB_ASSIGN:
			op := "+"
			if x.Tok == token.SUB_ASSIGN {
				op = "-"
			}
			rhs, ok := w.expr(x.Rhs[0], sc)
			if !ok {
				// `*n++`-style: x += 1 is the common form and compiles above;
				// a non-literal right side is not compiled.
				return "", false
			}
			return lhs + " " + op + "= " + rhs, true
		}
	case *ast.ExprStmt:
		// A side effect the page can show: ant.Message(c, "text") renders a
		// toast; it is compiled as a runtime call, not a state change.
		if call, ok := x.X.(*ast.CallExpr); ok {
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
				// sig.Set(v) / sig.Update(fn) — the v1 write to a state cell.
				if sel.Sel.Name == "Set" || sel.Sel.Name == "Update" {
					if js, ok := w.signalMethod(call, sc); ok {
						return js, true
					}
				}
				if sel.Sel.Name == "Message" {
					idx := 0
					if len(call.Args) > 0 && w.isContextArg(call.Args[0], sc) {
						idx = 1 // v0 form: ant.Message(c, "text", opts...)
					}
					if idx < len(call.Args) {
						if t, ok := w.expr(call.Args[idx], sc); ok {
							return "M.toast(" + t + ")", true
						}
					}
				}
			}
		}
	case *ast.IncDecStmt:
		lhs, ok := w.assignTarget(x.X, sc)
		if !ok {
			return "", false
		}
		if x.Tok == token.INC {
			return lhs + "++", true
		}
		return lhs + "--", true
	}
	return "", false
}

// assignTarget compiles the left side of an assignment: a state cell read
// through its pointer (*saved = true).
func (w *walker) assignTarget(e ast.Expr, sc *scope) (string, bool) {
	if star, ok := e.(*ast.StarExpr); ok {
		if id, ok := star.X.(*ast.Ident); ok {
			if c := sc.cellFor(id.Name); c != nil {
				return c.name, true
			}
		}
	}
	return "", false
}

// declareSignal registers `name := ui.NewSignal(init)` — the v1 state form.
// A Signal reads like a value (a.page, saved) and writes through .Set(v) /
// .Update(fn); the page models it as a cell whose Go name is the variable.
func (w *walker) declareSignal(name string, rhs ast.Expr, sc *scope) bool {
	call, ok := rhs.(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || (sel.Sel.Name != "NewSignal" && sel.Sel.Name != "Signal") {
		return false
	}
	if !w.isUIFunc(sel, "NewSignal", sc) && !w.isUIFunc(sel, "Signal", sc) {
		return false
	}
	init := "null"
	if len(call.Args) == 1 {
		init = w.initialValue(call.Args[0], sc)
	}
	sc.declareScopedCell(name, name, call.Pos(), init)
	return true
}

// initialValue returns a JSON-encoded compile-time value for a state cell.
// It never embeds an arbitrary JavaScript expression in data-state (which
// would be invalid JSON and stop the entire page runtime).
func (w *walker) initialValue(expr ast.Expr, sc *scope) string {
	if w.a != nil {
		if v, ok := w.a.staticInit(expr); ok {
			return v
		}
	}
	if v, ok := w.expr(expr, sc); ok && json.Valid([]byte(v)) {
		// Type info is unavailable in some unit tests; simple literal JS that
		// is also JSON (false, "x", 3, null) remains usable.
		return v
	}
	return "null"
}

// packageSignalCell claims a package-level signal cell lazily: `clicks` is
// a package var wired to ui.NewSignal by discoverSignals, and a view reading
// the bare name gets a cell just like a signal variable declared in the view.
func (w *walker) packageSignalCell(id *ast.Ident, sc *scope) *cell {
	if sc == nil || sc.state == nil || w.a == nil {
		return nil
	}
	name := id.Name
	var init string
	var wired bool
	if sc.pkg != nil && sc.pkg.TypesInfo != nil {
		// Only a reference that type-checking resolves to a package-level var
		// may claim a cell. A local variable shadowing a same-named package
		// signal must not read/write the package cell.
		v, ok := sc.pkg.TypesInfo.Uses[id].(*types.Var)
		if !ok || v.Pkg() == nil || v.Parent() != v.Pkg().Scope() {
			return nil
		}
		init, wired = w.a.pkgSignals[v.Pkg().Path()+"\x00"+v.Name()]
	} else {
		init, wired = w.a.pkgSignals[name]
		if !wired && w.a.pkgSignals == nil && !strings.Contains(name, ".") {
			// Syntax-only tests and manually built analyzers predate pkgSignals.
			init, wired = w.a.signals[name]
		}
	}
	if wired {
		return sc.state.declareCell(name, name, init)
	}
	return nil
}

// isUIFunc resolves the invoked function through type info, so aliased UI
// imports (`import u ".../mygo/ui"; u.NewSignal`) work. Syntax-only tests
// without type data fall back to the conventional ui name.
func (w *walker) isUIFunc(sel *ast.SelectorExpr, name string, sc *scope) bool {
	if sel == nil || sel.Sel == nil || sel.Sel.Name != name {
		return false
	}
	if sc != nil && sc.pkg != nil && sc.pkg.TypesInfo != nil {
		if fn, ok := sc.pkg.TypesInfo.Uses[sel.Sel].(*types.Func); ok {
			return fn.Pkg() != nil && fn.Pkg().Path() == w.a.uiPath
		}
	}
	id, ok := sel.X.(*ast.Ident)
	return ok && id.Name == "ui"
}

func (w *walker) exprType(e ast.Expr, sc *scope) types.Type {
	if sc == nil || sc.pkg == nil || sc.pkg.TypesInfo == nil || e == nil {
		return nil
	}
	if tv, ok := sc.pkg.TypesInfo.Types[e]; ok {
		return tv.Type
	}
	return sc.pkg.TypesInfo.TypeOf(e)
}

func (w *walker) underlyingBasic(e ast.Expr, sc *scope) (*types.Basic, bool) {
	t := w.exprType(e, sc)
	if t == nil {
		return nil, false
	}
	b, ok := t.Underlying().(*types.Basic)
	return b, ok
}

// integerExpr returns whether e is known to be an integer operand, and
// whether its type is known at all. Unknown types must not use JS division.
func (w *walker) integerExpr(e ast.Expr, sc *scope) (isInt, known bool) {
	b, ok := w.underlyingBasic(e, sc)
	if !ok {
		return false, false
	}
	return b.Info()&types.IsInteger != 0, true
}

// signalCell resolves the state cell a .Set/.Update call writes: the signal
// is either a view-local variable (`n := ui.NewSignal(0)`), a struct field
// wired by a constructor (`a.page`, claimed lazily), or a package-level
// signal var (`clicks`, discovered by discoverSignals).
func (w *walker) signalCell(sig ast.Expr, sc *scope) *cell {
	switch x := sig.(type) {
	case *ast.Ident:
		if c := sc.cellFor(x.Name); c != nil {
			return c
		}
		return w.packageSignalCell(x, sc)
	case *ast.SelectorExpr:
		if id, ok := x.X.(*ast.Ident); ok && sc.state != nil {
			key := id.Name + "." + x.Sel.Name
			if c := sc.cellFor(key); c != nil {
				return c
			}
			// Match constructor-wired fields by declared type identity first:
			// the owner variable name in a constructor is not the receiver name
			// in the view, and a bare field name must never become a Signal.
			if sc.pkg != nil && sc.pkg.TypesInfo != nil {
				if sel, ok := sc.pkg.TypesInfo.Selections[x]; ok && sel != nil {
					canonical := fieldSignalKey(sel.Recv(), x.Sel.Name)
					if init, wired := w.a.fieldSignals[canonical]; wired {
						return sc.state.declareCell(canonical, canonical, init)
					}
				}
			}
			if sc.pkg == nil || sc.pkg.TypesInfo == nil {
				if init, wired := w.a.signals[key]; wired {
					return sc.state.declareCell(key, key, init)
				}
			}
		}
	}
	return nil
}

// signalMethod compiles `sig.Set(v)` / `sig.Update(fn)` statements: the v1
// writes to a state cell, the counterpart of v0's `*saved = true`.
func (w *walker) signalMethod(call *ast.CallExpr, sc *scope) (string, bool) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return "", false
	}
	c := w.signalCell(sel.X, sc)
	if c == nil {
		return "", false
	}
	switch sel.Sel.Name {
	case "Set":
		if len(call.Args) == 1 {
			if v, ok := w.expr(call.Args[0], sc); ok {
				return c.name + " = " + v, true
			}
		}
	case "Update":
		// .Update(func(v int) int { return v + 1 }): the page applies the
		// same function to the current value when the body compiles.
		if len(call.Args) == 1 {
			if fn, ok := call.Args[0].(*ast.FuncLit); ok && len(fn.Body.List) == 1 {
				if ret, ok2 := fn.Body.List[0].(*ast.ReturnStmt); ok2 && len(ret.Results) == 1 {
					// Inside the body, the parameter reads as the cell.
					param := ""
					if fn.Type.Params != nil && len(fn.Type.Params.List) > 0 && len(fn.Type.Params.List[0].Names) > 0 {
						param = fn.Type.Params.List[0].Names[0].Name
					}
					sub := &scope{parent: sc, vars: map[string]*Node{}, a: sc.a, pkg: sc.pkg, state: sc.state, ctxVar: sc.ctxVar, jsLocals: sc.jsLocals}
					if param != "" {
						sub.vars[param] = &Node{Kind: "data", Tag: "cell"}
						sub.vars[param].Attr = map[string]string{"cell": c.name}
					}
					// Compile the return expression with the parameter bound
					// to the cell by a shim: evaluate expr with param → cell.
					if js, ok3 := w.signalUpdateExpr(ret.Results[0], param, c.name, sub); ok3 {
						return c.name + " = " + js, true
					}
				}
			}
		}
	}
	return "", false
}

// signalUpdateExpr compiles the Update function's return expression, reading
// the parameter as the current cell value.
func (w *walker) signalUpdateExpr(e ast.Expr, param, cellJS string, sc *scope) (string, bool) {
	// Rewrite param → cell by a scoped alias: the expr compiler resolves
	// idents through vars; a var mapping to a pseudo-node whose Attr["cell"]
	// marks it. Simplest honest path: textual substitution of the param name
	// after compiling against a scope where the param resolves to the cell.
	if param != "" {
		if id, ok := e.(*ast.Ident); ok && id.Name == param {
			return cellJS, true
		}
		if be, ok := e.(*ast.BinaryExpr); ok {
			a, aok := w.signalUpdateExpr(be.X, param, cellJS, sc)
			b, bok := w.signalUpdateExpr(be.Y, param, cellJS, sc)
			if aok && bok {
				op, ok := binOp(be.Op)
				if !ok {
					return "", false
				}
				return "(" + a + " " + op + " " + b + ")", true
			}
			// One side may be a plain literal the expr compiler knows.
			if aok {
				if b2, bok2 := w.expr(be.Y, sc); bok2 {
					op, ok := binOp(be.Op)
					if !ok {
						return "", false
					}
					return "(" + a + " " + op + " " + b2 + ")", true
				}
			}
			if bok {
				if a2, aok2 := w.expr(be.X, sc); aok2 {
					op, ok := binOp(be.Op)
					if !ok {
						return "", false
					}
					return "(" + a2 + " " + op + " " + b + ")", true
				}
			}
			return "", false
		}
		if ue, ok := e.(*ast.UnaryExpr); ok && ue.Op == token.SUB {
			if a, aok := w.signalUpdateExpr(ue.X, param, cellJS, sc); aok {
				return "(-" + a + ")", true
			}
		}
		if pe, ok := e.(*ast.ParenExpr); ok {
			return w.signalUpdateExpr(pe.X, param, cellJS, sc)
		}
		if call, ok := e.(*ast.CallExpr); ok {
			return w.callExpr(call, sc)
		}
		if bl, ok := e.(*ast.BasicLit); ok {
			_ = bl
			return w.expr(e, sc)
		}
		return w.expr(e, sc)
	}
	return w.expr(e, sc)
}

// bindTarget names the cell a text input is bound to: the argument is the
// cell itself (a *string from ui.Local, passed as `v`), its address, or a
// Signal — a view-local variable, a struct field, or a package-level var.
func (w *walker) bindTarget(e ast.Expr, sc *scope) (string, bool) {
	switch x := e.(type) {
	case *ast.Ident:
		if sc.state != nil {
			if c := sc.cellFor(x.Name); c != nil {
				return c.name, true
			}
			// A package-level signal var (ui.TextInput(name) where
			// name = ui.NewSignal("")): claim it lazily.
			if c := w.packageSignalCell(x, sc); c != nil {
				return c.name, true
			}
		}
	case *ast.UnaryExpr:
		if x.Op == token.AND {
			return w.bindTarget(x.X, sc)
		}
	case *ast.StarExpr:
		return w.bindTarget(x.X, sc)
	case *ast.ParenExpr:
		return w.bindTarget(x.X, sc)
	case *ast.SelectorExpr:
		// ui.TextInput(a.name): the field is a Signal wired by the
		// constructor; signalCell claims it with the same key the reads use.
		if c := w.signalCell(x, sc); c != nil {
			return c.name, true
		}
	}
	return "", false
}

// rangeCount returns the iteration count of a `for range` whose range
// expression is a literal or a counted int, as a JS expression. ok is false
// for anything dynamic; the loop then renders one iteration as a sample.
func (w *walker) rangeCount(x ast.Expr, sc *scope) (string, bool) {
	switch r := x.(type) {
	case *ast.BasicLit:
		if r.Kind == token.INT {
			return r.Value, true
		}
	case *ast.CallExpr:
		// for i := range n / for range c.Theme()…
		if v, ok := w.expr(r, sc); ok {
			return v, true
		}
	case *ast.CompositeLit, *ast.Ident, *ast.SelectorExpr:
		// slices/arrays: the element count is a property of the data, which
		// the page does not have. One sample iteration is rendered instead.
		return "1", false
	}
	return "1", false
}

// cellFor is a nil-safe lookup: scopes created outside a page render (local
// helper funcs walked without a state) have no cells.
func (sc *scope) cellFor(name string) *cell {
	if sc == nil || sc.state == nil {
		return nil
	}
	for cur := sc; cur != nil; cur = cur.parent {
		if key, ok := cur.cellAlias[name]; ok {
			name = key
			break
		}
	}
	return sc.state.cellFor(name)
}

// jsSafe turns a Go-side cell key into a JS identifier fragment: struct
// signal keys carry a dot (a.page), which an identifier cannot.
func jsSafe(name string) string {
	var b strings.Builder
	for _, r := range name {
		if r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "cell"
	}
	return b.String()
}
