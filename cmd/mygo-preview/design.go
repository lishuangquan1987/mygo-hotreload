package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/lishuangquan1987/mygo-hotreload/design"
)

// runDesign serves the view interpreted straight from source: no compile at
// all, so an edit shows up as fast as the browser can reload. It understands
// the declarative subset of mygo's API (ui.* constructors, style attributes,
// literals, loops over literal slices) and stops at anything dynamic.
//
// This is the "geometry while you design" path. For a real app — any project
// that builds its UI through a component library — use the compiled host: it
// renders the true widget tree and every interaction works.
func runDesign(cfg *config, p *project) {
	theme := cfg.theme
	if theme == "" {
		theme = filepath.Join(cfg.root, "theme.json")
	}
	fmt.Printf("mygo-preview (design mode): %s\n  view: %s — interpreted, no build\n",
		relTo(cfg.root, p.pkgDir), p.view.String())

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(rw http.ResponseWriter, r *http.Request) {
		res, err := design.Parse(p.pkgDir, p.view.Name, readThemeMap(theme))
		if err != nil {
			rw.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprintf(rw, `<html><body style="background:#1a1014;color:#ff8a8a;font:14px ui-monospace,monospace;padding:24px"><h2>design parse error</h2><pre>%s</pre></body></html>`, htmlEscape(err.Error()))
			return
		}
		for _, d := range res.Diags {
			log.Printf("design: %s", d)
		}
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		rw.Header().Set("Cache-Control", "no-store")
		page := res.HTML("mygo preview · " + p.view.String())
		// Reload the page whenever a watched file changes: the interpreter
		// re-runs on each request, so a refresh is all an edit needs.
		page = strings.Replace(page, "</body>",
			`<script>let v0=0;setInterval(async()=>{try{const r=await fetch("/api/version");const j=await r.json();if(v0===0){v0=j.v}else if(j.v!==v0){location.reload()}}catch(e){}},600)</script></body>`, 1)
		rw.Write([]byte(page))
	})
	mux.HandleFunc("/api/version", func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(rw, `{"v":%d}`, sourceVersion(cfg.root))
	})
	if cfg.open {
		go openBrowser("http://" + cfg.addr)
	}
	log.Printf("mygo design preview on http://%s (view %s)", cfg.addr, p.view.String())
	if err := http.ListenAndServe(cfg.addr, mux); err != nil {
		fatal("%v", err)
	}
}

func htmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// readThemeMap parses the theme JSON into a generic map for the interpreter.
func readThemeMap(path string) map[string]any {
	m := map[string]any{}
	if b, err := os.ReadFile(path); err == nil {
		json.Unmarshal(b, &m)
	}
	return m
}

// sourceVersion turns the watched files into a stable number the browser
// reloads on when it changes. Files are read and hashed, not stat'ed: on
// NTFS a same-length overwrite can leave ModTime where it was — exactly the
// edit design mode exists to show — so mtime cannot be trusted to detect
// anything. The files are already read on every request by the interpreter,
// so reading them here is no extra cost class.
func sourceVersion(root string) int64 {
	var h int64
	for _, f := range watchFiles(root) {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		// FNV-1a per file, folded into one accumulator: cheap, order-independent
		// within one file's content, and it changes whenever any byte does.
		for _, c := range b {
			h = (h ^ int64(c)) * 1099511628211
		}
		h += int64(len(b)) // distinguish empty from absent
	}
	return h
}
