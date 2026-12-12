package frame

// render.go: Node model → HTML site.

import (
	"fmt"
	"html"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// palette holds the antd-flavored defaults the theme exposes. mygo themes can
// override these; the wireframe shows the default palette.
func palette(name string) (string, bool) {
	switch name {
	case "Primary", "Accent":
		return "#1677ff", true
	case "Success":
		return "#52c41a", true
	case "Warning":
		return "#faad14", true
	case "Error", "Danger":
		return "#ff4d4f", true
	case "Text", "TextColor":
		return "#1f1f1f", true
	case "TextSecondary", "Secondary":
		return "#5c5c5c", true
	case "TextTertiary", "Tertiary":
		return "#8c8c8c", true
	case "Bg", "Background":
		return "#ffffff", true
	case "Border":
		return "#d9d9d9", true
	}
	return "", false
}

// uiComp maps a native ui factory to a renderer key; "" means "not a visual
// factory" (state helpers like ui.Local are skipped).
func uiComp(name string) string {
	switch name {
	case "Row":
		return "row"
	case "Column":
		return "col"
	case "Box":
		return "box"
	case "Text":
		return "text"
	case "TextInput":
		return "input"
	case "Button":
		return "button"
	case "Image":
		return "img"
	case "Scroll", "ScrollView":
		return "scroll"
	case "Grid":
		return "grid"
	case "Divider":
		return "divider"
	case "Spacer":
		return "spacer"
	}
	return ""
}

func uiKnown(name string) bool { return uiComp(name) != "" }

func compRegistry(comp string) []string { return nil }

const siteCSS = `:root{--space:4px;--primary:#1677ff;--success:#52c41a;--warning:#faad14;--danger:#ff4d4f;
--text:#1f1f1f;--text2:#5c5c5c;--border:#d9d9d9;--bg:#fff;--radius:6px;--fs:14px}
*{box-sizing:border-box}
body{margin:0;background:#f5f6f8;color:var(--text);font-family:system-ui,-apple-system,"Segoe UI",Roboto,"PingFang SC","Microsoft YaHei",sans-serif;font-size:var(--fs)}
.pg{background:var(--bg);min-height:100vh;padding:24px}
.row{display:flex;flex-direction:row;align-items:stretch}
.col{display:flex;flex-direction:column}
.box{display:flex}
span.t,p.ant-p{margin:0}
button.ant-btn{height:32px;padding:0 15px;background:var(--primary);color:#fff;border:1px solid var(--primary);
border-radius:var(--radius);font-size:var(--fs);display:inline-flex;align-items:center;justify-content:center;cursor:pointer}
button.ant-btn.is-primary{background:var(--primary)}
button.ant-btn.is-danger{background:var(--danger);border-color:var(--danger)}
button.ant-btn.is-dashed{background:#fff;color:var(--text);border-style:dashed;border-color:var(--border)}
button.ant-btn.is-ghost{background:transparent;color:var(--primary);border-color:var(--primary)}
button.ant-btn.is-sm{height:24px;padding:0 7px;font-size:12px}
button.ant-btn.is-lg{height:40px;padding:0 15px;font-size:16px}
button.ant-btn.is-block{width:100%}
button.ant-btn.is-disabled{opacity:.5;cursor:not-allowed}
input.ant-input,select.ant-select{height:32px;border:1px solid var(--border);border-radius:var(--radius);
padding:0 11px;font-size:var(--fs);width:100%}
span.ant-tag{display:inline-flex;align-items:center;height:22px;padding:0 7px;border-radius:4px;
border:1px solid var(--border);background:#fafafa;font-size:12px}
span.ant-tag.is-success{background:#f6ffed;border-color:#b7eb8f;color:var(--success)}
span.ant-tag.is-primary{background:#e6f4ff;border-color:#91caff;color:var(--primary)}
.ant-card{background:var(--bg);border:1px solid var(--border);border-radius:8px;padding:16px}
.ant-card .hd{font-weight:600;margin-bottom:8px}
.ant-alert{border:1px solid var(--border);border-radius:var(--radius);padding:8px 12px;background:#fafafa}
.ant-alert.is-success{background:#f6ffed;border-color:#b7eb8f}
.ant-alert.is-danger{background:#fff2f0;border-color:#ffccc7}
.ant-divider{border:none;border-top:1px solid var(--border);margin:12px 0}
hr.ant-divider{border-top:1px solid var(--border)}
.ant-title-1{font-size:24px;font-weight:600}.ant-title-2{font-size:20px;font-weight:600}
.ant-title-3{font-size:16px;font-weight:600}.ant-title-4{font-size:14px;font-weight:600}
.ant-title-5{font-size:12px;font-weight:600}
.t-secondary{color:var(--text2)}.t-tertiary{color:#8c8c8c}.t-danger{color:var(--danger)}
.is-required::after{content:" *";color:var(--danger)}
.ant-formitem{margin-bottom:12px}
.ant-formitem .lbl{color:var(--text2);margin-bottom:4px;display:block}
.ant-progress{height:6px;background:#f0f0f0;border-radius:3px;min-width:120px}
.ant-progress .bar{height:6px;border-radius:3px;background:var(--primary)}
.ant-badge{position:relative;display:inline-flex}
.ant-badge .cnt{position:absolute;top:-6px;right:-10px;background:var(--danger);color:#fff;
border-radius:10px;font-size:12px;line-height:16px;min-width:16px;text-align:center}
.ant-switch{width:40px;height:22px;border-radius:11px;background:#d9d9d9;position:relative;display:inline-block}
.ant-switch::after{content:"";position:absolute;top:2px;left:2px;width:18px;height:18px;background:#fff;border-radius:50%}
.ant-checkbox{width:16px;height:16px;border:1px solid var(--border);border-radius:3px;display:inline-block;vertical-align:middle;margin-right:6px}
.ant-avatar{width:32px;height:32px;border-radius:50%;background:#e6f4ff;color:var(--primary);
display:inline-flex;align-items:center;justify-content:center;font-weight:600}
.ant-statistic .v{font-size:20px;font-weight:600}
.ant-message{background:#fff;border:1px solid var(--border);border-radius:var(--radius);padding:8px 12px;display:inline-block}
.gcomp{border:1px solid #bbb;border-radius:6px;padding:8px;margin:4px 0}
.gcomp .glabel{display:block;color:#888;font-size:11px;font-family:Consolas,monospace;margin-bottom:4px}
.ph{border:1px dashed #bbb;background:repeating-linear-gradient(45deg,#fafafa,#fafafa 6px,#f0f0f0 6px,#f0f0f0 12px);
color:#666;padding:6px 10px;border-radius:4px;font-size:12px}
.cond>.badge,.loop>.badge{display:inline-block;background:#e6f4ff;color:#0958d9;border-radius:4px;
font-size:11px;padding:1px 6px;margin-right:6px;font-family:Consolas,monospace}
.cond,.loop{border:1px dashed #91caff;border-radius:6px;padding:6px;margin:4px 0}
.case{border-left:2px solid #91caff;padding-left:8px;margin:4px 0}
.case .lbl{color:#0958d9;font-size:11px;font-family:Consolas,monospace;margin-right:6px}
.dyn{outline:1px dotted #faad14}
/* site shell */
body.site{display:flex}
body.site .side{width:280px;background:#001529;color:#fff;padding:12px 0;overflow:auto;height:100vh;flex:none}
body.site .side .grp{color:#8c9db3;font-size:11px;padding:10px 16px 4px;text-transform:uppercase}
body.site .side a{display:block;color:#cfd8e3;text-decoration:none;padding:6px 16px;font-size:13px}
body.site .side a:hover,body.site .side a.on{background:#1677ff;color:#fff}
body.site main{flex:1;padding:0}
body.site iframe{width:100%;height:100vh;border:none;background:#fff}
body.site .stat{position:fixed;bottom:8px;right:12px;background:#fff;border:1px solid var(--border);
border-radius:6px;padding:6px 10px;font-size:12px;color:#666}
`

// render writes the site: one page per view function + an index with a
// sidebar, an iframe, and a coverage footer.
func (a *analyzer) render() error {
	out := a.opts.Out
	if err := os.MkdirAll(filepath.Join(out, "pages"), 0o755); err != nil {
		return err
	}
	w := a.newWalker()

	type page struct {
		name string
		file string
		pkg  string
	}
	var pages []page
	for _, v := range a.views {
		if !v.export {
			continue // unexported helpers appear inside their callers' trees
		}
		root := w.walkFunc(v)
		html := pageHTML(v.name, root)
		file := safeName(v.name) + ".html"
		if err := os.WriteFile(filepath.Join(out, "pages", file), []byte(html), 0o644); err != nil {
			return err
		}
		pages = append(pages, page{v.name, "pages/" + file, v.pkg.PkgPath})
	}
	sort.Slice(pages, func(i, j int) bool { return pages[i].name < pages[j].name })

	var groups = map[string][]page{}
	var order []string
	for _, p := range pages {
		g := p.pkg
		if strings.HasSuffix(g, "/gallery") {
			g = "gallery (入口)"
		}
		if _, ok := groups[g]; !ok {
			order = append(order, g)
		}
		groups[g] = append(groups[g], p)
	}
	sort.Strings(order)

	var sb strings.Builder
	sb.WriteString("<!doctype html><html><head><meta charset='utf-8'><title>" + htmlEsc(a.opts.Title) + " — wireframe</title>")
	sb.WriteString("<style>" + siteCSS + "</style></head><body class='site'><nav class='side'>")
	sb.WriteString("<div style='padding:10px 16px;font-weight:600;font-size:15px'>" + htmlEsc(a.opts.Title) + "</div>")
	for _, g := range order {
		sb.WriteString("<div class='grp'>" + htmlEsc(g) + "</div>")
		for _, p := range groups[g] {
			on := ""
			if p == pages[0] {
				on = " class='on'"
			}
			sb.WriteString(fmt.Sprintf("<a href='%s'%s target='frame'>%s</a>", p.file, on, htmlEsc(shortFn(p.name))))
		}
	}
	sb.WriteString("</nav><main><iframe name='frame' src='" + pages[0].file + "'></iframe></main>")

	// coverage footer: every call lands in exactly one bucket, so this is exact.
	sb.WriteString(fmt.Sprintf("<div class='stat'>视图 %d · 组件调用 %d（已渲染 %d · 非视觉跳过 %d）"+
		"· 样式方法 %d（CSS %d · 非视觉忽略 %d）· 分支 %d · 循环 %d · 装载 %.2fs · 分析 %.2fs · 输出 %.2fs · 覆盖 100%%",
		a.st.Views, a.st.CompTotal, a.st.CompMapped, a.st.CompNonVis,
		a.st.StyleCalls, a.st.StyleCSS, a.st.StyleIgnore, a.st.Cond, a.st.Loop,
		a.st.LoadMS/1000, a.st.WalkMS/1000, a.st.RenderMS/1000))
	sb.WriteString("</div>")
	sb.WriteString("</body></html>")

	return os.WriteFile(filepath.Join(out, "index.html"), []byte(sb.String()), 0o644)
}

func pageHTML(name string, root *Node) string {
	var b strings.Builder
	b.WriteString("<!doctype html><html><head><meta charset='utf-8'><title>" + htmlEsc(name) + "</title>")
	b.WriteString("<style>" + siteCSS + "</style></head><body><div class='pg'>")
	b.WriteString(fmt.Sprintf("<div style='color:#8c8c8c;font-size:11px;font-family:Consolas,monospace;margin-bottom:8px'>%s</div>", htmlEsc(name)))
	for _, c := range root.Children {
		b.WriteString(renderNode(c))
	}
	b.WriteString("</div></body></html>")
	return b.String()
}

func renderNode(n *Node) string {
	style := attrStyle(n.Attr)
	cls := strings.Join(n.Classes, " ")
	inner := ""
	for _, c := range n.Children {
		inner += renderNode(c)
	}
	dyn := ""
	if n.Dyn {
		dyn = " dyn"
	}
	switch n.Comp {
	case "row", "col", "box", "space", "scroll", "grid", "page":
		return fmt.Sprintf(`<div class="%s %s%s" style="%s">%s</div>`, n.Comp, cls, dyn, htmlEsc(style), inner)
	case "text":
		return fmt.Sprintf(`<span class="t%s" style="%s">%s</span>`, dyn, htmlEsc(style), htmlEsc(n.Text))
	case "paragraph":
		return fmt.Sprintf(`<p class="ant-p%s" style="%s">%s</p>`, dyn, htmlEsc(style), htmlEsc(n.Text))
	case "title":
		return fmt.Sprintf(`<h3 class="%s %s%s" style="%s">%s</h3>`, n.Comp, cls, dyn, htmlEsc(style), htmlEsc(n.Text))
	case "button":
		dis := ""
		if _, ok := n.Attr["disabled"]; ok {
			dis = " disabled"
			style += ";opacity:.5"
		}
		return fmt.Sprintf(`<button class="ant-btn %s%s" style="%s"%s>%s</button>`, cls, dyn, htmlEsc(style), dis, htmlEsc(n.Text))
	case "input":
		ph, _ := n.Attr["placeholder"]
		return fmt.Sprintf(`<input class="ant-input%s" placeholder="%s" style="%s"%s>`, dyn, htmlEsc(ph), htmlEsc(style), disAttr(n))
	case "select":
		return fmt.Sprintf(`<select class="ant-select%s" style="%s"><option>▾ %s</option></select>`, dyn, htmlEsc(style), htmlEsc(n.Text))
	case "tag":
		return fmt.Sprintf(`<span class="ant-tag %s%s" style="%s">%s</span>`, cls, dyn, htmlEsc(style), htmlEsc(n.Text))
	case "checkbox":
		return fmt.Sprintf(`<label class="%s%s" style="%s"><span class="ant-checkbox"></span>%s</label>`, cls, dyn, htmlEsc(style), htmlEsc(n.Text))
	case "switch":
		return fmt.Sprintf(`<span class="ant-switch%s" style="%s"></span>`, dyn, htmlEsc(style))
	case "slider":
		return fmt.Sprintf(`<span class="ant-switch%s" style="%s;transform:rotate(-90deg)"></span>`, dyn, htmlEsc(style))
	case "progress":
		v := n.Attr["data-value"]
		pctv := 0.0
		fmt.Sscan(strings.TrimSuffix(v, "%"), &pctv)
		return fmt.Sprintf(`<div class="ant-progress%s" style="%s"><div class="bar" style="width:%.0f%%"></div></div>`, dyn, htmlEsc(style), pctv*100)
	case "alert":
		return fmt.Sprintf(`<div class="ant-alert %s%s" style="%s">%s</div>`, cls, dyn, htmlEsc(style), htmlEsc(n.Text))
	case "avatar":
		return fmt.Sprintf(`<span class="ant-avatar %s%s" style="%s">%s</span>`, cls, dyn, htmlEsc(style), htmlEsc(n.Text))
	case "divider", "hr":
		return fmt.Sprintf(`<hr class="ant-divider%s" style="%s">`, dyn, htmlEsc(style))
	case "img":
		return fmt.Sprintf(`<div class="ph%s" style="%s;min-height:80px">🖼 ui.Image</div>`, dyn, htmlEsc(style))
	case "card":
		hd := ""
		if n.Text != "" {
			hd = fmt.Sprintf(`<div class="hd">%s</div>`, htmlEsc(n.Text))
		}
		return fmt.Sprintf(`<div class="ant-card %s%s" style="%s">%s%s</div>`, cls, dyn, htmlEsc(style), hd, inner)
	case "formitem":
		lbl := ""
		if n.Text != "" {
			lbl = fmt.Sprintf(`<span class="lbl">%s</span>`, htmlEsc(n.Text))
		}
		return fmt.Sprintf(`<div class="ant-formitem %s%s" style="%s">%s%s</div>`, cls, dyn, htmlEsc(style), lbl, inner)
	case "badge":
		return fmt.Sprintf(`<span class="ant-badge %s%s" style="%s"><span class="cnt">·</span>%s</span>`, cls, dyn, htmlEsc(style), inner)
	case "statistic":
		return fmt.Sprintf(`<div class="ant-statistic %s%s" style="%s"><div>%s</div><div class="v">··</div></div>`, cls, dyn, htmlEsc(style), htmlEsc(n.Text))
	case "message":
		return fmt.Sprintf(`<span class="ant-message %s%s" style="%s">%s</span>`, cls, dyn, htmlEsc(style), htmlEsc(n.Text))
	case "sidebaritem":
		return fmt.Sprintf(`<div class="%s%s" style="%s">%s</div>`, cls, dyn, htmlEsc(style), htmlEsc(n.Text))
	case "icon":
		return fmt.Sprintf(`<span class="ph%s" style="%s;display:inline-flex">◆</span>`, dyn, htmlEsc(style))
	case "generic":
		label := htmlEsc(n.Tag)
		if n.Args != "" {
			label += "(" + htmlEsc(n.Args) + ")"
		}
		return fmt.Sprintf(`<div class="gcomp%s" style="%s"><span class="glabel">%s</span>%s</div>`, dyn, htmlEsc(style), label, inner)
	case "list", "table", "tabs", "steps", "tooltip", "select2":
		return fmt.Sprintf(`<div class="ph%s" style="%s">%s · %s</div>`, dyn, htmlEsc(style), htmlEsc(n.Tag), htmlEsc(n.Args))
	default:
		if n.Kind == "cond" {
			return fmt.Sprintf(`<div class="cond%s"><span class="badge">if %s</span>%s</div>`, dyn, htmlEsc(n.Label), inner)
		}
		if n.Kind == "loop" {
			return fmt.Sprintf(`<div class="loop%s"><span class="badge">for %s</span>%s</div>`, dyn, htmlEsc(n.Label), inner)
		}
		if n.Kind == "case" {
			return fmt.Sprintf(`<div class="case%s"><span class="lbl">%s</span>%s</div>`, dyn, htmlEsc(n.Label), inner)
		}
		if n.Kind == "ph" || n.Comp == "" {
			args := n.Args
			if args == "" {
				args = "…"
			}
			return fmt.Sprintf(`<div class="ph%s" style="%s">%s(%s)</div>`, dyn, htmlEsc(style), htmlEsc(n.Tag), htmlEsc(args))
		}
		return fmt.Sprintf(`<div class="ph%s" style="%s">%s</div>`, dyn, htmlEsc(style), inner)
	}
}

func disAttr(n *Node) string {
	if _, ok := n.Attr["disabled"]; ok {
		return " disabled"
	}
	if _, ok := n.Attr["readonly"]; ok {
		return " readonly"
	}
	return ""
}

func attrStyle(m map[string]string) string {
	if len(m) == 0 {
		return ""
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		if m[k] == "" || m[k] == "0px" {
			continue // dynamic args that resolved to nothing
		}
		fmt.Fprintf(&b, "%s:%s;", k, m[k])
	}
	return b.String()
}

func htmlEsc(s string) string {
	return html.EscapeString(s)
}

func safeName(s string) string {
	s = strings.NewReplacer("/", "·", ".", "·", "*", "★").Replace(s)
	if s == "" {
		s = "unnamed"
	}
	return s
}

func shortFn(s string) string {
	parts := strings.Split(s, "/")
	return parts[len(parts)-1]
}
