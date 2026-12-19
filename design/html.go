package design

import (
	"fmt"
	"strings"
)

// HTML renders the tree as nested flex divs; the browser lays it out.
// Design-mode widgets (button/slider/...) get static, realistic styling.
func (r *Result) HTML(title string) string {
	var b strings.Builder
	b.WriteString("<!doctype html><html><head><meta charset=utf-8><title>")
	b.WriteString(esc(title))
	b.WriteString("</title><style>\n")
	b.WriteString(baseCSS)
	b.WriteString("\n</style></head><body><div class=frame>")
	for _, n := range r.Root {
		htmlNode(&b, n)
	}
	b.WriteString("</div></body></html>")
	return b.String()
}

func htmlNode(b *strings.Builder, n *Node) {
	st := n.Style
	var cls, css []string
	switch n.Kind {
	case KindColumn:
		cls = append(cls, "col")
	case KindRow:
		cls = append(cls, "row")
	}
	if st != nil {
		if st.WFill {
			css = append(css, "width:100%")
		} else if st.W > 0 {
			css = append(css, fmt.Sprintf("width:%vpx", st.W))
		}
		if st.HFill {
			css = append(css, "height:100%")
		} else if st.H > 0 {
			css = append(css, fmt.Sprintf("height:%vpx", st.H))
		}
		if st.PadSet {
			css = append(css, fmt.Sprintf("padding:%vpx %vpx %vpx %vpx", st.PadT, st.PadR, st.PadB, st.PadL))
		}
		if st.Gap > 0 {
			css = append(css, fmt.Sprintf("gap:%vpx", st.Gap))
		}
		if st.Align != "" {
			css = append(css, "align-items:"+alignCSS(st.Align))
		}
		if st.Justify != "" {
			css = append(css, "justify-content:"+justifyCSS(st.Justify))
		}
		if st.Bg != "" && st.Bg != "#00000000" {
			css = append(css, "background:"+esc(st.Bg))
		}
		if st.Radius > 0 {
			css = append(css, fmt.Sprintf("border-radius:%vpx", st.Radius))
		}
		if st.BorderSet {
			css = append(css, fmt.Sprintf("border-style:solid;border-color:%s;border-width:%vpx %vpx %vpx %vpx",
				esc(colorOr(st.BorderC, "#e5e5ea")), st.BorderT, st.BorderR, st.BorderB, st.BorderL))
		}
	}
	switch n.Kind {
	case KindText:
		cls = append(cls, "text")
		if st != nil {
			if st.FontSize > 0 {
				css = append(css, fmt.Sprintf("font-size:%vpx", st.FontSize))
			}
			if st.TextColor != "" {
				css = append(css, "color:"+esc(st.TextColor))
			}
			if st.Weight != "" {
				css = append(css, "font-weight:"+weightCSS(st.Weight))
			}
		}
		fmt.Fprintf(b, `<div class="%s" style="%s">%s</div>`, strings.Join(cls, " "), strings.Join(css, ";"), esc(n.Text))
		return
	case KindButton, KindPrimaryBtn:
		cls = append(cls, "btn")
		if n.Kind == KindPrimaryBtn {
			cls = append(cls, "btn-primary")
		}
		if st != nil {
			if st.H > 0 {
				css = append(css, fmt.Sprintf("height:%vpx", st.H))
			}
			if st.WFill {
				css = append(css, "width:100%")
			} else if st.W > 0 {
				css = append(css, fmt.Sprintf("width:%vpx", st.W))
			}
			if st.FontSize > 0 {
				css = append(css, fmt.Sprintf("font-size:%vpx", st.FontSize))
			}
			if st.TextColor != "" {
				css = append(css, "color:"+esc(st.TextColor))
			}
			if st.Bg != "" && st.Bg != "#00000000" {
				css = append(css, "background:"+esc(st.Bg))
			}
			if st.Align == "start" {
				css = append(css, "justify-content:flex-start;text-align:left")
			}
		}
		fmt.Fprintf(b, `<div class="%s" style="%s">%s</div>`, strings.Join(cls, " "), strings.Join(css, ";"), esc(n.Text))
		return
	case KindSlider:
		pct := 0
		if n.Max > n.Min {
			pct = int((midOf(n.Min, n.Max) - n.Min) / (n.Max - n.Min) * 100)
		}
		fmt.Fprintf(b, `<div class="slider" style="%s"><div class="slider-fill" style="width:%d%%"></div><div class="slider-thumb" style="left:%d%%"></div></div>`,
			strings.Join(css, ";"), pct, pct)
		return
	case KindToggle:
		cls = append(cls, "toggle")
		fmt.Fprintf(b, `<div class="%s" style="%s"><div class="toggle-off"></div><span>%s</span></div>`,
			strings.Join(cls, " "), strings.Join(css, ";"), esc(n.Text))
		return
	case KindSegmented:
		cls = append(cls, "segmented")
		var items strings.Builder
		for i, it := range n.Items {
			on := ""
			if i == 0 {
				on = " seg-on"
			}
			fmt.Fprintf(&items, `<div class="seg-item%s">%s</div>`, on, esc(it))
		}
		fmt.Fprintf(b, `<div class="%s" style="%s">%s</div>`, strings.Join(cls, " "), strings.Join(css, ";"), items.String())
		return
	case KindSpacer:
		b.WriteString(`<div class="spacer"></div>`)
		return
	case KindDivider:
		b.WriteString(`<div class="divider"></div>`)
		return
	case KindUnknownBlock:
		cls = append(cls, "unknown")
	}
	// containers
	fmt.Fprintf(b, `<div class="%s" style="%s">`, strings.Join(cls, " "), strings.Join(css, ";"))
	for _, c := range n.Children {
		htmlNode(b, c)
	}
	b.WriteString("</div>")
}

