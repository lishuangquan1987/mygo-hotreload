package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const viewShapesSrc = `package main

import (
	u "github.com/egoist/mygo/ui"
)

type App struct{}

func Basic() { u.Text("x") }
func WithCtx(c *u.Context) { u.Text(c, "x") }
func Builder() u.Element { return u.Text("x") }
func CtxBuilder(c *u.Context) u.Element { return u.Text(c, "x") }
func Start(c *u.Context) error { return nil }
func Reset() {}
func (a *App) View() {}
func (a *App) ViewCtx(c *u.Context) {}
func (a *App) Other() {}
`

func parseTestFile(t *testing.T, src string) (*ast.File, map[string]*ast.FuncDecl) {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "view.go", src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	fns := map[string]*ast.FuncDecl{}
	for _, d := range f.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok {
			fns[fn.Name.Name] = fn
		}
	}
	return f, fns
}

func TestViewInfoSignaturesAndAliases(t *testing.T) {
	f, fns := parseTestFile(t, viewShapesSrc)
	want := map[string]bool{
		"Basic": true, "WithCtx": true, "Builder": true, "CtxBuilder": true,
		"Start": false, "Reset": false, "View": true, "ViewCtx": false, "Other": false,
	}
	for name, ok := range want {
		v, valid := viewInfoFor(f, fns[name])
		if valid != ok {
			t.Errorf("viewInfoFor(%s) valid=%v (%+v), want %v", name, valid, v, ok)
		}
		if valid && strings.HasSuffix(name, "Ctx") && !v.UsesContext {
			t.Errorf("%s: UsesContext=false, want true", name)
		}
	}
}

func TestAllViewsIncludesV1MethodAndSkipsHelpers(t *testing.T) {
	f, _ := parseTestFile(t, viewShapesSrc)
	p := &project{view: viewInfo{Kind: "method", Name: "View", Recv: "App"}}
	views := p.allViews([]parsedFile{{file: f, name: "view.go"}})
	got := map[string]bool{}
	for _, v := range views {
		got[v.Kind+"/"+v.Name] = true
	}
	for _, key := range []string{"func/Basic", "func/WithCtx", "func/Builder", "func/CtxBuilder", "method/View"} {
		if !got[key] {
			t.Errorf("allViews missing %s; got %v", key, got)
		}
	}
	if got["func/Reset"] || got["func/Start"] {
		t.Errorf("allViews registered an action signature: %v", got)
	}
}

func TestAllViewsFindsV1NoArgViewMethod(t *testing.T) {
	f, fns := parseTestFile(t, `package main
import "github.com/egoist/mygo/ui"
type App struct{}
func (a *App) View() { ui.Text("x") }
`)
	v, ok := viewInfoFor(f, fns["View"])
	if !ok || v.Kind != "method" || v.UsesContext {
		t.Fatalf("v1 no-arg View method must be a valid method view: %+v ok=%v", v, ok)
	}
}

