// Command shim monomorphizes the generic state API so an interpreting engine
// (ixgo) can call it.
//
// The interpreted view code calls ui.Local[T](c, key, init) 296 times with 21
// distinct T. A native package cannot export a generic function — the binding
// table holds reflect values, and ui.Local has no single concrete type — so
// those calls are `undefined: ui.Local` once the view is interpreted.
//
// This tool closes the gap without touching the project:
//
//	shim -project DIR -out DIR
//	  · scans the view packages for ui.Local calls (go/types knows each T),
//	  · writes a native package `uishim` with one concrete wrapper per T,
//	  · copies the project's sources to -out, rewriting ui.Local(…) into
//	    uishim.LocalNN(…) and adding the import.
//
// The copy is what gets interpreted; the project stays untouched. Types the
// native side cannot name (a type declared in the interpreted package) are
// reported and skipped — those call sites keep failing, which is the honest
// signal that a page needs a different approach.
package main

import (
	"flag"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/tools/go/ast/astutil"
	"golang.org/x/tools/go/packages"
)

type site struct {
	file    string // absolute path
	start   int    // byte offset of the replaced text
	end     int    // byte offset one past it
	typ     types.Type
	typText string // as written in the shim package
	shim    string // LocalNN for a call, AliasNN for a generic type
	local   bool   // T is declared in the interpreted package: no shim possible
	isType  bool   // an instantiation of a generic type rather than a call
}

func main() {
	project := flag.String("project", "", "app module directory")
	out := flag.String("out", "", "output directory (the rewritten copy)")
	shimPkg := flag.String("shim", "uishim", "import path of the generated native package")
	shimDir := flag.String("shimdir", "", "where to write the native shim package")
	flag.Parse()
	if *project == "" || *out == "" || *shimDir == "" {
		flag.Usage()
		os.Exit(2)
	}

	sites, deps := scan(*project)
	if len(sites) == 0 {
		fmt.Println("no ui.Local call sites found")
		return
	}

	// Name the shims: a generic *function* gets a wrapper, a generic *type*
	// gets an alias. The same type can need both, so they are numbered apart.
	funcName := map[string]string{}  // T (as written) -> LocalNN
	aliasName := map[string]string{} // T (as written) -> AliasNN
	var funcTypes, aliasTypes []string
	for _, s := range sites {
		if s.local {
			continue
		}
		if s.isType {
			if _, ok := aliasName[s.typText]; !ok {
				aliasName[s.typText] = fmt.Sprintf("Alias%02d", len(aliasTypes)+1)
				aliasTypes = append(aliasTypes, s.typText)
			}
			continue
		}
		if _, ok := funcName[s.typText]; !ok {
			funcName[s.typText] = fmt.Sprintf("Local%02d", len(funcTypes)+1)
			funcTypes = append(funcTypes, s.typText)
		}
	}
	for i := range sites {
		if sites[i].local {
			continue
		}
		if sites[i].isType {
			sites[i].shim = aliasName[sites[i].typText]
		} else {
			sites[i].shim = funcName[sites[i].typText]
		}
	}

	writeShim(*shimDir, *shimPkg, funcTypes, aliasTypes, funcName, aliasName, deps)
	copyProject(*project, *out, sites, *shimPkg)

	skipped := 0
	for _, s := range sites {
		if s.local {
			skipped++
		}
	}
	fmt.Printf("sites: %d · %d func types · %d type aliases · %d app-local skipped\n",
		len(sites), len(funcTypes), len(aliasTypes), skipped)
}

