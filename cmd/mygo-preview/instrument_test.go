package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSiteKeyStableAndDistinct(t *testing.T) {
	a := siteKey(`E:\proj\a.go`, 12)
	b := siteKey(`E:\proj\a.go`, 12)
	if a != b {
		t.Fatalf("siteKey not stable: %d != %d", a, b)
	}
	if a == 0 {
		t.Fatal("siteKey must be non-zero: zero is hostlib's unset key")
	}
	if c := siteKey(`E:\proj\a.go`, 13); c == a {
		t.Fatal("adjacent token sites share a key")
	}
	if d := siteKey(`E:\proj\b.go`, 12); d == a {
		t.Fatal("different files share a key")
	}
}

func TestValidateSiteValue(t *testing.T) {
	cases := []struct {
		site site
		tok  tokItem
		ok   bool
	}{
		{site{Key: 1, Kind: "string", Type: "string"}, tokItem{tok: 9, text: `"新文案"`}, true},
		{site{Key: 1, Kind: "string", Type: "string"}, tokItem{tok: 9, text: `新文案`}, false},
		{site{Key: 2, Kind: "int", Type: "int", Bits: 64}, tokItem{tok: 5, text: "42"}, true},
		{site{Key: 2, Kind: "int", Type: "int8", Bits: 8}, tokItem{tok: 5, text: "200"}, false},
		{site{Key: 2, Kind: "int", Type: "int", Bits: 64}, tokItem{tok: 5, text: "1.5"}, false},
		{site{Key: 3, Kind: "uint", Type: "uint32", Bits: 32, Unsigned: true}, tokItem{tok: 5, text: "4294967295"}, true},
		{site{Key: 3, Kind: "uint", Type: "uint32", Bits: 32, Unsigned: true}, tokItem{tok: 5, text: "4294967296"}, false},
		{site{Key: 4, Kind: "float", Type: "float32", Bits: 32}, tokItem{tok: 6, text: "2.5"}, true},
		{site{Key: 4, Kind: "float", Type: "float32", Bits: 32}, tokItem{tok: 6, text: "abc"}, false},
		{site{Key: 5, Kind: "bool", Type: "bool"}, tokItem{tok: 4, text: "false"}, true},
		{site{Key: 5, Kind: "bool", Type: "bool"}, tokItem{tok: 4, text: "0"}, false},
	}
	for _, c := range cases {
		u, ok := validateSiteValue(c.site, c.tok)
		if ok != c.ok {
			t.Errorf("%s %q: ok=%v want %v", c.site.Kind, c.tok.text, ok, c.ok)
		}
		if ok && u.Key != c.site.Key {
			t.Errorf("key not carried: got %d want %d", u.Key, c.site.Key)
		}
	}
}

// tokenIndex finds the token-stream index of the n-th token with the given
// literal text in src.
func tokenIndex(src []byte, text string) int {
	for i, tok := range scanTokens(src) {
		if tok.text == text {
			return i
		}
	}
	return -1
}

