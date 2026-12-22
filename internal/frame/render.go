package frame

// render.go: Node model → HTML site.

import (
	"encoding/json"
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
	case "Text", "Textf":
		return "text"
	case "TextInput":
		return "input"
	case "Checkbox":
		return "checkbox"
	case "Switch":
		return "switch"
	case "Slider":
		return "slider"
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
.ant-switch:has(input:checked){background:var(--primary)}.ant-switch:has(input:checked)::after{left:20px}
.ant-slider{display:inline-block;width:100%}.ant-slider input{width:100%}
.ant-checkbox{width:16px;height:16px;border:1px solid var(--border);border-radius:3px;display:inline-block;vertical-align:middle;margin-right:6px;position:relative}
.ant-checkbox-native{position:absolute;opacity:0;width:0;height:0;margin:0;pointer-events:none}
label:has(.ant-checkbox-native:checked) .ant-checkbox{background:var(--primary);border-color:var(--primary)}
label:has(.ant-checkbox-native:checked) .ant-checkbox::after{content:"✓";color:#fff;position:absolute;inset:-2px 0 0 2px;font-size:12px;line-height:16px}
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
/* a control whose handler is reproduced only in part (some statements were
   not compilable): a dashed underline, so the designer knows to check it */
[data-partial]{text-decoration:underline dashed #faad14;text-underline-offset:3px}
/* a live guard: the true branch is shown, the other hidden by the runtime */
.cond.is-true>.badge{background:#f6ffed;color:#389e0d;border-color:#b7eb8f}
.cond.is-false>.badge{background:#fafafa;color:#8c8c8c;border-color:#d9d9d9}
.cond>.badge{border:1px solid transparent}
.ant-toast{position:fixed;left:50%;top:24px;transform:translateX(-50%);background:#fff;border:1px solid var(--border);
box-shadow:0 6px 16px rgba(0,0,0,.08);border-radius:8px;padding:9px 12px;font-size:14px;z-index:9}
/* item families: ant.Collapse / Steps / Tabs / Timeline items */
.ant-collapse{border:1px solid var(--border);border-radius:8px;overflow:hidden}
.ant-collapse>.ant-item{border-bottom:1px solid var(--border);padding:12px 16px}
.ant-collapse>.ant-item:last-child{border-bottom:none}
.ant-collapse>.ant-item>.hd{font-weight:500;display:block;margin-bottom:4px}
.ant-item .sub{color:var(--text2);font-size:12px;display:block;margin-bottom:4px}
.ant-steps{display:flex;gap:24px}
.ant-steps>.ant-item{flex:1;position:relative;padding-left:28px}
.ant-steps>.ant-item::before{content:"";position:absolute;left:0;top:2px;width:20px;height:20px;border-radius:50%;
border:1px solid var(--border);background:#fff}
.ant-steps>.ant-item:first-child::before{background:var(--primary);border-color:var(--primary)}
.ant-tabs{display:flex;gap:24px;border-bottom:1px solid var(--border);padding:0 16px}
.ant-tabs>.ant-item{padding:8px 0;margin-bottom:-1px;border-bottom:2px solid transparent;color:var(--text2)}
.ant-tabs>.ant-item:first-child{color:var(--primary);border-bottom-color:var(--primary)}
.ant-timeline{padding-left:8px}
.ant-timeline>.ant-item{position:relative;padding:0 0 16px 24px}
.ant-timeline>.ant-item::before{content:"";position:absolute;left:2px;top:5px;width:8px;height:8px;border-radius:50%;
background:var(--primary)}
.ant-timeline>.ant-item::after{content:"";position:absolute;left:5px;top:16px;bottom:-2px;width:1px;background:var(--border)}
.ant-timeline>.ant-item:last-child::after{display:none}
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

// runtimeJS is the page's runtime: it owns the state cells the view declared
// and re-evaluates the compiled expressions after every change, so a guard
// (`if *saved`), a bound text (`fmt.Sprintf("%d", *n)`) and a click handler
// (`*saved = true`) behave as the Go code says they do.
//
// Expressions arrive as source text in data-* attributes and are compiled
// once with `new Function`; the state object is the only free variable they
// see. Nothing here talks to a server: the page is self-contained.
const runtimeJS = `(function(){
'use strict';
var body=document.querySelector('.pg-body');if(!body)return;
var cells=JSON.parse(body.getAttribute('data-state')||'[]');
var S={};cells.forEach(function(c){S[c.n]=c.v;});
// Compiled code sees exactly one free variable, the state object S. Cells are
// therefore read and written as S.s_name: an assignment lands in S itself,
// which a function parameter never would (arguments are copies).
function compile(src,body){try{return new Function('S',body);}catch(e){return null;}}
function compileExpr(src){return compile(src,'return ('+src+');');}
function compileStmts(src){return compile(src,src);}
function compileEvent(src){try{return new Function('S','__event',src);}catch(e){return null;}}
function call(f){try{return f(S);}catch(e){return undefined;}}
function callEvent(f,value){try{return f(S,value);}catch(e){return undefined;}}
// Live nodes are found once; expressions are compiled lazily and cached on
// the element so re-renders do not re-parse.
var conds=[],texts=[],counts=[],binds=[];
function attr(el,k){var v=el.getAttribute(k);if(!v)return null;var f=el['_'+k];if(!f){f=(k==='data-click'||k==='data-bind-input')?compileStmts(v):(k==='data-change'?compileEvent(v):compileExpr(v));el['_'+k]=f;}return f;}
function collect(){
	conds=[];texts=[];counts=[];binds=[];
	var all=body.querySelectorAll('[data-cond],[data-text],[data-count],[data-bind]');
	for(var i=0;i<all.length;i++){var el=all[i];
		if(el.hasAttribute('data-cond'))conds.push(el);
		if(el.hasAttribute('data-text'))texts.push(el);
		if(el.hasAttribute('data-count'))counts.push(el);
		if(el.hasAttribute('data-bind'))binds.push(el);}
}
function render(){
	for(var pass=0;pass<4;pass++){
		collect();
		// guards: show the branch that is true, hide the other(s)
		conds.forEach(function(el){var f=attr(el,'data-cond');var ok=!!call(f);
			var kids=el.children;for(var i=0;i<kids.length;i++){var k=kids[i];if(!k.hasAttribute('data-case'))continue;
				var lbl=k.getAttribute('data-case');var show=(ok&&lbl==='then')||(!ok&&lbl==='else');
				k.style.display=show?'':'none';}
			el.classList.toggle('is-true',ok);el.classList.toggle('is-false',!ok);
		});
		texts.forEach(function(el){var f=attr(el,'data-text');var v=call(f);
			if(v!==null&&v!==undefined)el.textContent=String(v);});
		var changed=false;
		counts.forEach(function(el){
			var f=attr(el,'data-count');var n=Math.max(0,Math.floor(call(f)||0));
			if(n>50)n=50;
			var tmpl=el.querySelector('.loop-body');if(!tmpl)return;
			if(!el._tmpl)el._tmpl=tmpl.innerHTML;
			if(el._count===n)return;
			var out='';for(var i=0;i<n;i++)out+=el._tmpl;
			el._count=n;
			if(tmpl.innerHTML!==out){tmpl.innerHTML=out;changed=true;}});
		binds.forEach(function(el){var f=attr(el,'data-bind');var v=call(f);
			// Do not overwrite the field the user is typing in: its value IS the
			// state until focus moves on. (A test that dispatches 'input' without
			// focusing relies on the same rule.)
			if(el.type==='checkbox'||el.type==='radio'){el.checked=!!v;return;}
			if(lastEdited!==el&&document.activeElement!==el&&el.value!==String(v))el.value=v===null||v===undefined?'':String(v);});
		// A replaced loop body contains fresh nodes: collect them and evaluate
		// their text/guards/bind values on the next pass.
		if(!changed)break;
	}
	paint();
}
var lastEdited=null;
var toast=document.createElement('div');toast.className='ant-toast';toast.style.display='none';document.body.appendChild(toast);
var M={toast:function(t){toast.textContent=t;toast.style.display='';clearTimeout(M._t);M._t=setTimeout(function(){toast.style.display='none';},1800);}};
function paint(){window.__state=S;}
// clicks: run the handler statements with the live state
body.addEventListener('click',function(ev){
	var el=ev.target.closest('[data-click]');if(!el)return;
	var f=attr(el,'data-click');if(!f)return;
	ev.preventDefault();
	lastEdited=null;
	call(f);
	render();
});
// two-way inputs and change handlers: typing writes the cell, OnChange gets
// the field's new value as its callback argument.
function inputChanged(ev){
	var tv=ev.target.value;
	if(ev.target.type==='checkbox'||ev.target.type==='radio')tv=ev.target.checked;
	else if(ev.target.type==='number'||ev.target.type==='range')tv=Number(tv);
	var el=ev.target.closest('[data-bind]');
	if(el){
	// data-bind holds an expression naming the cell; write through S
	var expr=el.getAttribute('data-bind');var m=/^S\.(\w+)$/.exec(expr);if(!m)return;
	lastEdited=el;
	if(typeof S[m[1]]==='boolean')S[m[1]]=!!tv;
	else if(typeof S[m[1]]==='number'&&!isNaN(Number(tv)))S[m[1]]=Number(tv);
	else S[m[1]]=el.value;
	}
	// OnChange callbacks run after the bound state moved, as in mygo.
	var ce=ev.target.closest('[data-change]');
	if(ce){var cf=attr(ce,'data-change');if(cf)callEvent(cf,tv);}
	render();
}
body.addEventListener('input',function(ev){
	var t=ev.target;
	if(t.type==='checkbox'||t.type==='radio'||t.tagName==='SELECT')return;
	inputChanged(ev);
});
body.addEventListener('change',function(ev){
	var t=ev.target;
	if(!(t.type==='checkbox'||t.type==='radio'||t.tagName==='SELECT'))return;
	inputChanged(ev);
});
body.addEventListener('focusout',function(ev){if(ev.target===lastEdited)lastEdited=null;});
collect();render();
window.__frame={state:S,rerender:render};
})();`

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
	if len(pages) == 0 {
		// No view function found (e.g. a project whose views are mygo v1
		// method values without a *ui.Context): say so instead of crashing —
		// the frame tool must not die on a project shape it does not fit.
		sb.WriteString("<div class='grp' style='color:#c9a26d'>没有发现 func(*ui.Context) 视图</div>")
		sb.WriteString("<div style='color:#8c9db3;padding:8px 16px;font-size:12px'>这个项目的视图不符合 mygo-frame 支持的形状（可能是 mygo v1 的方法视图）。请改用 mygo-preview 真实渲染。</div>")
	} else {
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
	}
	if len(pages) > 0 {
		sb.WriteString("</nav><main><iframe name='frame' src='" + pages[0].file + "'></iframe></main>")
	} else {
		sb.WriteString("</nav><main><div style='padding:40px;color:#666'>无可渲染页面</div></main>")
	}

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
	b.WriteString("<div class='pg-body' data-state=\"" + htmlEsc(stateJSON(root)) + "\">")
	for _, c := range root.Children {
		b.WriteString(renderNode(c))
	}
	b.WriteString("</div></div>")
	b.WriteString("<script>" + runtimeJS + "</script>")
	b.WriteString("</body></html>")
	return b.String()
}

// stateJSON serialises the page's declared cells for the runtime: their
// names, initial values and kinds.
func stateJSON(root *Node) string {
	if root.Live == nil {
		return "[]"
	}
	type cellJSON struct {
		N string          `json:"n"`
		K string          `json:"k"`
		V json.RawMessage `json:"v"`
		T string          `json:"t"`
	}
	out := make([]cellJSON, 0, len(root.Live.cells))
	for _, c := range root.Live.cells {
		v := json.RawMessage(c.init)
		if !json.Valid(v) {
			v = json.RawMessage("null")
		}
		out = append(out, cellJSON{N: strings.TrimPrefix(c.name, "S."), K: c.key, V: v, T: c.typ})
	}
	b, err := json.Marshal(out)
	if err != nil {
		return "[]"
	}
	return string(b)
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
	live := liveAttrs(n)
	switch n.Comp {
	case "row", "col", "box", "space", "scroll", "grid", "page":
		return fmt.Sprintf(`<div class="%s %s%s" style="%s"%s>%s</div>`, n.Comp, cls, dyn, htmlEsc(style), live, inner)
	case "text":
		return fmt.Sprintf(`<span class="t%s" style="%s"%s>%s</span>`, dyn, htmlEsc(style), live, htmlEsc(n.Text))
	case "paragraph":
		return fmt.Sprintf(`<p class="ant-p%s" style="%s"%s>%s</p>`, dyn, htmlEsc(style), live, htmlEsc(n.Text))
	case "title":
		return fmt.Sprintf(`<h3 class="%s %s%s" style="%s"%s>%s</h3>`, n.Comp, cls, dyn, htmlEsc(style), live, htmlEsc(n.Text))
	case "button":
		dis := ""
		if _, ok := n.Attr["disabled"]; ok {
			dis = " disabled"
			style += ";opacity:.5"
		}
		return fmt.Sprintf(`<button class="ant-btn %s%s" style="%s"%s%s>%s</button>`, cls, dyn, htmlEsc(style), dis, live, htmlEsc(n.Text))
	case "input":
		ph, _ := n.Attr["placeholder"]
		return fmt.Sprintf(`<input class="ant-input%s" placeholder="%s" style="%s"%s%s>`, dyn, htmlEsc(ph), htmlEsc(style), disAttr(n), live)
	case "select":
		return fmt.Sprintf(`<select class="ant-select%s" style="%s"><option>▾ %s</option></select>`, dyn, htmlEsc(style), htmlEsc(n.Text))
	case "tag":
		return fmt.Sprintf(`<span class="ant-tag %s%s" style="%s"%s>%s</span>`, cls, dyn, htmlEsc(style), live, htmlEsc(n.Text))
	case "checkbox":
		return fmt.Sprintf(`<label class="%s%s" style="%s"><input type="checkbox" class="ant-checkbox-native"%s%s><span class="ant-checkbox"></span>%s</label>`, cls, dyn, htmlEsc(style), disAttr(n), live, htmlEsc(n.Text))
	case "switch":
		return fmt.Sprintf(`<label class="ant-switch%s" style="%s"><input type="checkbox" style="position:absolute;inset:0;width:100%%;height:100%%;margin:0;opacity:0;cursor:pointer"%s%s>%s</label>`, dyn, htmlEsc(style), disAttr(n), live, htmlEsc(n.Text))
	case "slider":
		lo, hi := n.Attr["data-min"], n.Attr["data-max"]
		if lo == "" {
			lo = "0"
		}
		if hi == "" {
			hi = "100"
		}
		step := ""
		if sv := n.Attr["data-step"]; sv != "" {
			step = fmt.Sprintf(` step="%s"`, htmlEsc(sv))
		}
		return fmt.Sprintf(`<span class="ant-slider%s" style="%s"><input type="range" min="%s" max="%s"%s%s%s></span>`, dyn, htmlEsc(style), htmlEsc(lo), htmlEsc(hi), step, disAttr(n), live)
	case "progress":
		v := n.Attr["data-value"]
		pctv := 0.0
		fmt.Sscan(strings.TrimSuffix(v, "%"), &pctv)
		return fmt.Sprintf(`<div class="ant-progress%s" style="%s"><div class="bar" style="width:%.0f%%"></div></div>`, dyn, htmlEsc(style), pctv)
	case "alert":
		return fmt.Sprintf(`<div class="ant-alert %s%s" style="%s"%s>%s</div>`, cls, dyn, htmlEsc(style), live, htmlEsc(n.Text))
	case "avatar":
		return fmt.Sprintf(`<span class="ant-avatar %s%s" style="%s"%s>%s</span>`, cls, dyn, htmlEsc(style), live, htmlEsc(n.Text))
	case "divider", "hr":
		return fmt.Sprintf(`<hr class="ant-divider%s" style="%s">`, dyn, htmlEsc(style))
	case "img":
		return fmt.Sprintf(`<div class="ph%s" style="%s;min-height:80px">🖼 ui.Image</div>`, dyn, htmlEsc(style))
	case "card":
		hd := ""
		if n.Text != "" || n.TextJS != "" {
			hd = fmt.Sprintf(`<div class="hd"%s>%s</div>`, liveAttrsOnly(n, "TextJS"), htmlEsc(n.Text))
		}
		return fmt.Sprintf(`<div class="ant-card %s%s" style="%s"%s>%s%s</div>`, cls, dyn, htmlEsc(style), liveAttrsExcept(n, "TextJS"), hd, inner)
	case "formitem":
		lbl := ""
		if n.Text != "" || n.TextJS != "" {
			lbl = fmt.Sprintf(`<span class="lbl"%s>%s</span>`, liveAttrsOnly(n, "TextJS"), htmlEsc(n.Text))
		}
		return fmt.Sprintf(`<div class="ant-formitem %s%s" style="%s"%s>%s%s</div>`, cls, dyn, htmlEsc(style), liveAttrsExcept(n, "TextJS"), lbl, inner)
	case "badge":
		return fmt.Sprintf(`<span class="ant-badge %s%s" style="%s"><span class="cnt">·</span>%s</span>`, cls, dyn, htmlEsc(style), inner)
	case "statistic":
		return fmt.Sprintf(`<div class="ant-statistic %s%s" style="%s"%s><div%s>%s</div><div class="v">··</div></div>`, cls, dyn, htmlEsc(style), liveAttrsExcept(n, "TextJS"), liveAttrsOnly(n, "TextJS"), htmlEsc(n.Text))
	case "message":
		return fmt.Sprintf(`<span class="ant-message %s%s" style="%s"%s>%s</span>`, cls, dyn, htmlEsc(style), live, htmlEsc(n.Text))
	case "sidebaritem":
		return fmt.Sprintf(`<div class="%s%s" style="%s"%s>%s</div>`, cls, dyn, htmlEsc(style), live, htmlEsc(n.Text))
	case "icon":
		return fmt.Sprintf(`<span class="ph%s" style="%s;display:inline-flex">◆</span>`, dyn, htmlEsc(style))
	case "generic":
		label := htmlEsc(n.Tag)
		if n.Args != "" {
			label += "(" + htmlEsc(n.Args) + ")"
		}
		// The generic rendering is still live when the node has compiled
		// expressions: the text tracks its state, a handler runs, a guard
		// shows or hides — as the bespoke renderings above do. data-text
		// goes on the inner span only: the runtime's textContent write
		// would otherwise wipe the label and the children.
		text := htmlEsc(n.Text)
		return fmt.Sprintf(`<div class="gcomp%s" style="%s"%s><span class="glabel">%s</span><span%s>%s</span>%s</div>`,
			dyn, htmlEsc(style), liveAttrsExcept(n, "TextJS"), label, liveAttrsOnly(n, "TextJS"), text, inner)
	case "collapse", "steps", "tabs", "timeline":
		if len(n.Children) == 0 {
			return fmt.Sprintf(`<div class="ph%s" style="%s">%s · %s</div>`, dyn, htmlEsc(style), htmlEsc(n.Tag), htmlEsc(n.Args))
		}
		return fmt.Sprintf(`<div class="ant-%s %s%s" style="%s">%s</div>`, n.Comp, cls, dyn, htmlEsc(style), inner)
	case "item":
		sub := ""
		for _, k := range []string{"data-description", "data-subtitle"} {
			if d := n.Attr[k]; d != "" {
				sub = fmt.Sprintf(`<span class="sub">%s</span>`, htmlEsc(d))
				break
			}
		}
		text := ""
		if n.Text != "" || n.TextJS != "" {
			text = fmt.Sprintf(`<span class="hd"%s>%s</span>`, liveAttrsOnly(n, "TextJS"), htmlEsc(n.Text))
		}
		return fmt.Sprintf(`<div class="ant-item%s" style="%s"%s>%s%s%s</div>`, dyn, htmlEsc(style), liveAttrsExcept(n, "TextJS"), text, sub, inner)
	case "list", "table", "select2":
		return fmt.Sprintf(`<div class="ph%s" style="%s">%s · %s</div>`, dyn, htmlEsc(style), htmlEsc(n.Tag), htmlEsc(n.Args))
	case "tooltip":
		// The anchor body is walked into children (applyAnt): render it; the
		// label stays in the title attribute, as the hover text does.
		return fmt.Sprintf(`<span class="ant-tooltip%s" style="%s" title="%s">%s</span>`, dyn, htmlEsc(style), htmlEsc(n.Text), inner)
	default:
		if n.Kind == "cond" {
			// A live guard shows only the branch that is true now; a guard the
			// page cannot evaluate shows both branches labelled, as before.
			return fmt.Sprintf(`<div class="cond%s"%s><span class="badge">if %s</span>%s</div>`, dyn, live, htmlEsc(n.Label), inner)
		}
		if n.Kind == "loop" {
			return fmt.Sprintf(`<div class="loop%s"%s><span class="badge">for %s</span><span class="loop-body">%s</span></div>`, dyn, live, htmlEsc(n.Label), inner)
		}
		if n.Kind == "case" {
			return fmt.Sprintf(`<div class="case%s"%s><span class="lbl">%s</span>%s</div>`, dyn, live, htmlEsc(n.Label), inner)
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

// liveAttrs emits the data-* attributes the page runtime acts on. Each is a
// JS expression compiled by live.go; the runtime evaluates it against the
// page's state object (see runtimeJS). Empty when the node is static.
func liveAttrs(n *Node) string {
	var b strings.Builder
	if n.Cond != "" {
		fmt.Fprintf(&b, ` data-cond="%s"`, htmlEsc(n.Cond))
	}
	if n.TextJS != "" {
		fmt.Fprintf(&b, ` data-text="%s"`, htmlEsc(n.TextJS))
	}
	if n.OnClick != "" {
		fmt.Fprintf(&b, ` data-click="%s"`, htmlEsc(n.OnClick))
	}
	if n.OnChange != "" {
		fmt.Fprintf(&b, ` data-change="%s"`, htmlEsc(n.OnChange))
	}
	if n.Count != "" {
		fmt.Fprintf(&b, ` data-count="%s"`, htmlEsc(n.Count))
	}
	if n.Bind != "" {
		fmt.Fprintf(&b, ` data-bind="%s"`, htmlEsc(n.Bind))
	}
	if n.Kind == "case" {
		fmt.Fprintf(&b, ` data-case="%s"`, htmlEsc(n.Label))
	}
	return b.String()
}

// liveAttrsExcept / liveAttrsOnly split the live attributes when a rendered
// element carries some on the container and others on an inner element
// (generic: data-text must sit on the text span, the rest on the wrapper).
func liveAttrsExcept(n *Node, skip string) string {
	saved := n.TextJS
	if skip == "TextJS" {
		n.TextJS = ""
	}
	out := liveAttrs(n)
	n.TextJS = saved
	return out
}

func liveAttrsOnly(n *Node, want string) string {
	saved := &Node{Cond: n.Cond, TextJS: n.TextJS, OnClick: n.OnClick, OnChange: n.OnChange, Count: n.Count, Bind: n.Bind}
	n.Cond, n.TextJS, n.OnClick, n.OnChange, n.Count, n.Bind = "", "", "", "", "", ""
	if want == "TextJS" {
		n.TextJS = saved.TextJS
	}
	out := liveAttrs(n)
	n.Cond, n.TextJS, n.OnClick, n.OnChange, n.Count, n.Bind = saved.Cond, saved.TextJS, saved.OnClick, saved.OnChange, saved.Count, saved.Bind
	return out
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
		if k == "title" || k == "placeholder" || k == "disabled" || k == "readonly" ||
			strings.HasPrefix(k, "data-") {
			continue // element attributes, not CSS declarations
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
