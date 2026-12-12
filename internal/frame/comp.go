package frame

// comp.go: component registry — how each ui/ant element becomes HTML.
//
// The *native* layer (mygo ui) is universal: any mygo project previews.
// Library packs (ant here) extend the table; unknown components render as
// labeled placeholders so the wireframe never silently drops content.

import (
	"fmt"
	"go/ast"
	"strings"
)

// buildComponent fills a node from a component call's arguments.
// n.Comp is already set; n.Attr/Classes/Text/Children are filled here.
func buildComponent(n *Node, args []ast.Expr, sc *scope, w *walker) {
	// children func args are handled generically: any trailing func() arg
	defer func() {}()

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
		if len(args) >= 2 {
			setText(n, args[1], sc, w)
		}
	case "title":
		if len(args) >= 2 {
			setText(n, args[1], sc, w)
		}
		level := 3
		if len(args) >= 3 {
			level = intFromArgs(args[2:], sc, w)
		}
		n.Classes = append(n.Classes, fmt.Sprintf("ant-title-%d", level))
		n.Comp = "title"
	case "paragraph":
		n.Comp = "paragraph"
		if len(args) >= 2 {
			setText(n, args[1], sc, w)
		}
	case "button":
		if len(args) >= 2 {
			setText(n, args[1], sc, w)
		}
		n.Comp = "button"
	case "input":
		n.Comp = "input"
	case "tag":
		if len(args) >= 2 {
			setText(n, args[1], sc, w)
		}
		n.Comp = "tag"
	case "checkbox":
		if len(args) >= 3 {
			setText(n, args[2], sc, w)
		}
		n.Comp = "checkbox"
	case "switch":
		n.Comp = "switch"
	case "slider":
		n.Comp = "slider"
	case "progress":
		if len(args) >= 2 {
			if v, ok := evalExpr(args[1], sc, w); ok {
				n.Attr["data-value"] = v
			}
		}
		n.Comp = "progress"
	case "alert":
		if len(args) >= 2 {
			setText(n, args[1], sc, w)
		}
		n.Comp = "alert"
	case "avatar":
		if len(args) >= 2 {
			setText(n, args[1], sc, w)
		}
		n.Comp = "avatar"
	case "divider":
		n.Comp = "divider"
	case "hr":
		n.Comp = "divider"
	case "img":
		n.Comp = "img"
	case "message":
		if len(args) >= 2 {
			setText(n, args[1], sc, w)
		}
		n.Comp = "message"
	case "statistic":
		if len(args) >= 2 {
			setText(n, args[1], sc, w)
		}
		n.Comp = "statistic"
	case "sidebaritem":
		if len(args) >= 3 {
			setText(n, args[2], sc, w)
		}
		n.Comp = "sidebaritem"
	case "card":
		if len(args) >= 2 {
			setText(n, args[1], sc, w)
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
		if len(args) >= 2 {
			setText(n, args[1], sc, w)
		}
	case "Paragraph":
		n.Comp = "paragraph"
	case "TextInput":
		n.Comp = "input"
	case "Tag":
		n.Comp = "tag"
	case "Title":
		n.Comp = "title"
		if len(args) >= 2 {
			setText(n, args[1], sc, w)
		}
		if len(args) >= 3 {
			level := intFromArgs(args[2:], sc, w)
			n.Classes = append(n.Classes, fmt.Sprintf("ant-title-%d", level))
		}
	case "Checkbox":
		n.Comp = "checkbox"
		if len(args) >= 3 {
			setText(n, args[2], sc, w)
		}
	case "Switch":
		n.Comp = "switch"
	case "Slider":
		n.Comp = "slider"
	case "Progress":
		n.Comp = "progress"
		if len(args) >= 2 {
			if v, ok := evalExpr(args[1], sc, w); ok {
				n.Attr["data-value"] = v
			}
		}
	case "Alert":
		n.Comp = "alert"
		if len(args) >= 2 {
			setText(n, args[1], sc, w)
		}
	case "Avatar":
		n.Comp = "avatar"
		if len(args) >= 2 {
			setText(n, args[1], sc, w)
		}
	case "Divider":
		n.Comp = "divider"
	case "Message":
		n.Comp = "message"
		if len(args) >= 2 {
			setText(n, args[1], sc, w)
		}
	case "Statistic":
		n.Comp = "statistic"
		if len(args) >= 2 {
			setText(n, args[1], sc, w)
		}
	case "SidebarItem":
		n.Comp = "sidebaritem"
		if len(args) >= 3 {
			setText(n, args[2], sc, w)
		}
	case "Icon":
		n.Comp = "icon"
	case "Space":
		n.Comp = "space"
	case "Card":
		if len(args) >= 3 {
			if fn, ok := args[2].(*ast.FuncLit); ok {
				w.walkBlock(fn.Body, n, sc)
			}
		}
		n.Comp = "card"
	case "Badge":
		if len(args) >= 3 {
			if fn, ok := args[2].(*ast.FuncLit); ok {
				w.walkBlock(fn.Body, n, sc)
			}
		}
		n.Comp = "badge"
	case "Tooltip":
		if len(args) >= 3 {
			if fn, ok := args[2].(*ast.FuncLit); ok {
				w.walkBlock(fn.Body, n, sc)
			}
		}
		n.Attr["title"] = "…" // anchor text is dynamic; kept honest
		n.Comp = "tooltip"
	case "FormItem":
		if len(args) >= 2 {
			setText(n, args[1], sc, w)
		}
		if len(args) >= 3 {
			if fn, ok := args[2].(*ast.FuncLit); ok {
				w.walkBlock(fn.Body, n, sc)
			}
		}
		n.Comp = "formitem"
	case "List":
		n.Comp = "list"
		if len(args) >= 4 {
			if fn, ok := args[3].(*ast.FuncLit); ok {
				w.walkBlock(fn.Body, n, sc)
			}
		}
	case "Table":
		n.Comp = "table"
	case "Tabs":
		n.Comp = "tabs"
	case "Steps":
		n.Comp = "steps"
	}
	// trailing options: ant.Primary(), ant.Danger(), ant.Size(…), …
	for _, a := range args {
		call, ok := a.(*ast.CallExpr)
		if !ok {
			continue
		}
		if sel, ok2 := call.Fun.(*ast.SelectorExpr); ok2 && strings.HasPrefix(sel.Sel.Name, "OnClick") {
			continue // behavior, not looks
		}
		applyOption(n, call, sc, w)
	}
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
		if i == 0 {
			continue // *ui.Context
		}
		if fl, ok := a.(*ast.FuncLit); ok {
			w.walkBlock(fl.Body, n, sc)
			continue
		}
		if v, ok2 := evalExpr(a, sc, w); ok2 {
			texts = append(texts, v)
			continue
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


// applyOption maps an option constructor onto the node.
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
		n.Attr["disabled"] = ""
		n.Classes = append(n.Classes, "is-disabled")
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

// setText sets literal text when it can, or an honest placeholder when it
// cannot (runtime values are never invented).
func setText(n *Node, e ast.Expr, sc *scope, w *walker) {
	if v, ok := evalExpr(e, sc, w); ok {
		n.Text = v
		n.Dyn = false
		return
	}
	n.Text = "«" + w.exprText(e) + "»"
	n.Dyn = true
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
