package frame

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"strings"
	"testing"

	"golang.org/x/tools/go/packages"
)

func TestLenExprForSliceArrayMapAndString(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "view.go", `package v
func Demo() {
	_ = len(items)
	_ = len(mapping)
	_ = len(fixed)
	_ = len("中文")
}`, 0)
	if err != nil {
		t.Fatal(err)
	}
	fd := f.Decls[0].(*ast.FuncDecl)
	info := &types.Info{Types: map[ast.Expr]types.TypeAndValue{}, Uses: map[*ast.Ident]types.Object{}, Defs: map[*ast.Ident]types.Object{}}
	var calls []*ast.CallExpr
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		if c, ok := n.(*ast.CallExpr); ok {
			calls = append(calls, c)
		}
		return true
	})
	if len(calls) != 4 {
		t.Fatalf("calls = %d", len(calls))
	}
	typesFor := []types.Type{
		types.NewSlice(types.Typ[types.String]),
		types.NewMap(types.Typ[types.String], types.Typ[types.Int]),
		types.NewArray(types.Typ[types.Int], 3),
		types.Typ[types.String],
	}
	for i, c := range calls {
		info.Types[c.Args[0]] = types.TypeAndValue{Type: typesFor[i]}
		info.Types[c] = types.TypeAndValue{Type: types.Typ[types.Int]}
	}
	a := &analyzer{uiPath: "github.com/egoist/mygo/ui"}
	w := &walker{a: a, fset: fset, visiting: map[string]bool{}}
	sc := &scope{vars: map[string]*Node{}, a: a, pkg: &packages.Package{TypesInfo: info}, state: newCompState(), cellAlias: map[string]string{},
		jsLocals: map[string]string{"items": "items", "mapping": "mapping", "fixed": "fixed"}}
	want := []string{".length", "Object.keys(", ".length", "TextEncoder().encode("}
	for i, c := range calls {
		got, ok := w.expr(c, sc)
		if !ok || !strings.Contains(got, want[i]) {
			t.Errorf("len expression %d = %q, %v; want substring %q", i, got, ok, want[i])
		}
	}
}

func TestBuilderDisabledAndOptionFalse(t *testing.T) {
	root, _ := compileView(t, `
func Demo() {
	ui.Button("a").Disabled(true)
	ui.Button("b").Disabled(false)
	ant.Button("c", ant.Disabled(false))
}`)
	var buttons []*Node
	var walk func(*Node)
	walk = func(n *Node) {
		if n.Comp == "button" {
			buttons = append(buttons, n)
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(root)
	if len(buttons) != 3 {
		t.Fatalf("buttons = %d", len(buttons))
	}
	if _, ok := buttons[0].Attr["disabled"]; !ok {
		t.Error("builder .Disabled(true) did not set disabled")
	}
	for _, n := range buttons[1:] {
		if _, ok := n.Attr["disabled"]; ok {
			t.Error("Disabled(false) still rendered disabled")
		}
	}
}
