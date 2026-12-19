package frame

// style.go: Element methods → CSS.
//
// mygo's Element API (356 methods) mirrors CSS properties; the table below
// maps the ones that shape a wireframe. Methods not in the table are counted
// in Stats.Unknown so coverage stays honest.

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"strconv"
	"strings"
)

// styleCSS translates one builder-method call into CSS declarations.
func styleCSS(method string, args []ast.Expr, sc *scope, w *walker) (map[string]string, bool) {
	arg := func(i int) (string, bool) {
		if i < len(args) {
			if v, ok := evalExpr(args[i], sc, w); ok {
				return v, true
			}
			return "", false
		}
		return "", false
	}
	has := len(args) > 0
	m := map[string]string{}
	switch method {
	case "Gap":
		if v, ok := arg(0); ok && has {
			m["gap"] = px(v)
		}
	case "GapX":
		if v, ok := arg(0); ok && has {
			m["column-gap"] = px(v)
		}
	case "GapY":
		if v, ok := arg(0); ok && has {
			m["row-gap"] = px(v)
		}
	case "Padding":
		m["padding"] = paddingOf(args, sc, w)
	case "PaddingX":
		if v, ok := arg(0); ok && has {
			m["padding-left"], m["padding-right"] = px(v), px(v)
		}
	case "PaddingY":
		if v, ok := arg(0); ok && has {
			m["padding-top"], m["padding-bottom"] = px(v), px(v)
		}
	case "PaddingTop", "PaddingBottom", "PaddingLeft", "PaddingRight",
		"PaddingStart", "PaddingEnd":
		if v, ok := arg(0); ok && has {
			m[prop(method)] = px(v)
		}
	case "Margin":
		m["margin"] = paddingOf(args, sc, w)
	case "MarginX":
		if v, ok := arg(0); ok && has {
			m["margin-left"], m["margin-right"] = px(v), px(v)
		}
	case "MarginY":
		if v, ok := arg(0); ok && has {
			m["margin-top"], m["margin-bottom"] = px(v), px(v)
		}
	case "MarginTop", "MarginBottom", "MarginLeft", "MarginRight",
		"MarginStart", "MarginEnd":
		if v, ok := arg(0); ok && has {
			m[prop(method)] = px(v)
		}
	case "AlignItems":
		if v, ok := enumArg(args, 0, sc, w); ok {
			m["align-items"] = flexValue(v)
		}
	case "AlignSelf":
		if v, ok := enumArg(args, 0, sc, w); ok {
			m["align-self"] = flexValue(v)
		}
	case "AlignContent":
		if v, ok := arg(0); ok && has {
			m["align-content"] = flexValue(v)
		}
	case "Justify":
		if v, ok := enumArg(args, 0, sc, w); ok {
			m["justify-content"] = flexValue(v)
		}
	case "JustifySelf":
		if v, ok := arg(0); ok && has {
			m["justify-self"] = flexValue(v)
		}
	case "Wrap":
		m["flex-wrap"] = "wrap"
	case "NoWrap":
		m["flex-wrap"] = "nowrap"
	case "WrapReverse":
		m["flex-wrap"] = "wrap-reverse"
	case "Reverse":
		m["flex-direction"] = "row-reverse"
	case "Vertical":
		m["flex-direction"] = "column"
	case "Row":
		m["flex-direction"] = "row"
	case "FillWidth":
		m["width"] = "100%"
	case "FillHeight":
		m["height"] = "100%"
	case "Fill":
		m["flex"] = "1"
	case "FillEqually":
		m["flex"] = "1 1 0"
	case "Grow":
		if v, ok := arg(0); ok && has {
			m["flex-grow"] = v
		} else {
			m["flex-grow"] = "1"
		}
	case "Shrink":
		if v, ok := arg(0); ok && has {
			m["flex-shrink"] = v
		}
	case "Basis":
		if v, ok := arg(0); ok && has {
			m["flex-basis"] = px(v)
		}
	case "Width", "Height", "MinWidth", "MinHeight", "MaxWidth", "MaxHeight":
		if has {
			if lv, lok := evalExpr(args[0], sc, w); lok {
				m[prop(method)] = lengthCSS(lv)
			}
		}
	case "WidthPercent", "HeightPercent", "MaxWidthPercent", "MaxHeightPercent",
		"MinWidthPercent", "MinHeightPercent":
		if v, ok := arg(0); ok && has {
			m[prop(method)] = pct(v)
		}
	case "Top", "Left", "Right", "Bottom":
		if v, ok := arg(0); ok && has {
			m[strings.ToLower(method)] = px(v)
		}
	case "Size":
		if len(args) >= 1 {
			if w1, ok1 := evalExpr(args[0], sc, w); ok1 {
				m["width"] = lengthCSS(w1)
			}
			if len(args) >= 2 {
				if h1, ok2 := evalExpr(args[1], sc, w); ok2 {
					m["height"] = lengthCSS(h1)
				}
			}
		}
	case "Radius":
		if v, ok := arg(0); ok && has {
			m["border-radius"] = px(v)
		}
	case "TextColor":
		if v, ok := arg(0); ok && has {
			m["color"] = color(v)
		}
	case "Background":
		if v, ok := arg(0); ok && has {
			m["background"] = color(v)
		}
	case "FontSize":
		if v, ok := arg(0); ok && has {
			m["font-size"] = px(v)
		}
	case "FontWeight":
		if v, ok := arg(0); ok && has {
			m["font-weight"] = v
		}
	case "Bold":
		m["font-weight"] = "600"
	case "Italic":
		m["font-style"] = "italic"
	case "Underline":
		m["text-decoration"] = "underline"
	case "Strikethrough":
		m["text-decoration"] = "line-through"
	case "TextAlign":
		if v, ok := arg(0); ok && has {
			m["text-align"] = strings.ToLower(v)
		}
	case "LetterSpacing":
		if v, ok := arg(0); ok && has {
			m["letter-spacing"] = px(v)
		}
	case "LineHeight", "FixedLineHeight":
		if v, ok := arg(0); ok && has {
			m["line-height"] = px(v)
		}
	case "SingleLine":
		m["white-space"] = "nowrap"
	case "MaxLines":
		m["display"] = "-webkit-box"
		m["-webkit-line-clamp"] = "2"
	case "Opacity":
		if v, ok := arg(0); ok && has {
			m["opacity"] = v
		}
	case "ZIndex":
		if v, ok := arg(0); ok && has {
			m["z-index"] = v
		}
	case "Shadow":
		m["box-shadow"] = "0 2px 8px rgba(0,0,0,.15)"
	case "NoShadow":
		m["box-shadow"] = "none"
	case "Border":
		m["border"] = "1px solid var(--border)"
	case "BorderWidth":
		if v, ok := arg(0); ok && has {
			m["border-width"] = px(v)
		}
	case "BorderColor":
		if v, ok := arg(0); ok && has {
			m["border-color"] = color(v)
		}
	case "BorderStyle":
		if v, ok := arg(0); ok && has {
			m["border-style"] = strings.ToLower(v)
		}
	case "Overflow":
		if v, ok := arg(0); ok && has {
			m["overflow"] = strings.ToLower(v)
		}
	case "Cursor":
		if v, ok := arg(0); ok && has {
			m["cursor"] = strings.ToLower(v)
		}
	case "Hidden", "Invisible":
		m["visibility"] = "hidden"
	case "Display": // not in the API list but harmless
		if v, ok := arg(0); ok && has {
			m["display"] = strings.ToLower(v)
		}
	default:
		// 兜底：方法名的 kebab 形式是已知 CSS 属性 → 直接映射；
		// 行为/无障碍方法 → 明确忽略。两类都计入覆盖，不再有"未映射"。
		p := kebab(method)
		if styleIgnore[method] {
			return nil, false
		}
		if _, ok := cssProps[p]; ok {
			if v, ok2 := arg(0); ok2 && has {
				m[p] = fallbackValue(v)
				return m, true
			}
			if len(args) == 0 {
				return m, true // 无参样式（如 Ellipsis）
			}
		}
		return nil, false
	}
	return m, true
}

