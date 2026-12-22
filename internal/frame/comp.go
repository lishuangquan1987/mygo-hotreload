package frame

// comp.go: component registry — how each ui/ant element becomes HTML.
//
// The *native* layer (mygo ui) is universal: any mygo project previews.
// Library packs (ant here) extend the table; unknown components render as
// labeled placeholders so the wireframe never silently drops content.

import (
	"fmt"
	"go/ast"
	"go/types"
	"strconv"
	"strings"
)

// buildComponent fills a node from a component call's arguments.
// n.Comp is already set; n.Attr/Classes/Text/Children are filled here.
func buildComponent(n *Node, args []ast.Expr, sc *scope, w *walker) {
	// children func args are handled generically: any trailing func() arg
	defer func() {}()

	// Two generations share one mapping: v0 calls lead with *ui.Context,
	// v1 calls don't. Strip a leading context argument so every table below
	// sees the same layout (label first, options after).
	if len(args) > 0 && w.isContextArg(args[0], sc) {
		args = args[1:]
	}

	if strings.HasPrefix(n.Tag, "ant.") {
		applyAnt(n, n.Tag, args, sc, w)
		if n.Comp == "generic" {
			signatureRender(n, args, sc, w)
		}
		return
	}

	switch n.Comp {
	case "row", "col", "box", "scroll", "grid", "space":
		// containers: attrs come from builder methods
	case "text":
		if strings.HasSuffix(n.Tag, ".Textf") && len(args) >= 1 {
			setTextf(n, args, sc, w)
		} else if len(args) >= 1 {
			setText(n, args[0], sc, w)
		}
	case "title":
		if len(args) >= 1 {
			setText(n, args[0], sc, w)
		}
		level := 3
		if len(args) >= 1 {
			level = intFromArgs(args[1:], sc, w)
		}
		n.Classes = append(n.Classes, fmt.Sprintf("ant-title-%d", level))
		n.Comp = "title"
	case "paragraph":
		n.Comp = "paragraph"
		if len(args) >= 1 {
			setText(n, args[0], sc, w)
		}
	case "button":
		if len(args) >= 1 {
			setText(n, args[0], sc, w)
		}
		n.Comp = "button"
	case "input":
		n.Comp = "input"
		// Native TextInput binds its cell: v0 passes the *string (a name or
		// &a.name), v1 passes the Signal (a.name / name). Either way the
		// page writes typed text straight into that cell.
		if len(args) >= 1 {
			if js, ok := w.bindTarget(args[0], sc); ok {
				n.Bind = js
			}
		}
	case "tag":
		if len(args) >= 1 {
			setText(n, args[0], sc, w)
		}
		n.Comp = "tag"
	case "checkbox":
		if label, ok := firstStringArg(args, sc, w); ok {
			setText(n, label, sc, w)
		}
		if len(args) >= 1 {
			if js, ok := w.bindTarget(args[0], sc); ok {
				n.Bind = js
			}
		}
		n.Comp = "checkbox"
	case "switch":
		if len(args) >= 1 {
			if js, ok := w.bindTarget(args[0], sc); ok {
				n.Bind = js
			}
		}
		if label, ok := firstStringArg(args, sc, w); ok {
			setText(n, label, sc, w)
		}
		n.Comp = "switch"
	case "slider":
		if len(args) >= 1 {
			if js, ok := w.bindTarget(args[0], sc); ok {
				n.Bind = js
			}
		}
		if len(args) >= 3 {
			if v, ok := evalExpr(args[1], sc, w); ok {
				n.Attr["data-min"] = v
			}
			if v, ok := evalExpr(args[2], sc, w); ok {
				n.Attr["data-max"] = v
			}
		}
		n.Comp = "slider"
	case "progress":
		if len(args) >= 1 {
			if v, ok := evalExpr(args[0], sc, w); ok {
				n.Attr["data-value"] = v
			}
		}
		n.Comp = "progress"
	case "alert":
		if len(args) >= 1 {
			setText(n, args[0], sc, w)
		}
		n.Comp = "alert"
	case "avatar":
		if len(args) >= 1 {
			setText(n, args[0], sc, w)
		}
		n.Comp = "avatar"
	case "divider":
		n.Comp = "divider"
	case "hr":
		n.Comp = "divider"
	case "img":
		n.Comp = "img"
	case "message":
		if len(args) >= 1 {
			setText(n, args[0], sc, w)
		}
		n.Comp = "message"
	case "statistic":
		if len(args) >= 1 {
			setText(n, args[0], sc, w)
		}
		n.Comp = "statistic"
	case "sidebaritem":
		if len(args) >= 1 {
			setText(n, args[0], sc, w)
		}
		n.Comp = "sidebaritem"
	case "card":
		if len(args) >= 1 {
			setText(n, args[0], sc, w)
		}
		n.Comp = "card"
	}
	if n.Comp == "generic" {
		signatureRender(n, args, sc, w)
	}

}

