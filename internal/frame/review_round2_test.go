package frame

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"strings"
	"testing"

	"golang.org/x/tools/go/packages"
)

func TestLoopCountHonoursStartAndStep(t *testing.T) {
	root, _ := compileView(t, `
func Demo() {
	n := ui.NewSignal(10)
	for i := 5; i < *n; i++ {
		ui.Text("row")
	}
	for j := 0; j < 10; j += 2 {
		ui.Text("step")
	}
}`)
	var loops []*Node
	var walk func(*Node)
	walk = func(n *Node) {
		if n.Kind == "loop" {
			loops = append(loops, n)
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(root)
	if len(loops) != 2 {
		t.Fatalf("loops = %d, want 2", len(loops))
	}
	if !strings.Contains(loops[0].Count, "- 5") || !strings.Contains(loops[0].Count, "Math.max(0") {
		t.Errorf("non-zero start count = %q, want max(0, n - 5)", loops[0].Count)
	}
	if loops[1].Count != "" {
		t.Errorf("non-unit step loop got live count %q; it must stay honest/static", loops[1].Count)
	}
}

func TestGuardComponentKeepsBuilderOnClick(t *testing.T) {
	root, _ := compileView(t, `
func Demo() {
	n := ui.NewSignal(0)
	if ui.Button("x").OnClick(func() { n.Set(1) }).Clicked() {
		n.Set(2)
	}
}`)
	btn := findNode(root, func(n *Node) bool { return n.Comp == "button" })
	if btn == nil {
		t.Fatal("button missing")
	}
	if !strings.Contains(btn.OnClick, "S.s_n = 1") || !strings.Contains(btn.OnClick, "S.s_n = 2") {
		t.Fatalf("both click handlers must survive; got OnClick=%q", btn.OnClick)
	}
}

func TestPackageSignalDoesNotClaimFieldAlias(t *testing.T) {
	a := &analyzer{
		pkgSignals: map[string]string{"clicks": "0"},
		signals:    map[string]string{"clicks": "0", "size": "99"},
	}
	w := a.newWalker()
	sc := &scope{vars: map[string]*Node{}, a: a, state: newCompState()}
	if js, ok := w.expr(&ast.Ident{Name: "size"}, sc); ok {
		t.Fatalf("ordinary identifier `size` was compiled as a cell (%q) from a field alias", js)
	}
}

func TestStateJSONEscapesKeysAsJSON(t *testing.T) {
	root := &Node{Live: &compState{cells: []*cell{
		{name: "S.x", key: "a\x01b\"\n", init: "false", typ: "bool"},
	}}}
	raw := stateJSON(root)
	var cells []map[string]any
	if err := json.Unmarshal([]byte(raw), &cells); err != nil {
		t.Fatalf("stateJSON is not valid JSON: %v\n%s", err, raw)
	}
	if len(cells) != 1 || cells[0]["k"] != "a\x01b\"\n" {
		t.Fatalf("decoded cells = %#v", cells)
	}
}

func TestDisabledSliderAndCheckbox(t *testing.T) {
	root, _ := compileView(t, `
func Demo() {
	vol := ui.NewSignal(0)
	on := ui.NewSignal(false)
	ant.Slider(vol, ant.NumberRange(0, 3), ant.Disabled(true))
	ant.Checkbox(on, "agree", ant.Disabled(true))
}`)
	slider := findNode(root, func(n *Node) bool { return n.Comp == "slider" })
	checkbox := findNode(root, func(n *Node) bool { return n.Comp == "checkbox" })
	if slider == nil || checkbox == nil {
		t.Fatal("slider/checkbox nodes missing")
	}
	if slider.Attr["data-min"] != "0" || slider.Attr["data-max"] != "3" {
		t.Errorf("slider range = %q..%q, want 0..3", slider.Attr["data-min"], slider.Attr["data-max"])
	}
	sh := renderNode(slider)
	if !strings.Contains(sh, " disabled") || !strings.Contains(sh, `max="3"`) {
		t.Errorf("slider HTML lost disabled/range: %s", sh)
	}
	ch := renderNode(checkbox)
	if !strings.Contains(ch, " disabled") || !strings.Contains(ch, "ant-checkbox-native") {
		t.Errorf("checkbox HTML lost disabled/input hiding: %s", ch)
	}
}

func TestDynamicItemHeaderRendersLiveText(t *testing.T) {
	n := &Node{Comp: "item", Dyn: true, TextJS: `"count "+(S.s_n)`, Attr: map[string]string{}}
	got := renderNode(n)
	if !strings.Contains(got, `class="hd"`) || !strings.Contains(got, `data-text=`) {
		t.Fatalf("dynamic item header dropped: %s", got)
	}
}

func TestV1StyleAlignPositionDirectionNoShrink(t *testing.T) {
	root, _ := compileView(t, `
func Demo() {
	ui.Row().Style(s.Of(s.Align(s.Center), s.Position(s.Absolute), s.NoShrink(true), s.Direction(s.Vertical)))
}`)
	row := findNode(root, func(n *Node) bool { return n.Comp == "row" })
	if row == nil {
		t.Fatal("row missing")
	}
	for k, want := range map[string]string{
		"align-items": "center", "position": "absolute", "flex-shrink": "0", "flex-direction": "column",
	} {
		if row.Attr[k] != want {
			t.Errorf("style %s = %q, want %q (attrs=%v)", k, row.Attr[k], want, row.Attr)
		}
	}
}

func TestIntegerDivisionAndStringLenUseGoSemantics(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "view.go", `package v
func Demo() {
	n := ui.NewSignal(5)
	name := ui.NewSignal("中")
	if *n / 2 > 2 { ui.Text("big") }
	if len(*name) > 2 { ui.Text("long") }
}`, 0)
	if err != nil {
		t.Fatal(err)
	}
	// Attach just the operand types the compiler consults.
	info := &types.Info{Types: map[ast.Expr]types.TypeAndValue{}}
	var stars []*ast.StarExpr
	ast.Inspect(f, func(n ast.Node) bool {
		if s, ok := n.(*ast.StarExpr); ok {
			stars = append(stars, s)
		}
		return true
	})
	if len(stars) != 2 {
		t.Fatalf("star expressions = %d, want 2", len(stars))
	}
	info.Types[stars[0]] = types.TypeAndValue{Type: types.Typ[types.Int]}
	info.Types[stars[1]] = types.TypeAndValue{Type: types.Typ[types.String]}
	ast.Inspect(f, func(n ast.Node) bool {
		if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.INT {
			info.Types[lit] = types.TypeAndValue{Type: types.Typ[types.Int]}
		}
		return true
	})
	fd := f.Decls[0].(*ast.FuncDecl)
	a := &analyzer{uiPath: "github.com/egoist/mygo/ui"}
	w := &walker{a: a, fset: fset, visiting: map[string]bool{}}
	sc := &scope{vars: map[string]*Node{}, a: a, pkg: &packages.Package{TypesInfo: info}, state: newCompState(), cellAlias: map[string]string{}}
	root := &Node{Kind: "page", Comp: "page"}
	w.stmts(fd.Body.List, root, sc)
	var conds []string
	var walk func(*Node)
	walk = func(n *Node) {
		if n.Cond != "" {
			conds = append(conds, n.Cond)
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(root)
	if len(conds) != 2 {
		t.Fatalf("compiled conditions = %v, want 2", conds)
	}
	if !strings.Contains(conds[0], "Math.trunc(") {
		t.Errorf("integer division compiled as JS float division: %s", conds[0])
	}
	if !strings.Contains(conds[1], "TextEncoder().encode(") {
		t.Errorf("len(string) compiled as UTF-16 .length: %s", conds[1])
	}
}