// scan finds the ui.Local calls and the import closure of the native types.
func scan(project string) ([]site, map[string]string) {
	cfg := &packages.Config{
		Mode: packages.NeedName | packages.NeedSyntax | packages.NeedTypes |
			packages.NeedTypesInfo | packages.NeedDeps | packages.NeedImports,
		Dir: project,
	}
	pkgs, err := packages.Load(cfg, "./gallery", "./samples/...")
	if err != nil {
		panic(err)
	}

	deps := map[string]string{} // import path -> package name (for the shim)
	var sites []site
	for _, p := range pkgs {
		for _, f := range p.Syntax {
			ast.Inspect(f, func(n ast.Node) bool {
				if idx, ok := n.(*ast.IndexListExpr); ok {
					sites = appendIndex(sites, &deps, p, idx, idx.Pos(), idx.End())
					return true
				}
				if idx, ok := n.(*ast.IndexExpr); ok {
					sites = appendIndex(sites, &deps, p, idx, idx.Pos(), idx.End())
					return true
				}
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "Local" {
					return true
				}
				fn, ok := p.TypesInfo.Uses[sel.Sel].(*types.Func)
				if !ok || fn.Pkg() == nil || fn.Pkg().Path() != "github.com/egoist/mygo/ui" {
					return true
				}
				inst, ok := p.TypesInfo.Instances[sel.Sel]
				if !ok || inst.TypeArgs.Len() == 0 {
					return true
				}
				t := inst.TypeArgs.At(0)
				// The shim lives outside the interpreted module, so it can only
				// name types from packages that are compiled (bound natively).
				local := false
				var qual types.Qualifier = func(pkg *types.Package) string {
					if pkg.Path() == p.Types.Path() {
						local = true
						return pkg.Name()
					}
					deps[pkg.Path()] = pkg.Name()
					return pkg.Name()
				}
				pos := p.Fset.Position(sel.Pos())
				endPos := p.Fset.Position(call.Fun.End()) // covers ui.Local[T](…)
				sites = append(sites, site{
					file: pos.Filename, start: pos.Offset, end: endPos.Offset,
					typ: t, typText: types.TypeString(t, qual), local: local,
				})
				return true
			})
		}
	}
	sort.Slice(sites, func(i, j int) bool {
		if sites[i].file != sites[j].file {
			return sites[i].file < sites[j].file
		}
		return sites[i].start < sites[j].start
	})
	return sites, deps
}

// appendIndex records an instantiation of a generic type from a native package
// (ui.Selection[int] …): the interpreted side cannot name it, an alias can.
func appendIndex(sites []site, deps *map[string]string, p *packages.Package, idx ast.Expr, from, to token.Pos) []site {
	tv, ok := p.TypesInfo.Types[idx]
	if !ok || tv.Type == nil {
		return sites
	}
	named, ok := tv.Type.(*types.Named)
	if !ok || named.Obj().Pkg() == nil || named.Obj().Pkg().Path() == p.Types.Path() {
		return sites
	}
	if named.TypeArgs().Len() == 0 || named.Origin().TypeParams().Len() == 0 {
		return sites
	}
	local := false
	var qual types.Qualifier = func(pkg *types.Package) string {
		if pkg.Path() == p.Types.Path() {
			local = true
			return pkg.Name()
		}
		(*deps)[pkg.Path()] = pkg.Name()
		return pkg.Name()
	}
	start := p.Fset.Position(from)
	end := p.Fset.Position(to)
	return append(sites, site{
		file: start.Filename, start: start.Offset, end: end.Offset,
		typ: named, typText: types.TypeString(named, qual), local: local, isType: true,
	})
}