// applyAnt implements the ant extension pack: component arg mapping + options.
func applyAnt(n *Node, tag string, args []ast.Expr, sc *scope, w *walker) {
	name := strings.TrimPrefix(tag, "ant.")
	switch name {
	case "Button":
		n.Comp = "button"
		if len(args) >= 1 {
			setText(n, args[0], sc, w)
		}
	case "Paragraph":
		n.Comp = "paragraph"
		if len(args) >= 1 {
			setText(n, args[0], sc, w)
		}
	case "TextInput":
		n.Comp = "input"
		// The second argument is the binding: a ui.Local cell (*string). The
		// page writes typed text straight into that cell, so a view that
		// renders the cell elsewhere updates as the user types.
		if len(args) >= 1 {
			if js, ok := w.bindTarget(args[0], sc); ok {
				n.Bind = js
			}
		}
	case "Tag":
		n.Comp = "tag"
	case "Title":
		n.Comp = "title"
		if len(args) >= 1 {
			setText(n, args[0], sc, w)
		}
		if len(args) >= 1 {
			level := intFromArgs(args[1:], sc, w)
			n.Classes = append(n.Classes, fmt.Sprintf("ant-title-%d", level))
		}
	case "Checkbox":
		n.Comp = "checkbox"
		// v1: Checkbox(checked *ui.Signal[bool], label string, opts...) —
		// the label is the first STRING argument; the checked signal is
		// behaviour, not text.
		if label, ok := firstStringArg(args, sc, w); ok {
			setText(n, label, sc, w)
		}
		if len(args) >= 1 {
			if js, ok := w.bindTarget(args[0], sc); ok {
				n.Bind = js
			}
		}
	case "Switch":
		n.Comp = "switch"
		if len(args) >= 1 {
			if js, ok := w.bindTarget(args[0], sc); ok {
				n.Bind = js
			}
		}
	case "Slider":
		n.Comp = "slider"
		if len(args) >= 1 {
			if js, ok := w.bindTarget(args[0], sc); ok {
				n.Bind = js
			}
		}
	case "Progress":
		n.Comp = "progress"
		if len(args) >= 1 {
			if v, ok := evalExpr(args[0], sc, w); ok {
				n.Attr["data-value"] = v
			}
		}
	case "Alert":
		n.Comp = "alert"
		if len(args) >= 1 {
			setText(n, args[0], sc, w)
		}
	case "Avatar":
		n.Comp = "avatar"
		if len(args) >= 1 {
			setText(n, args[0], sc, w)
		}
	case "Divider":
		n.Comp = "divider"
	case "Message":
		n.Comp = "message"
		if len(args) >= 1 {
			setText(n, args[0], sc, w)
		}
	case "Statistic":
		n.Comp = "statistic"
		if len(args) >= 1 {
			setText(n, args[0], sc, w)
		}
	case "SidebarItem":
		n.Comp = "sidebaritem"
		// v1: SidebarItem(id, label string, opts...) — the label is the
		// LAST string argument (the id precedes it and stays invisible).
		if label, ok := lastStringArg(args, sc, w); ok {
			setText(n, label, sc, w)
		}
	case "Icon":
		n.Comp = "icon"
	case "Space":
		n.Comp = "space"
	case "Card":
		if len(args) >= 1 {
			setText(n, args[0], sc, w)
		}
		// The body is the first plain func literal among the arguments; its
		// position varies with how many options precede it (CardExtra and
		// CardActions take funcs too, but they are option calls, not literals).
		for _, a := range args[1:] {
			if fn, ok := a.(*ast.FuncLit); ok {
				w.walkBlock(fn.Body, n, sc)
				break
			}
		}
		n.Comp = "card"
	case "Badge":
		// v1: Badge(count, fn, opts...) — the body is the first func literal
		// among the arguments (the count is a number, not a literal body).
		for _, a := range args {
			if fn, ok := a.(*ast.FuncLit); ok {
				w.walkBlock(fn.Body, n, sc)
				break
			}
		}
		n.Comp = "badge"
	case "Tooltip":
		// v1: Tooltip(text, anchor fn, opts...) — text is the label, the
		// first func literal is the anchor body.
		if len(args) >= 1 {
			setText(n, args[0], sc, w)
		}
		for _, a := range args[1:] {
			if fn, ok := a.(*ast.FuncLit); ok {
				w.walkBlock(fn.Body, n, sc)
				break
			}
		}
		n.Attr["title"] = "…" // anchor text is dynamic; kept honest
		n.Comp = "tooltip"
	case "FormItem":
		// v1: FormItem(label, fn, opts...) — label first, first func literal
		// is the form body.
		if len(args) >= 1 {
			setText(n, args[0], sc, w)
		}
		for _, a := range args[1:] {
			if fn, ok := a.(*ast.FuncLit); ok {
				w.walkBlock(fn.Body, n, sc)
				break
			}
		}
		n.Comp = "formitem"
	case "List":
		// v1: List(items, keyFn, rowFn, opts...) — the row renderer is the
		// LAST func literal (the key function precedes it and is behaviour).
		var last *ast.FuncLit
		for _, a := range args {
			if fn, ok := a.(*ast.FuncLit); ok {
				last = fn
			}
		}
		if last != nil {
			w.walkBlock(last.Body, n, sc)
		}
	case "Table":
		n.Comp = "table"
	case "Tabs":
		n.Comp = "tabs"
		walkStructItems(n, args, sc, w)
	case "Steps":
		n.Comp = "steps"
		walkStructItems(n, args, sc, w)
	case "Timeline":
		n.Comp = "timeline"
		walkStructItems(n, args, sc, w)
	case "Collapse":
		n.Comp = "collapse"
		walkStructItems(n, args, sc, w)
	}
	// trailing options: ant.Primary(), ant.Danger(), ant.Size(…), …
	for _, a := range args {
		call, ok := a.(*ast.CallExpr)
		if !ok {
			continue
		}
		sel, ok2 := call.Fun.(*ast.SelectorExpr)
		if !ok2 {
			continue
		}
		if sel.Sel.Name == "OnClick" || sel.Sel.Name == "OnChange" {
			// The handler is behaviour the page can run: compile its body so
			// clicking the control moves the same state the Go code would
			// (same helper the v1 builder-method form uses).
			w.compileHandlers(n, sel.Sel.Name, call.Args, sc)
			continue
		}
		applyOption(n, call, sc, w)
	}
}