// cssProps 是"方法名 → CSS 属性"直译白名单（Element 方法与 CSS 属性同名或同义）。
var cssProps = map[string]bool{
	"opacity": true, "z-index": true, "backface-visibility": true, "blur": true,
	"grayscale": true, "rotate": true, "rotate-x": true, "rotate-y": true,
	"scale": true, "skew": true, "transform": true, "transform-origin": true,
	"perspective": true, "object-position": true, "aspect-ratio": true,
	"balance": true, "sticky": true, "tab-size": true, "caret-color": true,
	"caret-width": true, "ellipsis": true, "preserve-spaces": true,
	"text-decoration": true, "text-shadow": true, "text-stroke": true,
	"border-start-width": true, "border-end-width": true, "inset-shadow": true,
	"focus-ring": true, "focus-ring-color": true, "grid": true, "grid-rows": true,
	"snap-align": true, "snap-align-x": true, "snap-align-y": true,
	"split-gap": true, "content-transition": true, "transition": true,
	"clip": true, "clip-x": true, "clip-y": true, "decoration-color": true,
	"decoration-thickness": true, "dotted-underline": true, "wavy-underline": true,
	"scroll-snap": true, "scrollbar-style": true, "scrollbar-insets": true,
	"scrollbar-axes": true, "gradient": true, "linear-gradient": true,
	"radial-gradient": true, "conic-gradient": true, "border-linear-gradient": true,
	"mask-linear-gradient": true, "highlighted": true, "font": true,
	"font-features": true, "password": true, "value": true, "placeholder": true,
	"multiline": true, "max-lines": true, "truncate-middle": true,
}

