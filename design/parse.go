// Package design renders a mygo view function without compiling the project:
// it parses the package with go/parser and interprets the declarative subset
// a view uses — ui.* constructors and builders, style.* attributes, literals,
// ranges over literal slices, package-local helpers and package vars — into a
// UI tree the preview host renders. Dynamic values (signals, state) resolve to
// design-time defaults; the result is the interface's structure and styling.
package design

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/parser"
	"go/token"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
)

// Kind of a UI tree node.
const (
	KindColumn       = "column"
	KindRow          = "row"
	KindText         = "text"
	KindButton       = "button"
	KindPrimaryBtn   = "primarybutton"
	KindSpacer       = "spacer"
	KindDivider      = "divider"
	KindSlider       = "slider"
	KindToggle       = "toggle"
	KindSegmented    = "segmented"
	KindUnknownBlock = "unknown"
)

// Node is one element of the interpreted view tree.
type Node struct {
	Kind     string  `json:"kind"`
	Text     string  `json:"text,omitempty"`
	Style    *Style  `json:"style,omitempty"`
	Children []*Node `json:"children,omitempty"`
	// Slider/Segmented extras. (Max has no json tag: structtag vet)
	Min   float64 `json:"min,omitempty"`
	Max   float64
	Items []string `json:"items,omitempty"`
}

// Style holds the resolved style attributes of a node. Zero values are
// omitted at render time.
type Style struct {
	W, H                               float32
	WFill, HFill                       bool
	PadT, PadR, PadB, PadL             float32
	PadSet                             bool
	Gap                                float32
	Align                              string
	Justify                            string
	Bg, TextColor                      string
	FontSize                           float32
	Weight                             string
	Radius                             float32
	BorderT, BorderR, BorderB, BorderL float32
	BorderSet                          bool
	BorderC                            string
}

// Result of interpreting a view function.
type Result struct {
	View  string
	Root  []*Node
	Diags []string
}

// parse state ---------------------------------------------------------------

type value struct {
	kind   string // "num","str","bool","fill","color","attr","attrs","elem","list","fn","structv","unknown","align","justify","weight","pkg"
	num    float64
	str    string
	bl     bool
	node   *Node         // elem
	list   []value       // list
	attrs  []attr        // attrs / attr
	fn     *ast.FuncDecl // package-local fn decl
	clo    *ast.FuncLit  // closure
	cloEnv *scope
	fields map[string]value // structv
	pkg    string
}

type attr struct {
	name string
	args []value
}

type scope struct {
	vars map[string]value
}

type interp struct {
	fset    *token.FileSet
	funcs   map[string]*ast.FuncDecl
	globals map[string]value
	theme   map[string]any
	stack   []*Node // container stack
	root    []*Node
	diags   []string
	depth   int
	// uiNames/styleNames include import aliases (u ".../ui", st ".../style").
	uiNames    map[string]bool
	styleNames map[string]bool
}

const maxDepth = 64

