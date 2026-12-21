package frame

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

func TestStateInitializersAreJSONValues(t *testing.T) {
	root, st := compileView(t, `
func Demo() {
	a := ui.NewSignal(1 + 2)
	b := ui.NewSignal(false)
	c := ui.NewSignal(-1)
	ui.Text("x")
	_ = a; _ = b; _ = c
}`)
	for name, want := range map[string]string{"a": "3", "b": "false", "c": "-1"} {
		if c := st.cellFor(name); c == nil || c.init != want {
			t.Fatalf("%s cell = %+v, want JSON value %s", name, c, want)
		}
	}
	var cells []map[string]any
	if err := json.Unmarshal([]byte(stateJSON(root)), &cells); err != nil {
		t.Fatalf("data-state is not JSON: %v\n%s", err, stateJSON(root))
	}
	if len(cells) != 3 {
		t.Fatalf("data-state has %d cells, want 3", len(cells))
	}
}

func TestShowOtherwiseAndOnChange(t *testing.T) {
	root, st := compileView(t, `
func Demo() {
	on := ui.NewSignal(false)
	ui.Show(on, func() { ui.Text("yes") }, func() { ui.Text("no") })
	ui.TextInput(on).OnChange(func(v bool) { on.Set(v) })
}`)
	cond := findNode(root, func(n *Node) bool { return n.Kind == "cond" })
	if cond == nil || len(cond.Children) != 2 || cond.Children[1].Label != "else" {
		t.Fatalf("Show otherwise branch missing: %+v", cond)
	}
	input := findNode(root, func(n *Node) bool { return n.Comp == "input" })
	if input == nil || input.OnChange == "" {
		t.Fatal("OnChange handler was not recorded")
	}
	if input.OnChange != "S.s_on = __event;" {
		t.Fatalf("OnChange = %q, want argument mapped to __event", input.OnChange)
	}
	if !strings.Contains(renderNode(input), `data-change="S.s_on = __event;"`) {
		t.Fatal("OnChange did not render as data-change")
	}
	_ = st
}

func TestV1StyleConstructors(t *testing.T) {
	w := &walker{a: &analyzer{}}
	cases := []struct {
		method string
		arg    string
		prop   string
		want   string
	}{
		{"Background", `s.Hex("#ffffff")`, "background", "#ffffff"},
		{"Width", `s.Percent(50)`, "width", "50%"},
		{"Padding", `s.Pad(8, 12)`, "padding", "8px 12px"},
		{"Top", `s.Offset(-6)`, "top", "-6px"},
	}
	for _, c := range cases {
		call, err := parser.ParseExpr(`s.` + c.method + `(` + c.arg + `)`)
		if err != nil {
			t.Fatal(err)
		}
		cc := call.(*ast.CallExpr)
		got, ok := styleCSS(c.method, cc.Args, nil, w)
		if !ok || got[c.prop] != c.want {
			t.Errorf("%s(%s) = %#v ok=%v, want %s=%s", c.method, c.arg, got, ok, c.prop, c.want)
		}
	}
}

func TestTextfKeepsFormatString(t *testing.T) {
	root, _ := compileView(t, `
func Demo() {
	n := ui.NewSignal(0)
	ui.Textf("page %d", n)
}`)
	text := findNode(root, func(n *Node) bool { return n.TextJS != "" })
	if text == nil || !strings.Contains(text.TextJS, `"page "`) || !strings.Contains(text.TextJS, "S.s_n") {
		t.Fatalf("Textf TextJS = %+v", text)
	}
}

