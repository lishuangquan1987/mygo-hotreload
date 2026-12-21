package frame

// Regression tests for the reviewed findings: builder-method handlers,
// signal discovery across declaration forms, JSON-safe initial values,
// guard-rooted components, and honest operator compilation.

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/tools/go/packages"
)

// C1: v1 builder-method handlers (.OnClick(func(){…})) must compile, the
// same as the trailing ant.OnClick(…) option form.
func TestBuilderMethodOnClickCompiles(t *testing.T) {
	root, st := compileView(t, `
func Demo() {
	col := ui.Column()
	n := ui.NewSignal(0)
	col.Children(func() {
		ui.Button("click me").OnClick(func() { n.Update(func(v int) int { return v + 1 }) })
	})
}`)
	btn := findNode(root, func(n *Node) bool { return n.Comp == "button" })
	if btn == nil {
		t.Fatal("no button node")
	}
	if btn.OnClick == "" {
		t.Fatalf("OnClick empty: handler dropped; state = %+v", st.cells)
	}
	if !strings.Contains(btn.OnClick, "S.s_n") {
		t.Fatalf("OnClick = %q, want a write to S.s_n", btn.OnClick)
	}
}

// C2a: signals wired inside a composite literal (&App{page: ui.NewSignal(0)})
// must be discovered with key "recv.field".
func TestDiscoverSignalsCompositeLiteral(t *testing.T) {
	a := analyzeSrc(t, `
package app

type App struct{ page int }

func NewApp() *App {
	return &App{page: newUISignal()}
}
`)
	if got, ok := a.signals["app.page"]; !ok {
		t.Fatalf("app.page not discovered: %+v", a.signals)
	} else if got != "0" {
		t.Fatalf("app.page init = %q, want \"0\"", got)
	}
}

// C2b: package-level `var clicks = ui.NewSignal(0)` must be discovered.
func TestDiscoverSignalsPackageVar(t *testing.T) {
	a := analyzeSrc(t, `
package app

var clicks = newUISignal()
`)
	if got, ok := a.signals["clicks"]; !ok {
		t.Fatalf("clicks not discovered: %+v", a.signals)
	} else if got != "0" {
		t.Fatalf("clicks init = %q, want \"0\"", got)
	}
}

// analyzeSrc parses src as one file and runs discoverSignals over it.
// The ui.NewSignal(0) call in tests must be written as ui.NewSignal(<lit>);
// newUISignal() above is substituted so the fixture compiles as plain AST
// (discoverSignals is a pure AST scan, no type info involved).
func analyzeSrc(t *testing.T, src string) *analyzer {
	t.Helper()
	src = strings.ReplaceAll(src, "newUISignal()", "ui.NewSignal(0)")
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "app.go", src, 0)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	a := &analyzer{}
	a.pkgs = []*packages.Package{{Syntax: []*ast.File{f}}}
	a.discoverSignals()
	return a
}

// M5: initializers must be valid JSON — a raw backtick string or a rune
// literal would throw at the page's JSON.parse and kill all interactivity.
func TestSignalInitJSONSafe(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "v.go", `
package v
var a = ui.NewSignal(`+"`raw\nstring`"+`)
var b = ui.NewSignal('x')
var c = ui.NewSignal(42)
var d = ui.NewSignal("quoted \"inner\"")
`, 0)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	a := &analyzer{}
	a.pkgs = []*packages.Package{{Syntax: []*ast.File{f}}}
	a.discoverSignals()
	for key, want := range map[string]string{
		// The backtick literal holds a real newline (the fixture concatenates
		// it through an interpreted string), so the JSON encoding is \n.
		"a": `"raw\nstring"`,
		"b": "120", // rune is an integer constant
		"c": "42",  // numeric passes through
		"d": `"quoted \"inner\""`,
	} {
		got, ok := a.signals[key]
		if !ok {
			t.Fatalf("%s not discovered: %+v", key, a.signals)
		}
		if got != want {
			t.Errorf("%s init = %q, want %q", key, got, want)
		}
	}
}

// M4: `if ui.Button(c, "Save").Clicked() { … }` renders the button AND the
// guard; a plain state guard keeps the old cond-node shape.
func TestIfWithComponentRoot(t *testing.T) {
	root, _ := compileView(t, `
func Demo(c *ui.Context) {
	if ui.Button(c, "Save").Clicked() {
		ant.Message(c, "saved")
	}
	if *saved {
		ui.Text(c, "yes")
	}
}`)
	btn := findNode(root, func(n *Node) bool { return n.Comp == "button" })
	if btn == nil {
		t.Fatal("guarded button vanished")
	}
	cond := findNode(root, func(n *Node) bool { return n.Kind == "cond" && n.Comp == "" })
	if cond == nil {
		t.Fatal("plain guard lost its cond node")
	}
}