// isContextArg reports whether the expression is a *ui.Context value — the
// leading argument every v0 component call carries and v1 calls never do.
// With type info the check is exact; without it (parse-only tests) the view's
// own parameter name decides.
func (w *walker) isContextArg(e ast.Expr, sc *scope) bool {
	if sc == nil {
		return false
	}
	id, ok := e.(*ast.Ident)
	if !ok {
		return false
	}
	if sc.pkg != nil && sc.pkg.TypesInfo != nil {
		tv, ok := sc.pkg.TypesInfo.Types[e]
		if !ok || tv.Type == nil {
			return false
		}
		pt, ok := tv.Type.(*types.Pointer)
		if !ok {
			return false
		}
		named, ok := pt.Elem().(*types.Named)
		if !ok || named.Obj() == nil || named.Obj().Pkg() == nil {
			return false
		}
		return named.Obj().Pkg().Path() == w.a.uiPath && named.Obj().Name() == "Context"
	}
	// Parse-only: match the enclosing view's context parameter name.
	return sc.ctxVar != "" && id.Name == sc.ctxVar
}

// signatureRender renders a component the signature says, not the table:
// string params become labels/text, func params become subtrees, pointers and
// slices become labeled attributes. This is what gives every one of the 134
// components a real rendering without hand-writing 134 cases.
func signatureRender(n *Node, args []ast.Expr, sc *scope, w *walker) {
	if sc.pkg == nil || sc.pkg.TypesInfo == nil {
		return
	}
	var texts []string
	var labels []string
	for i, a := range args {
		_ = i // args are normalized: no leading *ui.Context in either generation
		if fl, ok := a.(*ast.FuncLit); ok {
			w.walkBlock(fl.Body, n, sc)
			continue
		}
		if v, ok2 := evalExpr(a, sc, w); ok2 {
			texts = append(texts, v)
			continue
		}
		// Not a static string: if the page runtime can evaluate it over the
		// declared state (a signal read, a Sprintf over cells), compile it so
		// the text tracks the state instead of freezing as a placeholder.
		if n.Text == "" {
			if js, ok3 := w.expr(a, sc); ok3 {
				n.TextJS = js
				n.Dyn = true
				n.Text = "«" + w.exprText(a) + "»"
				continue
			}
		}
		if id, ok2 := a.(*ast.Ident); ok2 {
			labels = append(labels, id.Name)
		}
	}
	if n.Text == "" && len(texts) > 0 {
		n.Text = texts[0]
	}
	if len(texts) > 1 {
		for i, extra := range texts[1:] {
			n.Attr[fmt.Sprintf("data-t%d", i)] = extra
		}
	}
	for _, l := range labels {
		n.Attr["data-arg"] = l
	}
	if n.Text == "" && len(labels) > 0 {
		n.Text = "«" + labels[0] + "»"
		n.Dyn = true
	}
}