// writeShim emits the native package: one wrapper per concrete type.
func writeShim(dir, importPath string, funcTypes, aliasTypes []string, funcName, aliasName map[string]string, deps map[string]string) {
	var b strings.Builder
	b.WriteString("// Code generated by scripts/ixgo-spike/shim. DO NOT EDIT.\n\n")
	fmt.Fprintf(&b, "// Package %s wraps the generic state API for interpreted callers:\n", filepath.Base(importPath))
	b.WriteString("// a native package cannot export ui.Local[T], so each concrete type gets\n")
	b.WriteString("// its own ordinary function.\npackage " + filepath.Base(importPath) + "\n\n")

	b.WriteString("import (\n")
	b.WriteString("\t\"github.com/egoist/mygo/ui\"\n")
	var paths []string
	for path := range deps {
		if path == "github.com/egoist/mygo/ui" {
			continue // already imported for ui.Local / ui.Element
		}
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		fmt.Fprintf(&b, "\t%s %q\n", deps[path], path)
	}
	b.WriteString(")\n\n")

	for _, t := range aliasTypes {
		fmt.Fprintf(&b, "// %s names %s for interpreted code.\n", aliasName[t], t)
		fmt.Fprintf(&b, "type %s = %s\n\n", aliasName[t], t)
	}
	for _, t := range funcTypes {
		fmt.Fprintf(&b, "// %s instantiates ui.Local for %s.\n", funcName[t], t)
		fmt.Fprintf(&b, "func %s(e ui.Element, key any, init func() %s) *%s {\n", funcName[t], t, t)
		fmt.Fprintf(&b, "\treturn ui.Local[%s](e, key, init)\n}\n\n", t)
	}

	src, err := format.Source([]byte(b.String()))
	if err != nil {
		os.WriteFile(filepath.Join(dir, "shim.broken.go"), []byte(b.String()), 0o644)
		panic(fmt.Sprintf("shim package does not compile: %v", err))
	}
	os.MkdirAll(dir, 0o755)
	if err := os.WriteFile(filepath.Join(dir, "shim.go"), src, 0o644); err != nil {
		panic(err)
	}
}

// copyProject copies the module and rewrites the ui.Local calls in the copy.
func copyProject(project, out string, sites []site, shimImport string) {
	if err := os.RemoveAll(out); err != nil {
		panic(err)
	}
	byFile := map[string][]site{}
	for _, s := range sites {
		byFile[s.file] = append(byFile[s.file], s)
	}

	err := filepath.WalkDir(project, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(project, path)
		if strings.HasPrefix(rel, ".git") || strings.HasPrefix(rel, ".mygopreview") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		dst := filepath.Join(out, rel)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		if !strings.HasSuffix(path, ".go") {
			if strings.HasSuffix(path, ".mod") || strings.HasSuffix(path, ".sum") {
				b, e := os.ReadFile(path)
				if e != nil {
					return e
				}
				return os.WriteFile(dst, b, 0o644)
			}
			return nil
		}
		src, e := os.ReadFile(path)
		if e != nil {
			return e
		}
		if ss, ok := byFile[path]; ok && len(ss) > 0 {
			src, e = rewrite(src, ss, shimImport)
			if e != nil {
				return fmt.Errorf("%s: %w", rel, e)
			}
		}
		return os.WriteFile(dst, src, 0o644)
	})
	if err != nil {
		panic(err)
	}
}

// rewrite replaces each ui.Local selector with its shim, last call first so the
// byte offsets stay valid, then adds the import.
func rewrite(src []byte, sites []site, shimImport string) ([]byte, error) {
	out := append([]byte(nil), src...)
	for i := len(sites) - 1; i >= 0; i-- {
		s := sites[i]
		if s.local {
			continue // left as is: the page will report undefined
		}
		out = append(out[:s.start], append([]byte(filepath.Base(shimImport)+"."+s.shim), out[s.end:]...)...)
	}

	fset := token.NewFileSet()
	f, err := parseAndAddImport(out, fset, shimImport)
	if err != nil {
		return nil, err
	}
	return f, nil
}

// parseAndAddImport adds the shim import, then prints the file back.
func parseAndAddImport(src []byte, fset *token.FileSet, importPath string) ([]byte, error) {
	f, err := parser.ParseFile(fset, "x.go", src, parser.ParseComments)
	if err != nil {
		return nil, err
	}
	astutil.AddNamedImport(fset, f, filepath.Base(importPath), importPath)

	var buf strings.Builder
	if err := format.Node(&buf, fset, f); err != nil {
		return nil, err
	}
	return []byte(buf.String()), nil
}