func TestCollectCrossViewsRegistersPlainFunctions(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/app\n\ngo 1.27\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	self := filepath.Join(root, "mainpkg")
	other := filepath.Join(root, "samples", "button")
	for _, d := range []string{self, other} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	src := `package button
import "github.com/egoist/mygo/ui"
func Basic() { ui.Text("x") }
func WithCtx(c *ui.Context) { ui.Text(c, "x") }
func Builder() ui.Element { return ui.Text("x") }
func Start() error { return nil }
`
	if err := os.WriteFile(filepath.Join(other, "demo.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	views := collectCrossViews(root, "example.com/app", self)
	got := map[string]bool{}
	for _, v := range views {
		got[v.Name] = true
	}
	for _, name := range []string{"button.Basic", "button.WithCtx", "button.Builder"} {
		if !got[name] {
			t.Errorf("cross views missing %s; got %v", name, got)
		}
	}
	if got["button.Start"] {
		t.Error("error-returning Start() registered as a view")
	}
}

func TestFindCtorRequiresNoParameters(t *testing.T) {
	files := []parsedFile{{file: mustParse(t, `package main
type App struct{}
func NewApp(cfg int) *App { return &App{} }
func (a *App) View() {}
`)}}
	if ctor := findCtor(files, "App"); ctor != "" {
		t.Fatalf("findCtor selected a parameterized constructor %q", ctor)
	}
}

func mustParse(t *testing.T, src string) *ast.File {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "x.go", src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestBuildConstraintUsesGoBuildMatching(t *testing.T) {
	dir := t.TempDir()
	write := func(name, src string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	desktop := write("webhash_other.go", "//go:build !wasm\n\npackage p\n")
	wasm := write("webhash_wasm.go", "//go:build js && wasm\n\npackage p\n")
	ignored := write("ignored.go", "//go:build ignore\n\npackage p\n")
	if skippedByTag(desktop) {
		t.Error("//go:build !wasm must be included on this desktop host")
	}
	if !skippedByTag(wasm) {
		t.Error("//go:build js && wasm must be excluded on this host")
	}
	if !skippedByTag(ignored) {
		t.Error("//go:build ignore must be excluded")
	}
}

func TestTransformMainKeepsConfigLoadAndSanitizesErrorBranch(t *testing.T) {
	src := `package main
import "log"
func loadConfig() error { return nil }
func main() {
	if err := loadConfig(); err != nil {
		log.Fatal(err)
	}
	app, err := NewApp()
	if err != nil {
		log.Fatal(err)
	}
	app.Run()
}
func NewApp() (*App, error) { return &App{}, nil }
type App struct{}
func (a *App) Run() {}
`
	out, info, err := transformMain([]byte(src), "main.go")
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if _, err := parser.ParseFile(token.NewFileSet(), "main.go", got, 0); err != nil {
		t.Fatalf("transformed source does not parse: %v\n%s", err, got)
	}
	if !strings.Contains(got, "loadConfig()") {
		t.Errorf("config loading was dropped with the fatal branch:\n%s", got)
	}
	if strings.Contains(got, "log.Fatal") || strings.Contains(got, "app.Run()") {
		t.Errorf("blocking/fatal calls survived:\n%s", got)
	}
	if !strings.Contains(got, "_, err := NewApp()") {
		t.Errorf("unused multi-assignment target was not blanked:\n%s", got)
	}
	if info.Dropped < 2 {
		t.Errorf("Dropped = %d, want >=2", info.Dropped)
	}
}

func TestTransformMainRecognisesAliasedMygoOsAndLog(t *testing.T) {
	src := `package main
import (
	m "github.com/egoist/mygo"
	l "log"
	o "os"
)
func load() error { return nil }
func main() {
	if err := load(); err != nil {
		l.Fatal(err)
	}
	o.Exit(1)
	m.App.WhenReady(func() {})
	if err := m.App.Run(); err != nil {
		l.Fatal(err)
	}
}
`
	out, info, err := transformMain([]byte(src), "main.go")
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if _, err := parser.ParseFile(token.NewFileSet(), "main.go", got, 0); err != nil {
		t.Fatalf("transformed source does not parse: %v\n%s", err, got)
	}
	for _, forbidden := range []string{"l.Fatal", "o.Exit", "m.App.Run"} {
		if strings.Contains(got, forbidden) {
			t.Errorf("%s survived aliased neutralisation:\n%s", forbidden, got)
		}
	}
	if !strings.Contains(got, "load()") || info.Dropped < 2 {
		t.Errorf("init was dropped or count wrong (dropped=%d):\n%s", info.Dropped, got)
	}
}

func TestOneShotReachabilitySeesCompositeAndInterfaceTargets(t *testing.T) {
	file, info, _ := checkTestPackage(t, "example/indirect", `package indirect
type box struct{ fn func() }
type runner interface{ Run() }
type impl struct{}
func (impl) Run() { println("from package var") }
func init() {
	b := box{fn: helper}
	b.fn()
	hs := []func(){helper2}
	hs[0]()
}
func helper() { println("only once") }
func helper2() { println("also once") }
func View() { println("view stays live") }
var _ = func() int {
	var r runner = impl{}
	r.Run()
	return 0
}()
`, nil)
	skip := oneShotFunctionNames([]oneShotUnit{{files: []*ast.File{file}, info: info, path: "example/indirect"}})
	for _, name := range []string{"helper", "helper2", "Run"} {
		fn := testDeclFunc(t, file, info, name)
		if !skip[fn.FullName()] {
			t.Errorf("%s reached through an indirect one-shot call was not marked (skip=%v)", name, skip)
		}
	}
	if view := testDeclFunc(t, file, info, "View"); skip[view.FullName()] {
		t.Error("unreferenced func() view was marked one-shot just because it has the same signature")
	}
}
