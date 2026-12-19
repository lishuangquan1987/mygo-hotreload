package frame

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

// A v0 view that never touches app.count must NOT inherit the constructor cell:
// signals are claimed lazily by the views that read them.
func TestSignalCellClaimLazily(t *testing.T) {
	a := &analyzer{signals: map[string]string{"app.count": "0"}}
	w := a.newWalker()
	root := w.walkFunc(&viewFunc{decl: &ast.FuncDecl{
		Type: &ast.FuncType{Params: &ast.FieldList{}},
		Body: &ast.BlockStmt{List: []ast.Stmt{}},
	}})
	if len(root.Live.cells) != 0 {
		t.Fatalf("phantom cell leaked into unrelated page: %+v", root.Live.cells)
	}
}

// A view reading a.page claims the constructor-wired cell lazily (via expr).
func TestLazySignalClaim(t *testing.T) {
	a := &analyzer{signals: map[string]string{"a.page": "0"}}
	w := a.newWalker()
	sc := &scope{vars: map[string]*Node{}, a: a, state: newCompState()}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "v.go", "package v\nvar a struct{ page int }\nvar _ = a.page", 0)
	if err != nil {
		t.Fatal(err)
	}
	sel := f.Decls[1].(*ast.GenDecl).Specs[0].(*ast.ValueSpec).Values[0].(*ast.SelectorExpr)
	js, ok := w.expr(sel, sc)
	if !ok {
		t.Fatal("expr failed to compile a.page")
	}
	if js != "S.s_a_page" {
		t.Fatalf("js = %q", js)
	}
	if len(sc.state.cells) != 1 {
		t.Fatalf("cell not claimed: %+v", sc.state.cells)
	}
}

// v1 length sentinels map to CSS: s.Width(s.Fill) is 100%%, not -1000100px.
func TestLengthCSS(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"-1000100", "100%"}, // s.Fill
		{"-2", "auto"},       // s.Auto
		{"-1000005", "5%"},   // s.Percent(5) sentinel encoding
		{"190", "190px"},     // plain DIPs
	} {
		if got := lengthCSS(c.in); got != c.want {
			t.Errorf("lengthCSS(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