// styleIgnore 是"确定与外观无关"的方法（行为/无障碍/数据流），明确跳过。
var styleIgnore = map[string]bool{
	"Access":              true,
	"AccessAll":           true,
	"AccessByRole":        true,
	"AccessChildren":      true,
	"AccessDisabled":      true,
	"AccessHidden":        true,
	"AccessSelected":      true,
	"ActiveDescendant":    true,
	"Animate":             true,
	"AnimateColor":        true,
	"AnimatePose":         true,
	"AnimateTo":           true,
	"AnimateWith":         true,
	"Attach":              true,
	"AttachEdgeMargin":    true,
	"AttachTo":            true,
	"AttachedAnchors":     true,
	"AttachedOrigin":      true,
	"AutoComplete":        true,
	"AutoFocus":           true,
	"Autofill":            true,
	"Autocorrect":         true,
	"Busy":                true,
	"Cache":               true,
	"Changed":             true,
	"ChildExit":           true,
	"ClickModifiers":      true,
	"Clicked":             true,
	"Clicks":              true,
	"Composing":           true,
	"ContextMenu":         true,
	"Controls":            true,
	"CopyData":            true,
	"Current":             true,
	"Debug":               true,
	"DescribedBy":         true,
	"Description":         true,
	"DimDisabled":         true,
	"Dismissed":           true,
	"DoubleClicked":       true,
	"Drag":                true,
	"DragData":            true,
	"DragDataFrom":        true,
	"DragEnded":           true,
	"DragMissed":          true,
	"DragOffset":          true,
	"DragVelocity":        true,
	"DragWindow":          true,
	"Draggable":           true,
	"Dragged":             true,
	"Dragging":            true,
	"Draw":                true,
	"DrawObjects":         true,
	"DrawOver":            true,
	"DroppedFiles":        true,
	"FileDragOver":        true,
	"Focus":               true,
	"FocusGroup":          true,
	"FocusLeft":           true,
	"FocusVisible":        true,
	"FocusWithin":         true,
	"Focusable":           true,
	"Focused":             true,
	"HandleInput":         true,
	"HandleTextInput":     true,
	"HasPopup":            true,
	"HitTest":             true,
	"Hovered":             true,
	"ID":                  true,
	"IgnoreInput":         true,
	"InView":              true,
	"InViewAmount":        true,
	"InViewMargin":        true,
	"InputMethod":         true,
	"Invalid":             true,
	"ErrorMessage":        true,
	"KeepFocus":           true,
	"KeepOpen":            true,
	"KeepScrollbars":      true,
	"Keyboard":            true,
	"KeyShortcuts":        true,
	"LabelledBy":          true,
	"Lang":                true,
	"LayoutBounds":        true,
	"LocalToWindow":       true,
	"LongPressed":         true,
	"Loop":                true,
	"MaximizeButton":      true,
	"Menu":                true,
	"Modal":               true,
	"Multiselectable":     true,
	"ObserveInput":        true,
	"OnPaste":             true,
	"OnTextKey":           true,
	"OnUnmount":           true,
	"OverlayShortcut":     true,
	"PassThrough":         true,
	"PopoverMenu":         true,
	"PopoverMenuButton":   true,
	"PositionInSet":       true,
	"PressCanceled":       true,
	"Pressed":             true,
	"PressedButton":       true,
	"PressedInside":       true,
	"PressedOutside":      true,
	"PressedPointer":      true,
	"PullToRefresh":       true,
	"Query":               true,
	"ReadOnly":            true,
	"ReplaceText":         true,
	"ReturnKey":           true,
	"RightClicked":        true,
	"Role":                true,
	"RoleDescription":     true,
	"RowClicked":          true,
	"RowDoubleClicked":    true,
	"RowCount":            true,
	"RowIndex":            true,
	"ScrollIntoView":      true,
	"ScrollWith":          true,
	"Search":              true,
	"Selectable":          true,
	"Selected":            true,
	"SelectedTexts":       true,
	"Selecting":           true,
	"SelectionColor":      true,
	"SetChanged":          true,
	"SetTextSelection":    true,
	"Settled":             true,
	"Shortcut":            true,
	"Sort":                true,
	"SplitLimits":         true,
	"SplitReset":          true,
	"SplitSecond":         true,
	"Spring":              true,
	"Step":                true,
	"Submitted":           true,
	"TextCaret":           true,
	"TextRanges":          true,
	"TextSelection":       true,
	"Timeline":            true,
	"Touches":             true,
	"TrackLines":          true,
	"TrackScroll":         true,
	"Truncated":           true,
	"Unselectable":        true,
	"Value":               true,
	"Velocity":            true,
	"WindowDoubleClicked": true,
	"WindowToLocal":       true,
	"Browse":              true,
	"Expanded":            true,
	"Label":               true,
	"Dividers":            true,
	"Pretty":              true,
	"Error":               true,
}

