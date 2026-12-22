package design

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"testing"
)

func TestGoStringAndNumberLiterals(t *testing.T) {
	if got := unquote(`"你好"`); got != "你好" {
		t.Errorf("unicode escape = %q", got)
	}
	if got := unquote("`raw\\n`"); got != `raw\n` {
		t.Errorf("raw string = %q", got)
	}
	if got := unquote(`"\x41"`); got != "A" {
		t.Errorf("hex escape = %q", got)
	}
	for in, want := range map[string]float64{
		"1e3": 1000, "-2.5e-1": -0.25, "1_000": 1000, "42": 42,
	} {
		if got := num(in); got != want {
			t.Errorf("num(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestGroupedParameterBinding(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "v.go", `package v
func label(a, b string) { ui.Text(a); ui.Text(b) }
func View() { label("A", "B") }
`, 0)
	if err != nil {
		t.Fatal(err)
	}
	it := &interp{
		fset:    fset,
		funcs:   map[string]*ast.FuncDecl{},
		globals: map[string]value{},
		theme:   map[string]any{},
	}
	for _, d := range f.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok {
			it.funcs[fd.Name.Name] = fd
		}
	}
	it.evalBody(it.globalScope(), it.funcs["View"].Body)
	if len(it.root) != 2 || it.root[0].Text != "A" || it.root[1].Text != "B" {
		got := []string{}
		for _, n := range it.root {
			got = append(got, n.Text)
		}
		t.Fatalf("texts = %v, want [A B]", got)
	}
}

func TestGoIntegerLiteralBases(t *testing.T) {
	cases := map[string]float64{"010": 8, "0o17": 15, "0x10": 16, "0b101": 5, "1_000": 1000}
	for in, want := range cases {
		if got := intLiteral(in); got != want {
			t.Errorf("intLiteral(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestDesignLoopStartConditionAndStep(t *testing.T) {
	dir := t.TempDir()
	src := `package v
import u "github.com/egoist/mygo/ui"
func View() {
	for i := 2; i <= 4; i++ {
		u.Text("row")
		if i == 3 { u.Text("three") }
	}
	for j := 0; j < 6; j += 2 {
		u.Text("even")
	}
}`
	if err := os.WriteFile(filepath.Join(dir, "view.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := Parse(dir, "View", nil)
	if err != nil {
		t.Fatal(err)
	}
	rows, threes, evens := 0, 0, 0
	for _, n := range res.Root {
		switch n.Text {
		case "row":
			rows++
		case "three":
			threes++
		case "even":
			evens++
		}
	}
	if rows != 3 || threes != 1 || evens != 3 {
		t.Fatalf("rows=%d threes=%d evens=%d, want 3/1/3 (root=%d)", rows, threes, evens, len(res.Root))
	}
}