// walkStructItems renders components that take a slice of item structs —
// ant.Collapse(c, []ant.CollapseItem{{Header: "…", Content: func(){…}}}),
// Steps, Tabs, Timeline. Each struct literal becomes one child node: a string
// field becomes its text (Header/Title/Label/Description), a func field
// becomes its subtree (Content/Children/Body). This is the shape the whole
// ant "list of items" family shares, so one walker covers them all.
func walkStructItems(n *Node, args []ast.Expr, sc *scope, w *walker) {
	for _, a := range args {
		lit, ok := itemSlice(a, sc)
		if !ok {
			continue
		}
		for _, el := range lit.Elts {
			// ant.Step("填写信息"): the item is a constructor call whose
			// string argument is the label.
			if call, ok := el.(*ast.CallExpr); ok {
				if len(call.Args) >= 1 {
					if v, okv := evalExpr(call.Args[0], sc, w); okv {
						n.Children = append(n.Children, &Node{Kind: "container", Comp: "item", Tag: n.Tag + "[]",
							Attr: map[string]string{}, Text: v})
						continue
					}
				}
				continue
			}
			item, ok := el.(*ast.CompositeLit)
			if !ok {
				continue
			}
			child := &Node{Kind: "container", Comp: "item", Tag: n.Tag + "[]", Attr: map[string]string{}}
			for _, f := range item.Elts {
				kv, ok := f.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				key, _ := kv.Key.(*ast.Ident)
				if key == nil {
					continue
				}
				switch key.Name {
				case "Header", "Title", "Label", "Description", "SubTitle":
					if v, ok := evalExpr(kv.Value, sc, w); ok {
						if child.Text == "" {
							child.Text = v
						} else {
							child.Attr["data-"+strings.ToLower(key.Name)] = v
						}
					} else if js, ok := w.expr(kv.Value, sc); ok {
						child.TextJS = js
						child.Dyn = true
					}
				case "Content", "Children", "Body":
					if fn, ok := kv.Value.(*ast.FuncLit); ok {
						w.walkBlock(fn.Body, child, sc)
					}
				}
			}
			n.Children = append(n.Children, child)
		}
	}
}