// Parse interprets the view function found in the package at pkgDir.
// theme values (from theme.json) are exposed as fields of a `th`-style
// package variable when the view reads one; see globals injection below.
func Parse(pkgDir, viewName string, theme map[string]any) (*Result, error) {
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, pkgDir, func(fi os.FileInfo) bool {
		return !strings.HasSuffix(fi.Name(), "_test.go")
	}, 0)
	if err != nil {
		return nil, err
	}
	it := &interp{
		fset:       fset,
		funcs:      map[string]*ast.FuncDecl{},
		globals:    map[string]value{},
		theme:      theme,
		uiNames:    map[string]bool{"ui": true},
		styleNames: map[string]bool{"s": true, "style": true},
	}
	// collect decls across the package (any single package in the dir)
	var viewFn *ast.FuncDecl
	// When viewName is empty the pick must be deterministic: collect every
	// candidate (exported, parameterless, returning nothing, building ui.*)
	// and sort by name instead of letting map iteration decide.
	var candidates []*ast.FuncDecl
	names := make([]string, 0, len(pkgs))
	for name := range pkgs {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, pname := range names {
		files := pkgs[pname]
		for _, f := range files.Files {
			for _, imp := range f.Imports {
				path, err := strconv.Unquote(imp.Path.Value)
				if err != nil {
					continue
				}
				name := ""
				if imp.Name != nil {
					name = imp.Name.Name
					if name == "_" || name == "." {
						continue
					}
				}
				switch path {
				case "github.com/egoist/mygo/ui":
					if name == "" {
						name = "ui"
					}
					it.uiNames[name] = true
				case "github.com/egoist/mygo/style":
					if name == "" {
						name = "style"
					}
					it.styleNames[name] = true
				}
			}
			for _, d := range f.Decls {
				switch decl := d.(type) {
				case *ast.FuncDecl:
					it.funcs[decl.Name.Name] = decl
					// decl.Type.Params can be nil (go/parser normally sets it,
					// but guard anyway): treat a nil list as no parameters.
					params := (*ast.FieldList)(nil)
					if decl.Type.Params != nil {
						params = decl.Type.Params
					}
					noParams := decl.Recv == nil && decl.Name.IsExported() && decl.Body != nil &&
						(params == nil || params.List == nil)
					if noParams {
						if decl.Name.Name == viewName {
							viewFn = decl
						} else if viewName == "" && params != nil && params.List == nil &&
							decl.Type.Results == nil && buildsUI(decl, it.uiNames) {
							candidates = append(candidates, decl)
						}
					}
				case *ast.GenDecl:
					if decl.Tok == token.VAR || decl.Tok == token.CONST {
						for _, spec := range decl.Specs {
							vs, ok := spec.(*ast.ValueSpec)
							if !ok {
								continue
							}
							for i, vn := range vs.Names {
								if i < len(vs.Values) {
									it.globals[vn.Name] = it.eval(it.globalScope(), vs.Values[i])
								} else {
									it.globals[vn.Name] = value{kind: "unknown"}
								}
							}
						}
					}
				}
			}
		}
	}
	// theme.json exposure: every package-level var of a struct-ish composite
	// is re-resolved against theme keys by name-insensitive field match.
	it.injectTheme()
	if viewFn == nil && viewName == "" && len(candidates) > 0 {
		// Deterministic pick: same directory in, same view out, every run.
		sort.Slice(candidates, func(i, j int) bool {
			return candidates[i].Name.Name < candidates[j].Name.Name
		})
		viewFn = candidates[0]
	}
	if viewFn == nil {
		return nil, fmt.Errorf("view function %q not found in %s (candidates: %v)", viewName, pkgDir, funcNames(it.funcs))
	}
	it.evalBody(it.globalScope(), viewFn.Body)
	res := &Result{View: viewFn.Name.Name, Root: it.root, Diags: it.diags}
	return res, nil
}

