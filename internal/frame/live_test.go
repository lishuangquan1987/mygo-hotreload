package frame

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

// compileView parses a view function body and returns the page root plus the
// compiled state, without needing a type-checked package.
func compileView(t *testing.T, src string) (*Node, *compState) {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "view.go", "package v\n"+src, 0)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	fd := f.Decls[0].(*ast.FuncDecl)
	w := &walker{a: &analyzer{}, fset: fset, visiting: map[string]bool{}}
	sc := &scope{vars: map[string]*Node{}, a: w.a, state: newCompState(), ctxVar: "c"}
	root := &Node{Kind: "page", Comp: "page"}
	w.stmts(fd.Body.List, root, sc)
	root.Live = sc.state
	return root, sc.state
}

func findNode(n *Node, pred func(*Node) bool) *Node {
	if pred(n) {
		return n
	}
	for _, c := range n.Children {
		if r := findNode(c, pred); r != nil {
			return r
		}
	}
	return nil
}

// The view the whole feature exists for: a button wired to a state cell, and
// a guard that reads it. Everything must compile to JS over the state object.
func TestLiveButtonGuard(t *testing.T) {
	root, st := compileView(t, `
func Basic(c *ui.Context) {
	row := ui.Row(c)
	saved := ui.Local(row, "k", func() bool { return false })
	row.Children(func() {
		ant.Button(c, "保存", ant.OnClick(func() { *saved = true }))
		if *saved {
			ui.Text(c, "已保存")
		}
	})
}`)
	if c := st.cellFor("saved"); c == nil || c.init != "false" || c.typ != "bool" {
		t.Fatalf("cell not declared: %+v", st.cells)
	}
	btn := findNode(root, func(n *Node) bool { return n.Comp == "button" })
	if btn == nil || btn.OnClick != "S.s_saved = true;" {
		t.Fatalf("OnClick = %q, want S.s_saved = true;", btn.OnClick)
	}
	cond := findNode(root, func(n *Node) bool { return n.Kind == "cond" })
	if cond == nil || cond.Cond != "S.s_saved" {
		t.Fatalf("Cond = %q, want S.s_saved", cond.Cond)
	}
}

// Counter handlers and bound text follow the state, including fmt.Sprintf.
func TestLiveCounterAndSprintf(t *testing.T) {
	root, st := compileView(t, `
func Demo(c *ui.Context) {
	col := ui.Column(c)
	n := ui.Local(col, "n", func() int { return 0 })
	col.Children(func() {
		ant.Button(c, "刷新", ant.OnClick(func() { *n++ }))
		ui.Text(c, fmt.Sprintf("已刷新 %d 次", *n))
	})
}`)
	btn := findNode(root, func(n *Node) bool { return n.Comp == "button" })
	if btn.OnClick != "S.s_n++;" {
		t.Fatalf("OnClick = %q", btn.OnClick)
	}
	txt := findNode(root, func(n *Node) bool { return n.TextJS != "" })
	if txt == nil || !strings.Contains(txt.TextJS, "S.s_n") || strings.Contains(txt.TextJS, "`") {
		t.Fatalf("TextJS = %q, want S.s_n inside, no backticks", txt.TextJS)
	}
	_ = st
}

// A handler mixing understood and not-understood statements is compiled in
// part, and the control is marked so nobody trusts the whole effect.
func TestLivePartialHandler(t *testing.T) {
	root, _ := compileView(t, `
func Demo(c *ui.Context) {
	col := ui.Column(c)
	n := ui.Local(col, "n", func() int { return 0 })
	col.Children(func() {
		ant.Button(c, "刷新", ant.OnClick(func() {
			*n++
			ant.Notify(c, "x")
		}))
	})
}`)
	btn := findNode(root, func(n *Node) bool { return n.Comp == "button" })
	if btn.OnClick != "S.s_n++;" || btn.Attr["data-partial"] != "1" {
		t.Fatalf("OnClick=%q partial=%q", btn.OnClick, btn.Attr["data-partial"])
	}
}

// Text inputs bind to their cell; slices bound to a name feed item components.
func TestLiveBindAndItemSlice(t *testing.T) {
	root, _ := compileView(t, `
func Demo(c *ui.Context) {
	col := ui.Column(c)
	name := ui.Local(col, "name", func() string { return "" })
	col.Children(func() {
		ant.TextInput(c, name, ant.Placeholder("姓名"))
		items := []ant.StepItem{{Title: "一", Content: "a"}, {Title: "二", Content: "b"}}
		ant.Steps(c, items)
	})
}`)
	in := findNode(root, func(n *Node) bool { return n.Comp == "input" })
	if in == nil || in.Bind != "S.s_name" {
		t.Fatalf("Bind = %q, want S.s_name", in.Bind)
	}
	steps := findNode(root, func(n *Node) bool { return n.Comp == "steps" })
	if steps == nil || len(steps.Children) != 2 || steps.Children[0].Text != "一" {
		t.Fatalf("steps children = %+v", steps)
	}
}

// Expressions the compiler does not understand are never invented: the text
// stays a labelled placeholder and no JS is attached.
func TestLiveUnknownStaysPlaceholder(t *testing.T) {
	root, _ := compileView(t, `
func Demo(c *ui.Context) {
	ui.Text(c, someOpaqueCall(c))
}`)
	txt := findNode(root, func(n *Node) bool { return n.Comp == "text" })
	if txt == nil || txt.TextJS != "" || !strings.HasPrefix(txt.Text, "«") {
		t.Fatalf("text = %+v, want placeholder", txt)
	}
}