// itemSlice resolves the slice-of-items argument: a composite literal, or an
// identifier bound to one earlier in the same function (items := []ant.X{…}).
func itemSlice(a ast.Expr, sc *scope) (*ast.CompositeLit, bool) {
	switch x := a.(type) {
	case *ast.CompositeLit:
		return x, true
	case *ast.Ident:
		if def, ok := sc.vars[x.Name]; ok && def.lit != nil {
			return def.lit, true
		}
	}
	return nil, false
}

// applyOption maps an option constructor onto the node.
func setDisabled(n *Node, on bool) {
	if on {
		n.Attr["disabled"] = ""
		for _, c := range n.Classes {
			if c == "is-disabled" {
				return
			}
		}
		n.Classes = append(n.Classes, "is-disabled")
		return
	}
	delete(n.Attr, "disabled")
	out := n.Classes[:0]
	for _, c := range n.Classes {
		if c != "is-disabled" {
			out = append(out, c)
		}
	}
	n.Classes = out
}

func applyOption(n *Node, call *ast.CallExpr, sc *scope, w *walker) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return
	}
	name := sel.Sel.Name
	arg := func(i int) (string, bool) {
		if i < len(call.Args) {
			return evalExpr(call.Args[i], sc, w)
		}
		return "", false
	}
	ident := func(i int) string {
		if i < len(call.Args) {
			if id, ok := call.Args[i].(*ast.Ident); ok {
				return id.Name
			}
		}
		return ""
	}
	switch {
	case name == "Primary" || strings.HasPrefix(name, "TagPrimary"):
		n.Classes = append(n.Classes, "is-primary")
	case name == "Danger" || strings.HasPrefix(name, "TagDanger"):
		n.Classes = append(n.Classes, "is-danger")
	case name == "Success" || strings.HasPrefix(name, "TagSuccess"):
		n.Classes = append(n.Classes, "is-success")
	case name == "Warning" || strings.HasPrefix(name, "TagWarning"):
		n.Classes = append(n.Classes, "is-warning")
	case name == "Dashed":
		n.Classes = append(n.Classes, "is-dashed")
	case name == "Link":
		n.Classes = append(n.Classes, "is-link")
	case name == "Ghost":
		n.Classes = append(n.Classes, "is-ghost")
	case name == "Light":
		n.Classes = append(n.Classes, "is-light")
	case name == "Block":
		n.Classes = append(n.Classes, "is-block")
	case name == "Disabled":
		if v, ok := arg(0); ok {
			setDisabled(n, v != "false")
		}
	case name == "ReadOnly":
		n.Attr["readonly"] = ""
	case name == "Required" || name == "FormItemRequired":
		n.Classes = append(n.Classes, "is-required")
	case name == "Loading":
		n.Classes = append(n.Classes, "is-loading")
	case name == "Size":
		switch {
		case strings.Contains(ident(0), "Small"):
			n.Classes = append(n.Classes, "is-sm")
		case strings.Contains(ident(0), "Large"):
			n.Classes = append(n.Classes, "is-lg")
		}
	case name == "Placeholder":
		if v, ok := arg(0); ok {
			n.Attr["placeholder"] = v
		}
	case name == "NumberRange":
		if v, ok := arg(0); ok {
			n.Attr["data-min"] = v
		}
		if v, ok := arg(1); ok {
			n.Attr["data-max"] = v
		}
	case name == "NumberStep":
		if v, ok := arg(0); ok {
			n.Attr["data-step"] = v
		}
	case name == "Button" || name == "ButtonText": // ButtonText(text)
		if v, ok := arg(0); ok && n.Text == "" {
			n.Text = v
		}
	case name == "TextSecondary":
		n.Classes = append(n.Classes, "t-secondary")
	case name == "TextTertiary":
		n.Classes = append(n.Classes, "t-tertiary")
	case name == "TextDanger":
		n.Classes = append(n.Classes, "t-danger")
	case name == "AllowClear", name == "Multiline", name == "Password",
		name == "AutoFocus", name == "ShowCount":
		// behavior flags: recorded, not styled
	}
}