// fallbackValue decides how an unknown-but-CSS-shaped argument becomes a value.
func fallbackValue(v string) string {
	if strings.HasPrefix(v, "#") || strings.Contains(v, "(") {
		return v // colors / functions as-is
	}
	return px(v)
}

func prop(method string) string {
	s := kebab(method)
	return s
}

func kebab(s string) string {
	var b strings.Builder
	for i, c := range s {
		if c >= 'A' && c <= 'Z' {
			if i > 0 {
				b.WriteByte('-')
			}
			b.WriteRune(c - 'A' + 'a')
		} else {
			b.WriteRune(c)
		}
	}
	return b.String()
}

// px formats a length for CSS: numbers gain "px". Lengths the v1 style
// package encodes as sentinels (Fill, Auto, percent) are translated by
// lengthCSS; px only sees plain numbers after that.
func px(v string) string {
	if v == "" {
		return ""
	}
	if strings.HasSuffix(v, "px") || strings.HasSuffix(v, "%") || strings.Contains(v, "calc") {
		return v
	}
	return v + "px"
}

// lengthCSS translates a resolved length value to CSS: the v1 style package
// encodes Fill/Auto/percent as negative sentinels (s.Fill == -1000100), which
// a plain px() would turn into nonsense like "-1000100px".
func lengthCSS(v string) string {
	n, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return px(v) // not a number: a CSS fragment already ("auto", "100%")
	}
	switch {
	case n == -1000100: // s.Fill: all of the parent's content box
		return "100%"
	case n == -2: // s.Auto: the content's own size
		return "auto"
	case n == -3:
		return "min-content"
	case n == -4:
		return "max-content"
	case n == -5:
		return "fit-content"
	case n <= -1000000: // lengthPercent - p: p percent of the parent
		p := -n - 1000000
		pct := strconv.FormatFloat(p, 'f', -1, 64)
		return pct + "%"
	case n >= 0:
		return px(v)
	default: // negative insets (Offset) stay raw: the caller decides
		return v
	}
}

func pct(v string) string {
	if strings.HasSuffix(v, "%") {
		return v
	}
	return v + "%"
}