func TestValueOnlyChanges(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "view.go")
	before := []byte("package p\n\nvar _ = f(\"old\")\n// note\n")
	if err := os.WriteFile(path, before, 0o644); err != nil {
		t.Fatal(err)
	}
	idx := tokenIndex(before, `"old"`)
	if idx < 0 {
		t.Fatal("literal token not found")
	}
	g := &gen{
		root: root,
		content: map[string][]byte{
			path: before,
		},
		manifest: map[string]fileSites{
			path: {File: path, Sites: []site{{Key: 77, Token: idx, Kind: "string", Type: "string"}}},
		},
		instrumented: true,
	}

	// Comment-only edit: tokens are identical, so nothing to compile or send.
	if err := os.WriteFile(path, []byte("package p\n\nvar _ = f(\"old\")\n// edited note\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	updates, changed, ok, _ := g.valueOnlyChanges()
	if !ok || changed || len(updates) != 0 {
		t.Fatalf("comment-only edit: updates=%v changed=%v ok=%v", updates, changed, ok)
	}

	// Literal edit at the mapped site: one runtime value, no recompile.
	if err := os.WriteFile(path, []byte("package p\n\nvar _ = f(\"new label\")\n// edited note\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	updates, changed, ok, _ = g.valueOnlyChanges()
	if !ok || !changed || len(updates) != 1 {
		t.Fatalf("literal edit: updates=%v changed=%v ok=%v", updates, changed, ok)
	}
	if updates[0].Key != 77 || updates[0].Kind != "string" || updates[0].S != "new label" {
		t.Fatalf("unexpected update: %+v", updates[0])
	}

	// Structural edit at a token outside the manifest: compile.
	if err := os.WriteFile(path, []byte("package p\n\nvar _ = g(\"new label\", 1)\n// edited note\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, ok, _ := g.valueOnlyChanges(); ok {
		t.Fatal("structural edit reported value-only")
	}
}

// TestValueOnlyChangesWrongKindRejected guards against a token being swapped
// into a site whose compiled type cannot accept it.
func TestValueOnlyChangesWrongKindRejected(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "view.go")
	before := []byte("package p\n\nvar _ = f(\"old\")\n")
	if err := os.WriteFile(path, before, 0o644); err != nil {
		t.Fatal(err)
	}
	idx := tokenIndex(before, `"old"`)
	g := &gen{
		root:         root,
		content:      map[string][]byte{path: before},
		manifest:     map[string]fileSites{path: {File: path, Sites: []site{{Key: 1, Token: idx, Kind: "string", Type: "string"}}}},
		instrumented: true,
	}
	if err := os.WriteFile(path, []byte("package p\n\nvar _ = f(true)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	updates, changed, ok, _ := g.valueOnlyChanges()
	if ok || changed || len(updates) != 0 {
		t.Fatalf("wrong-kind change accepted as hot update: ok=%v changed=%v updates=%v", ok, changed, updates)
	}
}

// TestPvHelperCompiles checks the generated helper is parseable Go with the
// requested package name and host import path.
func TestPvHelperCompiles(t *testing.T) {
	g := &gen{hostPkg: "example.com/hostlib"}
	h := g.pvHelperSource("gallery")
	for _, want := range []string{"package gallery", `host "example.com/hostlib"`, "func __mygoPVS(", "func __mygoPVB("} {
		if !strings.Contains(h, want) {
			t.Errorf("helper missing %q:\n%s", want, h)
		}
	}
}

func TestOneShotFunctionsAreNotInstrumented(t *testing.T) {
	const source = `package p
type App struct{ N string }
func NewApp() *App { return &App{N: "init"} }
func helper() string { return "helper" }
func (a *App) View() { println("view") }
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "view.go", source, 0)
	if err != nil {
		t.Fatal(err)
	}
	info := &types.Info{
		Types: map[ast.Expr]types.TypeAndValue{},
		Defs:  map[*ast.Ident]types.Object{},
		Uses:  map[*ast.Ident]types.Object{},
	}
	if _, err := new(types.Config).Check("p", fset, []*ast.File{file}, info); err != nil {
		t.Fatal(err)
	}
	skip := oneShotFunctions([]*ast.File{file}, info)
	if len(skip) != 2 {
		t.Fatalf("one-shot functions = %d, want NewApp and helper: %v", len(skip), skip)
	}
	sites := collectSites(fset, file, []byte(source), info, "p", skip, types.SizesFor("gc", "amd64"))
	if len(sites) != 1 || !strings.Contains(sites[0].repl, "view") {
		t.Fatalf("sites = %#v, want only the View literal", sites)
	}
}

func TestCommentDirectivesForceCompile(t *testing.T) {
	a := []byte("//go:build linux\n\npackage p\n")
	b := []byte("//go:build windows\n\npackage p\n")
	if sameBuildDirectives(a, b) {
		t.Fatal("changed go:build directive treated as an ordinary comment")
	}
	if !sameBuildDirectives([]byte("// note\npackage p\n"), []byte("// other\npackage p\n")) {
		t.Fatal("ordinary comment change forced a compile")
	}
	// Same text, moved after package: build constraints are no longer active.
	if sameBuildDirectives([]byte("//go:build linux\n\npackage p\n"), []byte("package p\n\n//go:build linux\n")) {
		t.Fatal("directive position change treated as an ordinary comment")
	}
}

type testPkgImporter map[string]*types.Package

func (m testPkgImporter) Import(path string) (*types.Package, error) {
	if p := m[path]; p != nil {
		return p, nil
	}
	return nil, fmt.Errorf("test importer: no %s", path)
}

func checkTestPackage(t *testing.T, path, src string, imports map[string]*types.Package) (*ast.File, *types.Info, *types.Package) {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path+".go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	info := &types.Info{
		Types:     map[ast.Expr]types.TypeAndValue{},
		Defs:      map[*ast.Ident]types.Object{},
		Uses:      map[*ast.Ident]types.Object{},
		Implicits: map[ast.Node]types.Object{},
	}
	p, err := (&types.Config{Importer: testPkgImporter(imports)}).Check(path, fset, []*ast.File{f}, info)
	if err != nil {
		t.Fatal(err)
	}
	return f, info, p
}

func testDeclFunc(t *testing.T, file *ast.File, info *types.Info, name string) *types.Func {
	t.Helper()
	for _, d := range file.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok && fd.Name.Name == name {
			return info.Defs[fd.Name].(*types.Func)
		}
	}
	t.Fatalf("no func %s", name)
	return nil
}

// A cross-package initializer (main -> bootstrap.Init -> helper through a
// function value) must poison its callees before any package collects sites.
func TestOneShotPropagationAcrossPackagesAndValues(t *testing.T) {
	qfile, qinfo, qpkg := checkTestPackage(t, "example/q", `package q
func Init() { fn := helper; fn() }
func helper() { println("initializer") }
`, nil)
	pfile, pinfo, _ := checkTestPackage(t, "example/p", `package p
import "example/q"
func main() { q.Init() }
`, map[string]*types.Package{"example/q": qpkg})
	skip := oneShotFunctionNames([]oneShotUnit{
		{files: []*ast.File{pfile}, info: pinfo},
		{files: []*ast.File{qfile}, info: qinfo},
	})
	for _, want := range []struct {
		file *ast.File
		info *types.Info
		name string
	}{{pfile, pinfo, "main"}, {qfile, qinfo, "Init"}, {qfile, qinfo, "helper"}} {
		fn := testDeclFunc(t, want.file, want.info, want.name)
		if !skip[fn.FullName()] {
			t.Errorf("%s was not marked initialization-only (skip=%v)", fn.FullName(), skip)
		}
	}
}

func TestMultipleInitFunctionsAreAllScanned(t *testing.T) {
	file, info, _ := checkTestPackage(t, "example/multi", `package multi
func init() { helper() }
func init() { helper2() }
func helper() { println("one") }
func helper2() { println("two") }
`, nil)
	skip := oneShotFunctionNames([]oneShotUnit{{files: []*ast.File{file}, info: info, path: "example/multi"}})
	for _, name := range []string{"helper", "helper2"} {
		if !skip[testDeclFunc(t, file, info, name).FullName()] {
			t.Errorf("helper called only from a later init was not marked: %s (%v)", name, skip)
		}
	}
}

func TestNamedFunctionValueInitializerIsNotHot(t *testing.T) {
	file, info, _ := checkTestPackage(t, "example/namedfn", `package namedfn
type Step func()
func init() { var fn Step = helper; fn() }
func helper() { println("initial") }
`, nil)
	skip := oneShotFunctionNames([]oneShotUnit{{files: []*ast.File{file}, info: info, path: "example/namedfn"}})
	if !skip[testDeclFunc(t, file, info, "helper").FullName()] {
		t.Errorf("helper called through a named function type was not marked: %v", skip)
	}
}

// analyzePackage must populate types.Info.Defs: oneShotFunctions depends on
// it, and a manually prepared map in an older test hid the missing production
// initialization.
func TestAnalyzePackagePopulatesDefs(t *testing.T) {
	dir := t.TempDir()
	src := `package p
type App struct{ N string }
func NewApp() *App { return &App{N: "init"} }
func helper() string { return "helper" }
func (a *App) View() { println("view") }
`
	path := filepath.Join(dir, "view.go")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	g := &gen{root: dir, dir: dir}
	units, ok := g.analyzePackage(listPkg{ImportPath: "p", Dir: dir, GoFiles: []string{"view.go"}}, nil)
	if !ok || len(units) == 0 {
		t.Fatalf("analyzePackage ok=%v units=%d", ok, len(units))
	}
	u := units[0]
	for _, d := range u.astFile.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok && fd.Body != nil {
			if _, ok := u.info.Defs[fd.Name].(*types.Func); !ok {
				t.Fatalf("production type info has no Defs entry for %s", fd.Name.Name)
			}
		}
	}
	skip := oneShotFunctionNames([]oneShotUnit{{files: u.analysis.files, info: u.info}})
	for _, name := range []string{"NewApp", "helper"} {
		if !skip[testDeclFunc(t, u.astFile, u.info, name).FullName()] {
			t.Errorf("%s not marked initialization-only", name)
		}
	}
}