func alignCSS(a string) string {
	switch a {
	case "start":
		return "flex-start"
	case "end":
		return "flex-end"
	case "baseline":
		return "baseline"
	}
	return a
}

func justifyCSS(j string) string {
	switch j {
	case "start":
		return "flex-start"
	case "end":
		return "flex-end"
	case "spacebetween":
		return "space-between"
	case "spacearound":
		return "space-around"
	case "spaceevenly":
		return "space-evenly"
	}
	return j
}

func weightCSS(w string) string {
	switch w {
	case "bold", "black":
		return "700"
	case "semibold":
		return "600"
	case "medium":
		return "500"
	case "light":
		return "300"
	}
	return "400"
}

func colorOr(c, def string) string {
	if c == "" {
		return def
	}
	return c
}

func esc(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
	return r.Replace(s)
}

const baseCSS = `
*{box-sizing:border-box;margin:0}
body{background:#111114;display:grid;place-items:center;min-height:100vh;font-family:ui-sans-serif,system-ui,-apple-system,"Segoe UI","Microsoft YaHei",sans-serif}
.frame{width:900px;height:620px;background:#fff;border-radius:10px;overflow:hidden;box-shadow:0 18px 60px #000a;position:relative;display:flex;flex-direction:column}
.col{display:flex;flex-direction:column}
.row{display:flex;flex-direction:row}
.text{white-space:pre-wrap}
.btn{display:flex;align-items:center;justify-content:center;background:#eee;color:#1c1c1e;border-radius:8px;cursor:default;font-size:13px}
.btn-primary{background:#2f6bff;color:#fff}
.slider{position:relative;height:4px;background:#d8d8de;border-radius:2px;align-self:center}
.slider-fill{position:absolute;left:0;top:0;bottom:0;background:#2f6bff;border-radius:2px}
.slider-thumb{position:absolute;top:50%;width:18px;height:18px;background:#fff;border-radius:9px;box-shadow:0 1px 4px #0003;transform:translate(-50%,-50%)}
.toggle{display:flex;align-items:center;gap:10px;background:#eee;border-radius:8px;padding:8px 12px;font-size:13px;color:#1c1c1e}
.toggle-off{width:34px;height:20px;background:#c7c7cc;border-radius:10px;position:relative;flex:none}
.toggle-off:after{content:"";position:absolute;left:2px;top:2px;width:16px;height:16px;background:#fff;border-radius:8px}
.segmented{display:flex;background:#eee;border-radius:8px;padding:2px;font-size:13px;color:#1c1c1e}
.seg-item{padding:5px 14px;border-radius:6px}
.seg-on{background:#fff;box-shadow:0 1px 3px #0002}
.spacer{flex:1}
.divider{height:1px;background:#e5e5ea;width:100%}
.unknown{border:1px dashed #f0f;background:#fff}
`