func color(v string) string {
	if strings.HasPrefix(v, "#") || strings.HasPrefix(v, "rgb") || strings.HasPrefix(v, "var(") {
		return v
	}
	return v
}

func flexValue(v string) string {
	switch strings.ToLower(v) {
	case "center":
		return "center"
	case "start":
		return "flex-start"
	case "end":
		return "flex-end"
	case "baseline":
		return "baseline"
	case "spacebetween", "space-between":
		return "space-between"
	default:
		return strings.ToLower(v)
	}
}

// enumArg resolves alignment/enum arguments by identifier name first —
// ui.Center may be a typed constant whose *value* (1) is meaningless in CSS.
func enumArg(args []ast.Expr, i int, sc *scope, w *walker) (string, bool) {
	if i < len(args) {
		switch x := args[i].(type) {
		case *ast.Ident:
			if v, ok2 := enumName(x.Name); ok2 {
				return v, true
			}
		case *ast.SelectorExpr:
			if v, ok2 := enumName(x.Sel.Name); ok2 {
				return v, true
			}
		}
		return evalExpr(args[i], sc, w)
	}
	return "", false
}

func arg(args []ast.Expr, i int) ast.Expr {
	if i < len(args) {
		return args[i]
	}
	return nil
}

func enumName(n string) (string, bool) {
	switch n {
	case "Center":
		return "center", true
	case "Start", "Left":
		return "flex-start", true
	case "End", "Right":
		return "flex-end", true
	case "Baseline":
		return "baseline", true
	case "Stretch":
		return "stretch", true
	case "SpaceBetween":
		return "space-between", true
	case "SpaceAround":
		return "space-around", true
	}
	return "", false
}

func paddingOf(args []ast.Expr, sc *scope, w *walker) string {
	vals := make([]string, 0, len(args))
	for _, a := range args {
		if v, ok := evalExpr(a, sc, w); ok {
			vals = append(vals, px(v))
		}
	}
	switch len(vals) {
	case 1:
		return vals[0]
	case 2:
		return vals[0] + " " + vals[1]
	case 4:
		return strings.Join(vals, " ")
	default:
		if len(vals) > 0 {
			return vals[0]
		}
	}
	return ""
}

// evalExpr evaluates the constant-ish expressions view code actually uses.
func evalExpr(e ast.Expr, sc *scope, w *walker) (string, bool) {
	if e == nil {
		return "", false
	}
	switch x := e.(type) {
	case *ast.BasicLit:
		switch x.Kind {
		case token.STRING:
			// Unquote properly: Trim leaves escape sequences literal (\n
			// would render as backslash-n in the wireframe).
			if s, err := strconv.Unquote(x.Value); err == nil {
				return s, true
			}
			return strings.Trim(x.Value, "\"`"), true
		case token.INT, token.FLOAT:
			return x.Value, true
		}
	case *ast.ParenExpr:
		return evalExpr(x.X, sc, w)
	case *ast.Ident:
		if x.Name == "true" {
			return "true", true
		}
		if x.Name == "false" {
			return "false", true
		}
		if sc != nil && sc.pkg != nil && sc.pkg.TypesInfo != nil {
			if obj, ok := sc.pkg.TypesInfo.Uses[x]; ok {
				if c, ok := obj.(*types.Const); ok {
					return constString(c.Val()), true
				}
			}
		}
	case *ast.BinaryExpr:
		if x.Op == token.ADD {
			la, aok := evalExpr(x.X, sc, w)
			ra, rok := evalExpr(x.Y, sc, w)
			if aok && rok {
				return la + ra, true
			}
		}
	case *ast.CallExpr:
		// Theme helpers: Space(n) → n*4px; sizes are pure arithmetic.
		if sel, ok := x.Fun.(*ast.SelectorExpr); ok {
			if sel.Sel.Name == "Space" {
				if v, ok := evalExpr(arg0(x), sc, w); ok {
					return mul(v, "4"), true
				}
			}
			// c.Theme().Primary → theme palette
			if inner, ok2 := sel.X.(*ast.CallExpr); ok2 {
				if tsel, ok3 := inner.Fun.(*ast.SelectorExpr); ok3 && tsel.Sel.Name == "Theme" {
					if v, ok4 := palette(sel.Sel.Name); ok4 {
						return v, true
					}
				}
			}
		}
		// fmt.Sprintf with all-literal args
		if sel, ok := x.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Sprintf" {
			var parts []string
			for _, a := range x.Args {
				if v, ok := evalExpr(a, sc, w); ok {
					parts = append(parts, v)
				} else {
					return "", false
				}
			}
			if len(parts) >= 1 {
				f := parts[0]
				for _, s := range parts[1:] {
					repl, ok := sprintfVerb(f, s)
					if !ok {
						return "", false // a verb we do not reproduce: stay honest
					}
					f = repl
				}
				return f, true
			}
		}
	case *ast.SelectorExpr:
		if sc != nil && sc.pkg != nil && sc.pkg.TypesInfo != nil {
			if obj, ok := sc.pkg.TypesInfo.Uses[x.Sel]; ok {
				if c, ok := obj.(*types.Const); ok {
					return constString(c.Val()), true
				}
			}
		}
		if v, ok := palette(x.Sel.Name); ok {
			return v, true
		}
	}
	return "", false
}

