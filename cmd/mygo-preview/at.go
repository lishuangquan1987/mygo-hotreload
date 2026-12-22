package main

// at.go: `mygo-preview -at FILE -line N` — the editor-integration command.
//
// The designer's cursor is inside some view function; this resolves which one
// and asks the running preview to switch to it in-process (POST /api/view).
// Nothing is compiled: the command is fast enough to bind to a key in Zed
// (alt-p with .zed/tasks.json, see README).
//
// Resolution walks the file's AST for the innermost FuncDecl containing the
// line, then matches it against the names the generated entry registered in
// Options.Views: a bare function name ("Basic") or a method ("Recv.View").

import (
	"crypto/sha1"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// runAt switches the running preview of the module that owns file to the view
// containing line. The preview is located through that module's
// .mygopreview/session.json, exactly as an editor plugin would.
func runAt(file string, line int) {
	if line <= 0 {
		fatal("-at needs -line (the cursor line in the editor)")
	}
	abs, err := filepath.Abs(file)
	if err != nil {
		fatal("resolve %s: %v", file, err)
	}
	root, _, err := moduleOf(filepath.Dir(abs))
	if err != nil {
		fatal("%v", err)
	}

	name, err := viewAt(abs, line)
	if err != nil {
		fatal("%v", err)
	}

	sessionPath := filepath.Join(root, ".mygopreview", "session.json")
	b, err := os.ReadFile(sessionPath)
	if err != nil {
		fatal("no preview is running for %s (start it first): %v", root, err)
	}
	var s struct {
		URL string `json:"url"`
	}
	if json.Unmarshal(b, &s) != nil || s.URL == "" {
		fatal("%s has no usable url", sessionPath)
	}

	// Try the registration matching this file's package first, then the bare
	// name fallback for a single-package preview. Putting the bare name first
	// made a two-package preview silently switch to another package's
	// same-named view.
	stem := pathIdent(filepath.Dir(abs))
	candidates := []string{stem + "." + name, name}
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		candidates = []string{name, name[i+1:]} // Recv.View, then bare fallback
	} else {
		// Mirrors collectCrossViews' collision suffix for two packages that
		// sanitise to the same identifier (foo-bar / foo_bar).
		sum := sha1.Sum([]byte(filepath.ToSlash(filepath.Dir(abs))))
		candidates = []string{
			stem + "." + name,
			fmt.Sprintf("%s_%x.%s", stem, sum[:3], name),
			name,
		}
	}
	var lastErr string
	for _, cand := range candidates {
		ms, errStr, ok := trySwitch(s.URL, cand)
		if ok {
			fmt.Printf("previewing %s (%.0fms)\n", cand, ms)
			return
		}
		lastErr = fmt.Sprintf("%s: %s", cand, errStr)
	}
	// None registered: the running app may navigate by label instead (its own
	// sidebar), so try the coordinate-free click before giving up.
	if err := clickLabel(s.URL, name); err == nil {
		fmt.Printf("previewing %s (navigated by label)\n", name)
		return
	}
	fatal("no view named %s (or %s) is registered: %s", candidates[0], candidates[1], lastErr)
}

// trySwitch POSTs /api/view and reports whether the host accepted the name.
func trySwitch(base, name string) (ms float64, errStr string, ok bool) {
	body, _ := json.Marshal(map[string]string{"name": name})
	resp, err := httpClient.Post(strings.TrimSuffix(base, "/")+"/api/view", "application/json", strings.NewReader(string(body)))
	if err != nil {
		return 0, err.Error(), false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Sprintf("the preview answered HTTP %d", resp.StatusCode), false
	}
	var out struct {
		OK  bool    `json:"ok"`
		MS  float64 `json:"ms"`
		Err string  `json:"err"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return 0, fmt.Sprintf("invalid /api/view response: %v", err), false
	}
	if out.Err != "" {
		return out.MS, out.Err, false
	}
	if !out.OK {
		return out.MS, "the preview did not confirm the view switch", false
	}
	return out.MS, "", true
}

// clickLabel asks the running preview to click the element labelled label —
// the coordinate-free navigation channel the host already implements
// (scroll-to-find included). It is the fallback for views that live in other
// packages than the one the preview was started for.
func clickLabel(base, label string) error {
	body, _ := json.Marshal(map[string]string{"text": label})
	resp, err := httpClient.Post(strings.TrimSuffix(base, "/")+"/api/click", "application/json", strings.NewReader(string(body)))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the preview answered HTTP %d", resp.StatusCode)
	}
	var out struct {
		OK bool `json:"ok"`
	}
	if json.NewDecoder(resp.Body).Decode(&out) != nil || !out.OK {
		return fmt.Errorf("no element labelled %q is reachable", label)
	}
	return nil
}

// viewAt finds the view identifier for the function containing line in file.
// The identifier matches what the generated entry registers: the bare
// function name for package functions, "Recv.View" for methods.
func viewAt(file string, line int) (string, error) {
	fset := token.NewFileSet()
	af, err := parser.ParseFile(fset, file, nil, parser.SkipObjectResolution)
	if err != nil {
		return "", fmt.Errorf("parse %s: %w", filepath.Base(file), err)
	}
	// The innermost declaration wins: a file may declare small helper views
	// next to the page function the cursor is really in.
	var best *ast.FuncDecl
	bestStart := -1
	for _, d := range af.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		start := fset.Position(fn.Pos()).Line
		end := fset.Position(fn.End()).Line
		if line >= start && line <= end && start > bestStart {
			best, bestStart = fn, start
		}
	}
	if best == nil {
		return "", fmt.Errorf("line %d of %s is not inside a function; put the cursor inside a view function", line, filepath.Base(file))
	}
	if best.Recv != nil && len(best.Recv.List) > 0 {
		recv := typeName(best.Recv.List[0].Type)
		return recv + "." + best.Name.Name, nil
	}
	return best.Name.Name, nil
}