// M4 edge: a guard on a builder variable has no component root (the node
// was already emitted where the variable was built) — no duplicate button.
func TestIfOnBuilderVarNoDuplicate(t *testing.T) {
	root, _ := compileView(t, `
func Demo(c *ui.Context) {
	b := ui.Button(c, "Save")
	if b.Clicked() {
		*n++
	}
}`)
	btns := 0
	countNodes(root, func(n *Node) bool {
		if n.Comp == "button" {
			btns++
		}
		return false
	})
	if btns != 1 {
		t.Fatalf("button count = %d, want 1 (no duplicate from the guard)", btns)
	}
}

func countNodes(n *Node, pred func(*Node) bool) {
	pred(n)
	for _, c := range n.Children {
		countNodes(c, pred)
	}
}

// m12: an operator the runtime cannot evaluate keeps the guard static
// (ok=false), never a /*?*/ comment that makes new Function throw.
func TestUnknownBinOpStaysStatic(t *testing.T) {
	root, _ := compileView(t, `
func Demo(c *ui.Context) {
	if *n % 2 == 0 {
		ui.Text(c, "even")
	}
}`)
	cond := findNode(root, func(n *Node) bool { return n.Kind == "cond" })
	if cond == nil {
		t.Fatal("no cond node")
	}
	if cond.Cond != "" || strings.Contains(cond.Cond, "?") {
		t.Fatalf("Cond = %q, want \"\" (static guard, both branches shown)", cond.Cond)
	}
}

// m6: %02d items — the verb parser must consume flags/width, not charset.
func TestSprintfVerbWidth(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "v.go", `package v
var x = fmt.Sprintf("%02d items", 3)
`, 0)
	if err != nil {
		t.Fatal(err)
	}
	w := &walker{a: &analyzer{}}
	as := f.Decls[0].(*ast.GenDecl).Specs[0].(*ast.ValueSpec).Values[0].(*ast.CallExpr)
	v, ok := evalExpr(as, nil, w)
	if !ok {
		t.Fatal("Sprintf not evaluated")
	}
	if v != "03 items" {
		t.Fatalf("got %q, want %q", v, "03 items")
	}
}

// m6 edge: a verb a wireframe cannot reproduce refuses the whole Sprintf.
func TestSprintfUnhandledVerbRefused(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "v.go", `package v
var x = fmt.Sprintf("%q string", 3)
`, 0)
	if err != nil {
		t.Fatal(err)
	}
	w := &walker{a: &analyzer{}}
	as := f.Decls[0].(*ast.GenDecl).Specs[0].(*ast.ValueSpec).Values[0].(*ast.CallExpr)
	if _, ok := evalExpr(as, nil, w); ok {
		t.Fatal("unhandled verb should not be silently substituted")
	}
}

// m9: placeholder/disabled/readonly never leak into style="…".
func TestAttrStyleSkipsElementAttrs(t *testing.T) {
	got := attrStyle(map[string]string{
		"placeholder": "姓名",
		"disabled":    "",
		"color":       "#333",
	})
	if strings.Contains(got, "placeholder") || strings.Contains(got, "disabled") {
		t.Fatalf("element attrs leaked into style: %q", got)
	}
	if got != "color:#333;" {
		t.Fatalf("style = %q", got)
	}
}

// m17: the generic rendering carries live attrs (handler) and dynamic text.
func TestGenericLiveAttrsAndText(t *testing.T) {
	root, _ := compileView(t, `
func Demo() {
	ui.Slider(someSignal)
}`)
	g := findNode(root, func(n *Node) bool { return n.Comp == "generic" })
	if g == nil {
		t.Skip("fixture has no generic node")
	}
	out := renderNode(g)
	if g.OnClick != "" && !strings.Contains(out, "data-click") {
		t.Fatal("generic dropped data-click")
	}
	if g.TextJS != "" && !strings.Contains(out, "data-text") {
		t.Fatal("generic dropped data-text")
	}
}

// m16: exprText reads each source file once (cached), and still returns the
// expression text. The fixture file must exist at the path recorded in the
// fset, so it is written to the test's temp dir (as the real fset holds
// absolute paths).
func TestExprTextCached(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v.go")
	src := "package v\nvar x = 1 + 2\n"
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, src, 0)
	if err != nil {
		t.Fatal(err)
	}
	w := &walker{a: &analyzer{}, fset: fset, visiting: map[string]bool{}}
	bin := f.Decls[0].(*ast.GenDecl).Specs[0].(*ast.ValueSpec).Values[0]
	if got := w.exprText(bin); got != "1 + 2" {
		t.Fatalf("exprText = %q", got)
	}
	if len(w.srcCache) != 1 {
		t.Fatalf("srcCache entries = %d, want 1", len(w.srcCache))
	}
	if w.exprText(bin) != "1 + 2" {
		t.Fatal("second read differs")
	}
}