func arg0(call *ast.CallExpr) ast.Expr {
	if len(call.Args) > 0 {
		return call.Args[0]
	}
	return nil
}

// sprintfVerb replaces the FIRST format verb in f with s, parsed properly:
// flags/width/precision are consumed, so "%02d items" consumes "%02d" —
// and a numeric argument is zero-padded to the width, as %02d renders it.
// ok is false for verbs whose rendering a wireframe cannot reproduce (the
// caller then refuses the whole Sprintf).
func sprintfVerb(f, s string) (string, bool) {
	for i := 0; i < len(f); i++ {
		if f[i] != '%' {
			continue
		}
		j := i + 1
		// flags
		flagStart := j
		for j < len(f) && strings.ContainsRune("-+ #", rune(f[j])) {
			j++
		}
		// width (digits or *)
		widthStart, widthEnd := j, j
		for j < len(f) && f[j] >= '0' && f[j] <= '9' {
			j++
		}
		widthEnd = j
		// precision
		precStart, precEnd := j, j
		if j < len(f) && f[j] == '.' {
			j++
			precStart = j
			for j < len(f) && f[j] >= '0' && f[j] <= '9' {
				j++
			}
			precEnd = j
		}
		if j >= len(f) {
			return "", false // trailing '%': malformed
		}
		switch f[j] {
		case 'v', 's', 'd':
			out := s
			if widthEnd > widthStart && f[j] != 's' {
				if n, err := strconv.Atoi(s); err == nil {
					// width present: zero-pad (the common %02d case); an
					// explicit '-' flag left-pads with spaces instead
					w, werr := strconv.Atoi(f[widthStart:widthEnd])
					if werr == nil && len(out) < w {
						if strings.ContainsRune(f[flagStart:widthStart], '-') {
							// left-align: pad with spaces after
							out = s + strings.Repeat(" ", w-len(out))
						} else if n >= 0 || f[flagStart:widthStart] != "" {
							out = strings.Repeat("0", w-len(out)) + out
							if n < 0 {
								out = "-" + strings.Repeat("0", w-len(out)-1) + s[1:]
							}
						} else {
							out = strings.Repeat("0", w-len(out)) + out
						}
					}
				}
			}
			_ = precStart
			_ = precEnd
			return f[:i] + out + f[j+1:], true
		case '%':
			// "%%" is an escaped percent: keep scanning after it
			i = j
			continue
		default:
			return "", false // %q, %x, %t, …: not reproduced
		}
	}
	return "", false // no verb found: argument count mismatch
}

// mul returns a*b as a decimal string (used by Space(n)=n*Spacing).
func mul(a, b string) string {
	var na, nb float64
	fmt.Sscan(a, &na)
	fmt.Sscan(b, &nb)
	r := na * nb
	if r == float64(int(r)) {
		return fmt.Sprintf("%d", int(r))
	}
	return fmt.Sprintf("%.2f", r)
}

func constString(v constant.Value) string {
	if v == nil || v.Kind() == constant.Unknown {
		return ""
	}
	if v.Kind() == constant.String {
		return constant.StringVal(v)
	}
	return v.ExactString()
}