func TestHelperLocalSignalsKeepTheirIdentity(t *testing.T) {
	st := newCompState()
	w := &walker{a: &analyzer{}}
	sc1 := &scope{a: w.a, state: st, cellScope: w.nextCellScope(), cellAlias: map[string]string{}}
	sc2 := &scope{a: w.a, state: st, cellScope: w.nextCellScope(), cellAlias: map[string]string{}}
	c1 := sc1.declareScopedCell("n", "n", token.Pos(10), "0")
	c2 := sc2.declareScopedCell("n", "n", token.Pos(10), "100")
	if c1 == c2 || c1.name == c2.name {
		t.Fatalf("two helper invocations share a cell: %+v / %+v", c1, c2)
	}
}

func TestCheckboxRendersLiveInput(t *testing.T) {
	root, _ := compileView(t, `
func Demo() {
	on := ui.NewSignal(false)
	ui.Checkbox(on, "agree").OnChange(func(bool) { on.Set(true) })
}`)
	n := findNode(root, func(n *Node) bool { return n.Comp == "checkbox" })
	if n == nil || n.Bind == "" || n.OnChange == "" {
		t.Fatalf("checkbox = %+v, want live bind and change handler", n)
	}
	out := renderNode(n)
	for _, want := range []string{`type="checkbox"`, `data-bind="S.s_on"`, `data-change=`} {
		if !strings.Contains(out, want) {
			t.Fatalf("checkbox HTML missing %q: %s", want, out)
		}
	}
	if !strings.Contains(runtimeJS, "new Function('S','__event'") {
		t.Fatal("compileEvent did not bind the handler argument")
	}
}

func TestStaticSprintfEscapedPercentAndStyles(t *testing.T) {
	w := &walker{a: &analyzer{}}
	e, err := parser.ParseExpr(`fmt.Sprintf("100%% of %d", 50)`)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := evalExpr(e, nil, w); !ok || got != "100% of 50" {
		t.Fatalf("Sprintf = %q ok=%v", got, ok)
	}
	for _, c := range []struct{ method, arg, prop, want string }{
		{"Background", `s.RGB(255, 0, 0)`, "background", "#ff0000"},
		{"Background", `s.RGB(0x16, 0x77, 0xff)`, "background", "#1677ff"},
		{"Background", `s.RGBA(255, 0, 0, 0.5)`, "background", "rgba(255,0,0,0.5)"},
		{"Radius", `s.Round(4)`, "border-radius", "4px"},
	} {
		call, err := parser.ParseExpr(`s.` + c.method + `(` + c.arg + `)`)
		if err != nil {
			t.Fatal(err)
		}
		got, ok := styleCSS(c.method, call.(*ast.CallExpr).Args, nil, w)
		if !ok || got[c.prop] != c.want {
			t.Errorf("%s(%s) = %#v ok=%v, want %s=%s", c.method, c.arg, got, ok, c.prop, c.want)
		}
	}
}

func TestBlockShadowKeepsOuterSignalCell(t *testing.T) {
	root, st := compileView(t, `
func Demo() {
	n := ui.NewSignal(0)
	if true {
		n := ui.NewSignal(100)
		ui.Textf("inner %d", n)
	}
	ui.Textf("outer %d", n)
}`)
	if len(st.cells) != 2 {
		t.Fatalf("cells = %d, want outer and inner: %+v", len(st.cells), st.cells)
	}
	findText := func(want string) *Node {
		return findNode(root, func(n *Node) bool { return strings.Contains(n.TextJS, want) })
	}
	outer := findText("outer ")
	inner := findText("inner ")
	if outer == nil || inner == nil {
		t.Fatalf("missing text nodes: outer=%v inner=%v", outer, inner)
	}
	outerCell, innerCell := "", ""
	for _, c := range st.cells {
		if c.init == "0" {
			outerCell = c.name
		} else if c.init == "100" {
			innerCell = c.name
		}
	}
	if outerCell == "" || innerCell == "" || !strings.Contains(outer.TextJS, outerCell) ||
		!strings.Contains(inner.TextJS, innerCell) {
		t.Fatalf("outer text bound to shadow cell: outer=%q inner=%q", outer.TextJS, inner.TextJS)
	}
}