// firstStringArg returns the first argument that evaluates to a plain string
// literal — the label position in v1 calls where a state argument (a checked
// signal, a count) precedes it.
func firstStringArg(args []ast.Expr, sc *scope, w *walker) (ast.Expr, bool) {
	for _, a := range args {
		if v, ok := evalExpr(a, sc, w); ok {
			if _, err := strconv.Unquote(strconv.Quote(v)); err == nil && !looksNumeric(v) {
				return a, true
			}
		}
	}
	return nil, false
}

// lastStringArg returns the last argument that evaluates to a plain string
// literal — the label position when an invisible id precedes it
// (SidebarItem(id, label)).
func lastStringArg(args []ast.Expr, sc *scope, w *walker) (ast.Expr, bool) {
	var found ast.Expr
	for _, a := range args {
		if v, ok := evalExpr(a, sc, w); ok {
			if _, err := strconv.Unquote(strconv.Quote(v)); err == nil && !looksNumeric(v) {
				found = a
			}
		}
	}
	return found, found != nil
}

// looksNumeric reports whether v is a plain number (a count or an id), which
// never reads as a label.
func looksNumeric(v string) bool {
	_, err := strconv.ParseFloat(v, 64)
	return err == nil
}

// setText sets literal text when it can, or an honest placeholder when it
// cannot (runtime values are never invented).
func setText(n *Node, e ast.Expr, sc *scope, w *walker) {
	if v, ok := evalExpr(e, sc, w); ok {
		n.Text = v
		n.Dyn = false
		return
	}
	// Dynamic text: when the expression is one the page runtime can evaluate
	// over the declared state (*count, fmt.Sprintf("%d", *n), name + "!"),
	// compile it so the text tracks the state instead of freezing.
	if js, ok := w.expr(e, sc); ok {
		n.TextJS = js
		n.Dyn = true
		n.Text = "«" + w.exprText(e) + "»" // static fallback before the runtime runs
		return
	}
	n.Text = "«" + w.exprText(e) + "»"
	n.Dyn = true
}

// setTextf handles ui.Textf(format, args...). Treating it as an ordinary
// component picked the first dynamic argument as the whole text and discarded
// the format string ("page %d" rendered as just "0").
func setTextf(n *Node, args []ast.Expr, sc *scope, w *walker) {
	n.Dyn = true
	if js, ok := w.sprintf(args, sc); ok {
		n.TextJS = js
		n.Text = "«Textf(" + w.exprText(args[0]) + ")»"
		return
	}
	n.Text = "«Textf(" + w.exprText(args[0]) + ")»"
}

func intFromArgs(args []ast.Expr, sc *scope, w *walker) int {
	for _, a := range args {
		if v, ok := evalExpr(a, sc, w); ok && v != "" {
			n := 0
			for _, c := range v {
				if c < '0' || c > '9' {
					return 3
				}
				n = n*10 + int(c-'0')
			}
			if n > 0 && n < 7 {
				return n
			}
			return 3
		}
	}
	return 3
}