func funcNames(m map[string]*ast.FuncDecl) []string {
	out := []string{}
	for n := range m {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// buildsUI heuristically reports whether the function body constructs ui.*
// (including via the file's import alias).
func buildsUI(fn *ast.FuncDecl, uiNames map[string]bool) bool {
	found := false
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if x, ok := sel.X.(*ast.Ident); ok && uiNames[x.Name] {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

func (it *interp) isUIName(name string) bool {
	if len(it.uiNames) == 0 {
		return name == "ui"
	}
	return it.uiNames[name]
}

func (it *interp) isStyleName(name string) bool {
	if len(it.styleNames) == 0 {
		return name == "s" || name == "style"
	}
	return it.styleNames[name]
}

// injectTheme re-resolves globals whose value is a struct composite against
// the theme map: fields missing there stay unknown; matching keys (by
// case-insensitive name) become numbers or strings.
func (it *interp) injectTheme() {
	for name, v := range it.globals {
		if v.kind != "structv" || len(v.fields) == 0 {
			continue
		}
		matched := 0
		for f := range v.fields {
			for k, tv := range it.theme {
				if strings.EqualFold(f, k) {
					switch t := tv.(type) {
					case float64:
						v.fields[f] = value{kind: "num", num: t}
					case string:
						v.fields[f] = value{kind: "str", str: t}
					case bool:
						v.fields[f] = value{kind: "bool", bl: t}
					}
					matched++
					break
				}
			}
		}
		if matched > 0 {
			it.globals[name] = v
		}
	}
}

// container helpers ---------------------------------------------------------

func (it *interp) push(n *Node) { it.stack = append(it.stack, n) }
func (it *interp) pop()         { it.stack = it.stack[:len(it.stack)-1] }

// globalScope wraps the package-level globals as an env scope.
func (it *interp) globalScope() *scope { return &scope{vars: it.globals} }
func (it *interp) cur() *Node          { return it.stack[len(it.stack)-1] }
func (it *interp) add(n *Node) {
	if len(it.stack) == 0 {
		it.root = append(it.root, n)
		return
	}
	c := it.cur()
	c.Children = append(c.Children, n)
}

func (it *interp) diag(f string, a ...any) {
	if len(it.diags) < 32 {
		it.diags = append(it.diags, fmt.Sprintf(f, a...))
	}
}

// evalBody runs statements with env, children attaching to the current
// container.
func (it *interp) evalBody(env *scope, body *ast.BlockStmt) {
	it.depth++
	if it.depth > maxDepth {
		it.depth--
		it.diag("recursion depth limit")
		return
	}
	if body == nil {
		it.depth--
		return
	}
	for _, stmt := range body.List {
		it.stmt(env, stmt)
	}
	it.depth--
}

func (it *interp) stmt(env *scope, st ast.Stmt) {
	switch s := st.(type) {
	case *ast.ExprStmt:
		it.eval(env, s.X)
	case *ast.AssignStmt:
		vals := make([]value, len(s.Rhs))
		for i, r := range s.Rhs {
			vals[i] = it.eval(env, r)
		}
		for i, lh := range s.Lhs {
			v := value{kind: "unknown"}
			if i < len(vals) {
				v = vals[i]
			}
			switch target := lh.(type) {
			case *ast.Ident:
				env.vars[target.Name] = v
			case *ast.SelectorExpr:
				bv := it.eval(env, target.X)
				if bv.kind == "structv" {
					bv.fields[target.Sel.Name] = v
				}
			}
		}
	case *ast.DeclStmt:
		if gd, ok := s.Decl.(*ast.GenDecl); ok && gd.Tok == token.VAR {
			for _, spec := range gd.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for i, vn := range vs.Names {
					if i < len(vs.Values) {
						env.vars[vn.Name] = it.eval(env, vs.Values[i])
					} else {
						env.vars[vn.Name] = value{kind: "unknown"}
					}
				}
			}
		}
	case *ast.IfStmt:
		if s.Init != nil {
			it.stmt(env, s.Init)
		}
		c := it.eval(env, s.Cond)
		if c.kind == "bool" {
			if c.bl {
				it.evalBody(env, s.Body)
			} else if s.Else != nil {
				it.stmt(env, s.Else)
			}
			return
		}
		// unknown condition: design default = else branch (or nothing)
		if s.Else != nil {
			it.stmt(env, s.Else)
		}
	case *ast.RangeStmt:
		x := it.eval(env, s.X)
		if x.kind != "list" {
			return // ranging unknown data: skip the loop
		}
		for i, item := range x.list {
			sub := &scope{vars: map[string]value{}}
			for k, v := range env.vars {
				sub.vars[k] = v
			}
			if s.Key != nil {
				if id, ok := s.Key.(*ast.Ident); ok && id.Name != "_" {
					sub.vars[id.Name] = value{kind: "num", num: float64(i)}
				}
			}
			if s.Value != nil {
				if id, ok := s.Value.(*ast.Ident); ok && id.Name != "_" {
					sub.vars[id.Name] = item
				}
			}
			it.evalBody(sub, s.Body)
		}
	case *ast.ForStmt:
		// bounded counting loops only: for i := 0; i < N; i++
		start, step, n, ok := it.boundedFor(s, env)
		if !ok || n <= 0 {
			return
		}
		for i := 0; i < n; i++ {
			sub := &scope{vars: map[string]value{}}
			for k, v := range env.vars {
				sub.vars[k] = v
			}
			if id, ok := s.Init.(*ast.AssignStmt); ok && len(id.Lhs) == 1 {
				if id0, ok := id.Lhs[0].(*ast.Ident); ok {
					sub.vars[id0.Name] = value{kind: "num", num: start + float64(i)*step}
				}
			}
			it.evalBody(sub, s.Body)
		}
	case *ast.ReturnStmt, *ast.BranchStmt, *ast.EmptyStmt, *ast.IncDecStmt:
		// return/branch: stop processing this body's remaining statements
		if _, isRet := st.(*ast.ReturnStmt); isRet {
			return
		}
	}
}

// boundedFor evaluates a constant counting loop in the form
// `for i := a; i < b (or <= b); i++/i += N`. It returns the start and step too
// so the loop variable has its real value (2,3,4 — not 0,1,2).
func (it *interp) boundedFor(s *ast.ForStmt, env *scope) (start, step float64, n int, ok bool) {
	if s.Init == nil || s.Cond == nil || s.Post == nil {
		return 0, 0, 0, false
	}
	init, ok := s.Init.(*ast.AssignStmt)
	if !ok || (init.Tok != token.DEFINE && init.Tok != token.ASSIGN) || len(init.Lhs) != 1 || len(init.Rhs) != 1 {
		return 0, 0, 0, false
	}
	loopName := ""
	if id, isID := init.Lhs[0].(*ast.Ident); isID {
		loopName = id.Name
	}
	if loopName == "" || loopName == "_" {
		return 0, 0, 0, false
	}
	a := it.eval(env, init.Rhs[0])
	if a.kind != "num" {
		return 0, 0, 0, false
	}
	bin, ok := s.Cond.(*ast.BinaryExpr)
	if !ok || (bin.Op != token.LSS && bin.Op != token.LEQ) {
		return 0, 0, 0, false
	}
	if id, isID := bin.X.(*ast.Ident); !isID || id.Name != loopName {
		return 0, 0, 0, false
	}
	b := it.eval(env, bin.Y)
	if b.kind != "num" {
		return 0, 0, 0, false
	}
	step = 1
	switch post := s.Post.(type) {
	case *ast.IncDecStmt:
		if post.Tok != token.INC {
			return 0, 0, 0, false
		}
		if id, isID := post.X.(*ast.Ident); !isID || id.Name != loopName {
			return 0, 0, 0, false
		}
	case *ast.AssignStmt:
		if post.Tok != token.ADD_ASSIGN || len(post.Lhs) != 1 || len(post.Rhs) != 1 {
			return 0, 0, 0, false
		}
		if id, isID := post.Lhs[0].(*ast.Ident); !isID || id.Name != loopName {
			return 0, 0, 0, false
		}
		sv := it.eval(env, post.Rhs[0])
		if sv.kind != "num" || sv.num <= 0 {
			return 0, 0, 0, false
		}
		step = sv.num
	default:
		return 0, 0, 0, false
	}
	diff := b.num - a.num
	if bin.Op == token.LSS {
		n = int(math.Ceil(diff/step - 1e-12))
	} else {
		n = int(math.Floor(diff/step+1e-12)) + 1
	}
	if n < 0 || n > 500 {
		return 0, 0, 0, false
	}
	return a.num, step, n, true
}

// eval ----------------------------------------------------------------------

func (it *interp) eval(env *scope, e ast.Expr) value {
	switch x := e.(type) {
	case *ast.BasicLit:
		switch x.Kind {
		case token.STRING:
			return value{kind: "str", str: unquote(x.Value)}
		case token.INT:
			return value{kind: "num", num: intLiteral(x.Value)}
		case token.FLOAT:
			return value{kind: "num", num: num(x.Value)}
		}
		return value{kind: "unknown"}
	case *ast.Ident:
		if x.Name == "nil" || x.Name == "_" {
			return value{kind: "unknown"}
		}
		if x.Name == "true" {
			return value{kind: "bool", bl: true}
		}
		if x.Name == "false" {
			return value{kind: "bool", bl: false}
		}
		if v, ok := env.vars[x.Name]; ok {
			return v
		}
		if v, ok := it.globals[x.Name]; ok {
			return v
		}
		if fn, ok := it.funcs[x.Name]; ok {
			return value{kind: "fn", fn: fn}
		}
		return value{kind: "unknown"}
	case *ast.ParenExpr:
		return it.eval(env, x.X)
	case *ast.UnaryExpr:
		v := it.eval(env, x.X)
		if x.Op == token.SUB && v.kind == "num" {
			v.num = -v.num
			return v
		}
		if x.Op == token.AND {
			return value{kind: "unknown"}
		}
		return v
	case *ast.BinaryExpr:
		return it.binary(env, x)
	case *ast.SelectorExpr:
		return it.selector(env, x)
	case *ast.CallExpr:
		return it.call(env, x)
	case *ast.CompositeLit:
		return it.composite(env, x)
	case *ast.FuncLit:
		return value{kind: "fn_clo", clo: x, cloEnv: env}
	case *ast.IndexExpr:
		c := it.eval(env, x.X)
		idx := it.eval(env, x.Index)
		if c.kind == "list" && idx.kind == "num" {
			i := int(idx.num)
			if i >= 0 && i < len(c.list) {
				return c.list[i]
			}
		}
		return value{kind: "unknown"}
	}
	return value{kind: "unknown"}
}

func (it *interp) binary(env *scope, x *ast.BinaryExpr) value {
	a := it.eval(env, x.X)
	b := it.eval(env, x.Y)
	nums := a.kind == "num" && b.kind == "num"
	strs := a.kind == "str" && b.kind == "str"
	switch x.Op {
	case token.ADD:
		if nums {
			return value{kind: "num", num: a.num + b.num}
		}
		if strs {
			return value{kind: "str", str: a.str + b.str}
		}
	case token.SUB, token.MUL, token.QUO:
		if nums {
			switch x.Op {
			case token.SUB:
				return value{kind: "num", num: a.num - b.num}
			case token.MUL:
				return value{kind: "num", num: a.num * b.num}
			case token.QUO:
				if b.num != 0 {
					return value{kind: "num", num: a.num / b.num}
				}
			}
		}
	case token.EQL, token.NEQ:
		if nums {
			return value{kind: "bool", bl: (a.num == b.num) == (x.Op == token.EQL)}
		}
		if strs {
			return value{kind: "bool", bl: (a.str == b.str) == (x.Op == token.EQL)}
		}
		return value{kind: "unknown"}
	case token.LAND, token.LOR:
		if a.kind == "bool" && b.kind == "bool" {
			if x.Op == token.LAND {
				return value{kind: "bool", bl: a.bl && b.bl}
			}
			return value{kind: "bool", bl: a.bl || b.bl}
		}
	}
	return value{kind: "unknown"}
}

func (it *interp) selector(env *scope, x *ast.SelectorExpr) value {
	// style package constants and constructors are handled at call time;
	// here: identifiers base values
	if id, ok := x.X.(*ast.Ident); ok {
		if it.isStyleName(id.Name) {
			switch x.Sel.Name {
			case "Fill":
				return value{kind: "fill"}
			case "Center", "Start", "End", "Baseline":
				return value{kind: "align", str: strings.ToLower(x.Sel.Name)}
			case "SpaceBetween", "SpaceAround", "SpaceEvenly":
				return value{kind: "justify", str: strings.ToLower(x.Sel.Name)}
			case "Bold", "Medium", "Regular", "Light", "Black", "Semibold":
				return value{kind: "weight", str: strings.ToLower(x.Sel.Name)}
			}
			// function selectors become attr markers, consumed by call
			return value{kind: "pkg", pkg: "s", str: x.Sel.Name}
		}
		if it.isUIName(id.Name) {
			return value{kind: "pkg", pkg: "ui", str: x.Sel.Name}
		}
	}
	base := it.eval(env, x.X)
	if base.kind == "structv" {
		if v, ok := base.fields[x.Sel.Name]; ok {
			return v
		}
	}
	return value{kind: "unknown"}
}

func (it *interp) composite(env *scope, x *ast.CompositeLit) value {
	// []T{...} → list; struct T{...} → structv (fields resolved vs theme later)
	if _, isArr := x.Type.(*ast.ArrayType); isArr || x.Type == nil {
		lst := value{kind: "list", list: []value{}}
		for _, elt := range x.Elts {
			lst.list = append(lst.list, it.eval(env, elt))
		}
		return lst
	}
	sv := value{kind: "structv", fields: map[string]value{}}
	for _, elt := range x.Elts {
		if kv, ok := elt.(*ast.KeyValueExpr); ok {
			if k, ok := kv.Key.(*ast.Ident); ok {
				sv.fields[k.Name] = it.eval(env, kv.Value)
			}
		}
	}
	return sv
}

func (it *interp) call(env *scope, x *ast.CallExpr) value {
	// ui.* constructors
	if sel, ok := x.Fun.(*ast.SelectorExpr); ok {
		if id, ok := sel.X.(*ast.Ident); ok && it.isUIName(id.Name) {
			return it.uiCall(env, sel.Sel.Name, x)
		}
		if id, ok := sel.X.(*ast.Ident); ok && it.isStyleName(id.Name) {
			return it.styleCall(sel.Sel.Name, x, env)
		}
		// method on a receiver value
		recv := it.eval(env, sel.X)
		if recv.kind == "elem" {
			return it.elemMethod(env, recv.node, sel.Sel.Name, x)
		}
		if recv.kind == "fn" || recv.kind == "fn_clo" {
			return it.callFn(env, recv, x.Args)
		}
		return value{kind: "unknown"}
	}
	// package-local function call
	if id, ok := x.Fun.(*ast.Ident); ok {
		if fn, ok2 := it.funcs[id.Name]; ok2 {
			sub := &scope{vars: map[string]value{}}
			for k, v := range it.globals {
				sub.vars[k] = v
			}
			if fn.Type.Params != nil {
				i := 0
				for _, pf := range fn.Type.Params.List {
					for _, pn := range pf.Names {
						v := value{kind: "unknown"}
						if i < len(x.Args) {
							v = it.eval(env, x.Args[i])
						}
						sub.vars[pn.Name] = v
						i++
					}
					if len(pf.Names) == 0 {
						i++ // unnamed parameter still consumes one argument
					}
				}
			}
			it.evalBody(sub, fn.Body)
			return value{kind: "unknown"}
		}
	}
	return value{kind: "unknown"}
}

func (it *interp) callFn(env *scope, f value, args []ast.Expr) value {
	if f.kind == "fn_clo" {
		sub := &scope{vars: map[string]value{}}
		for k, v := range f.cloEnv.vars {
			sub.vars[k] = v
		}
		if ft := f.clo.Type; ft != nil && ft.Params != nil {
			i := 0
			for _, pf := range ft.Params.List {
				for _, pn := range pf.Names {
					if i < len(args) {
						sub.vars[pn.Name] = it.eval(env, args[i])
					} else {
						sub.vars[pn.Name] = value{kind: "unknown"}
					}
					i++
				}
			}
		}
		it.evalBody(sub, f.clo.Body)
		return value{kind: "unknown"}
	}
	if f.kind == "fn" && f.fn != nil {
		sub := &scope{vars: map[string]value{}}
		for k, v := range it.globals {
			sub.vars[k] = v
		}
		if f.fn.Type.Params != nil {
			i := 0
			for _, pf := range f.fn.Type.Params.List {
				for _, pn := range pf.Names {
					if i < len(args) {
						sub.vars[pn.Name] = it.eval(env, args[i])
					} else {
						sub.vars[pn.Name] = value{kind: "unknown"}
					}
					i++
				}
			}
		}
		it.evalBody(sub, f.fn.Body)
	}
	return value{kind: "unknown"}
}

func (it *interp) elemMethod(env *scope, n *Node, name string, x *ast.CallExpr) value {
	switch name {
	case "Style":
		for _, a := range x.Args {
			v := it.eval(env, a)
			switch v.kind {
			case "attr":
				it.applyAttr(n, v.attrs[0])
			case "attrs":
				for _, at := range v.attrs {
					it.applyAttr(n, at)
				}
			}
		}
		return value{kind: "elem", node: n}
	case "Children":
		if len(x.Args) == 1 {
			if fl, ok := x.Args[0].(*ast.FuncLit); ok {
				it.push(n)
				it.evalBody(env, fl.Body)
				it.pop()
			}
		}
		return value{kind: "elem", node: n}
	case "OnClick", "OnHover", "OnPress", "Label", "Disabled", "Placeholder":
		// events and labels: design preview ignores them (args unevaluated)
		return value{kind: "elem", node: n}
	}
	return value{kind: "elem", node: n}
}

func (it *interp) applyAttr(n *Node, a attr) {
	if n.Style == nil {
		n.Style = &Style{}
	}
	st := n.Style
	arg0 := func() value {
		if len(a.args) == 0 {
			return value{kind: "unknown"}
		}
		return a.args[0]
	}
	switch a.name {
	case "Width":
		v := arg0()
		if v.kind == "fill" {
			st.WFill = true
		} else if v.kind == "num" {
			st.W = float32(v.num)
		}
	case "Height":
		v := arg0()
		if v.kind == "fill" {
			st.HFill = true
		} else if v.kind == "num" {
			st.H = float32(v.num)
		}
	case "Padding":
		switch len(a.args) {
		case 1:
			if v := a.args[0]; v.kind == "num" {
				st.PadT, st.PadR, st.PadB, st.PadL = float32(v.num), float32(v.num), float32(v.num), float32(v.num)
				st.PadSet = true
			}
		case 2:
			t, h := a.args[0], a.args[1]
			if t.kind == "num" && h.kind == "num" {
				st.PadT, st.PadB, st.PadR, st.PadL = float32(t.num), float32(t.num), float32(h.num), float32(h.num)
				st.PadSet = true
			}
		case 4:
			ok := true
			for _, v := range a.args {
				if v.kind != "num" {
					ok = false
				}
			}
			if ok {
				st.PadT = float32(a.args[0].num)
				st.PadR = float32(a.args[1].num)
				st.PadB = float32(a.args[2].num)
				st.PadL = float32(a.args[3].num)
				st.PadSet = true
			}
		}
	case "Gap":
		if v := arg0(); v.kind == "num" {
			st.Gap = float32(v.num)
		}
	case "Align":
		if v := arg0(); v.kind == "align" {
			st.Align = v.str
		}
	case "Justify":
		if v := arg0(); v.kind == "justify" {
			st.Justify = v.str
		}
	case "Background", "Bg":
		if v := arg0(); v.kind == "color" || v.kind == "str" {
			st.Bg = v.str
		}
	case "TextColor":
		if v := arg0(); v.kind == "color" || v.kind == "str" {
			st.TextColor = v.str
		}
	case "FontSize":
		if v := arg0(); v.kind == "num" {
			st.FontSize = float32(v.num)
		} else {
			st.FontSize = 14 // unknown size: design default
		}
	case "FontWeight":
		if v := arg0(); v.kind == "weight" {
			st.Weight = v.str
		}
	case "Radius":
		if v := arg0(); v.kind == "num" {
			st.Radius = float32(v.num)
		}
	case "BorderWidth":
		if len(a.args) == 1 && a.args[0].kind == "num" {
			b := float32(a.args[0].num)
			st.BorderT, st.BorderR, st.BorderB, st.BorderL = b, b, b, b
			st.BorderSet = true
		} else if len(a.args) == 4 {
			ok := true
			for _, v := range a.args {
				if v.kind != "num" {
					ok = false
				}
			}
			if ok {
				st.BorderT = float32(a.args[0].num)
				st.BorderR = float32(a.args[1].num)
				st.BorderB = float32(a.args[2].num)
				st.BorderL = float32(a.args[3].num)
				st.BorderSet = true
			}
		}
	case "BorderColor":
		if v := arg0(); v.kind == "color" || v.kind == "str" {
			st.BorderC = v.str
		}
	}
}

func (it *interp) uiCall(env *scope, name string, x *ast.CallExpr) value {
	arg := func(i int) value {
		if i >= len(x.Args) {
			return value{kind: "unknown"}
		}
		return it.eval(env, x.Args[i])
	}
	kindOf := map[string]string{
		"Column": KindColumn, "Row": KindRow, "Spacer": KindSpacer,
		"Divider": KindDivider,
	}
	if k, ok := kindOf[name]; ok {
		n := &Node{Kind: k}
		it.add(n)
		return value{kind: "elem", node: n}
	}
	switch name {
	case "Text":
		v := arg(0)
		n := &Node{Kind: KindText}
		if v.kind == "str" {
			n.Text = v.str
		}
		it.add(n)
		return value{kind: "elem", node: n}
	case "Textf":
		format := arg(0)
		args := make([]value, len(x.Args)-1)
		for i := 1; i < len(x.Args); i++ {
			args[i-1] = it.eval(env, x.Args[i])
		}
		n := &Node{Kind: KindText}
		if format.kind == "str" {
			n.Text = sprintFormat(format.str, args)
		}
		it.add(n)
		return value{kind: "elem", node: n}
	case "Button", "PrimaryButton":
		v := arg(0)
		n := &Node{Kind: KindButton}
		if name == "PrimaryButton" {
			n.Kind = KindPrimaryBtn
		}
		if v.kind == "str" {
			n.Text = v.str
		}
		it.add(n)
		return value{kind: "elem", node: n}
	case "Slider":
		n := &Node{Kind: KindSlider}
		if mn := arg(1); mn.kind == "num" {
			n.Min = mn.num
		}
		if mx := arg(2); mx.kind == "num" {
			n.Max = mx.num
		} else {
			n.Max = 1
		}
		if n.Max <= n.Min {
			n.Max = n.Min + 1
		}
		n.Text = fmt.Sprintf("%v", midOf(n.Min, n.Max))
		it.add(n)
		return value{kind: "elem", node: n}
	case "Toggle":
		n := &Node{Kind: KindToggle}
		if v := arg(1); v.kind == "str" {
			n.Text = v.str
		}
		it.add(n)
		return value{kind: "elem", node: n}
	case "Segmented":
		n := &Node{Kind: KindSegmented}
		for i := 1; i < len(x.Args); i++ {
			if v := it.eval(env, x.Args[i]); v.kind == "str" {
				n.Items = append(n.Items, v.str)
			}
		}
		it.add(n)
		return value{kind: "elem", node: n}
	case "NewSignal":
		return value{kind: "unknown"}
	}
	it.diag("ui.%s: not interpreted", name)
	return value{kind: "unknown"}
}

func midOf(min, max float64) float64 {
	if min > max {
		min, max = max, min
	}
	return (min + max) / 2
}

// s.* calls: Of wraps attrs; others produce a single attr or a color.
func (it *interp) styleCall(name string, x *ast.CallExpr, env *scope) value {
	args := make([]value, len(x.Args))
	for i, a := range x.Args {
		args[i] = it.eval(env, a)
	}
	if name == "Of" {
		out := []attr{}
		for _, v := range args {
			switch v.kind {
			case "attr":
				out = append(out, v.attrs[0])
			case "attrs":
				out = append(out, v.attrs...)
			}
		}
		return value{kind: "attrs", attrs: out}
	}
	if name == "Hex" || name == "Rgb" {
		if len(args) == 1 && args[0].kind == "str" {
			return value{kind: "color", str: args[0].str}
		}
		return value{kind: "unknown"}
	}
	return value{kind: "attr", attrs: []attr{{name: name, args: args}}}
}

// Textf evaluation: replace verbs with args; unknown args render defaults.
func sprintFormat(format string, args []value) string {
	var b strings.Builder
	ai := 0
	i := 0
	for i < len(format) {
		c := format[i]
		if c != '%' {
			b.WriteByte(c)
			i++
			continue
		}
		// scan the verb: flags, width, precision, then verb char
		j := i + 1
		for j < len(format) && strings.ContainsRune("-+ #0123456789.", rune(format[j])) {
			j++
		}
		if j >= len(format) {
			b.WriteByte(c)
			break
		}
		verb := format[j]
		verbText := format[i : j+1]
		if verb == '%' {
			b.WriteByte('%')
			i = j + 1
			continue
		}
		var arg value
		if ai < len(args) {
			arg = args[ai]
		} else {
			arg = value{kind: "unknown"}
		}
		ai++
		switch verb {
		case 'd', 'v':
			if arg.kind == "num" {
				b.WriteString(fmt.Sprintf("%d", int(arg.num)))
			} else {
				b.WriteString("0")
			}
		case 's':
			if arg.kind == "str" {
				b.WriteString(arg.str)
			}
		case 'f', 'g':
			n := 0.0
			if arg.kind == "num" {
				n = arg.num
			}
			// honor %.Nf precision from the verb text
			prec := -1
			if dot := strings.IndexByte(verbText, '.'); dot >= 0 {
				digits := verbText[dot+1 : len(verbText)-1]
				fmt.Sscanf(digits, "%d", &prec)
			}
			if prec >= 0 {
				b.WriteString(fmt.Sprintf("%.*f", prec, n))
			} else {
				b.WriteString(fmt.Sprintf("%v", n))
			}
		default:
			if arg.kind == "str" {
				b.WriteString(arg.str)
			} else if arg.kind == "num" {
				b.WriteString(fmt.Sprintf("%d", int(arg.num)))
			} else {
				b.WriteString("…")
			}
		}
		i = j + 1
	}
	return b.String()
}

func unquote(s string) string {
	if u, err := strconv.Unquote(s); err == nil {
		return u
	}
	return s
}

func strconvUnquote(s string) (string, error) {
	return strconv.Unquote(s)
}

func num(s string) float64 {
	f, err := strconv.ParseFloat(strings.ReplaceAll(s, "_", ""), 64)
	if err != nil {
		return 0
	}
	return f
}

// intLiteral parses Go integer syntax (0b/0o/0x, leading-zero octal, and
// digit separators) with the real Go rules. ParseFloat would silently read
// 010 as ten and 0x10 as zero.
func intLiteral(s string) float64 {
	if v := constant.MakeFromLiteral(s, token.INT, 0); v.Kind() == constant.Int {
		if f, err := strconv.ParseFloat(v.ExactString(), 64); err == nil {
			return f
		}
	}
	return num(s)
}

func parseNum(s string) float64 {
	return num(s)
}

func parseString(s string) (string, error) {
	return strconv.Unquote(s)
}
