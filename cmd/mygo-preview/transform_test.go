package main

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const galleryLike = `package main

import (
	"log"

	"github.com/egoist/mygo"
	_ "github.com/egoist/mygo/locales/zh-Hans"
	"github.com/egoist/mygo/ui"

	samples "example.com/app/samples"
)

var version = "dev"

func main() {
	log.Printf("Gallery %s", version)
	mygo.App.SetLocale("zh-Hans")
	samples.Register(samples.Demo())
	g := NewApp()
	mygo.App.WhenReady(func() {
		mygo.NewWindow(mygo.WindowOptions{
			Title:  "Demo Gallery " + version,
			Width:  1280,
			Height: 800,
			Content: ui.View(g.View),
		})
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

func NewApp() *app { return &app{} }

type app struct{}

func (a *app) View(c *ui.Context) {}
`

func TestTransformMain(t *testing.T) {
	out, info, err := transformMain([]byte(galleryLike), "main.go")
	if err != nil {
		t.Fatalf("transform: %v", err)
	}
	src := string(out)

	// Still valid Go, and still a package main.
	fset := token.NewFileSet()
	if _, err := parser.ParseFile(fset, "main.go", src, 0); err != nil {
		t.Fatalf("generated source does not parse: %v\n%s", err, src)
	}
	if !strings.Contains(src, "package main") {
		t.Fatalf("package clause lost:\n%s", src)
	}

	// func main becomes previewMain, and the blocking app call is gone.
	if !strings.Contains(src, "func previewMain()") {
		t.Errorf("func main was not renamed:\n%s", src)
	}
	if strings.Contains(src, "func main(") {
		t.Errorf("func main still present:\n%s", src)
	}
	if strings.Contains(src, "mygo.App.Run") {
		t.Errorf("mygo.App.Run still present:\n%s", src)
	}
	// Setup the preview needs is kept.
	for _, want := range []string{"mygo.App.SetLocale", "samples.Register", "mygo.App.WhenReady"} {
		if !strings.Contains(src, want) {
			t.Errorf("%s was dropped:\n%s", want, src)
		}
	}
	// A local used only by kept statements survives.
	if !strings.Contains(src, "g := NewApp()") {
		t.Errorf("local used by the kept WhenReady closure was rewritten:\n%s", src)
	}

	if !info.HasMain {
		t.Error("HasMain should be true")
	}
	if info.Title != "Demo Gallery dev" {
		t.Errorf("title = %q, want %q", info.Title, "Demo Gallery dev")
	}
	if info.Width != 1280 || info.Height != 800 {
		t.Errorf("size = %vx%v, want 1280x800", info.Width, info.Height)
	}
	if info.Dropped == 0 {
		t.Error("expected the Run statement to be counted as dropped")
	}
}

func TestTransformMainUnusedLocal(t *testing.T) {
	src := `package main

import (
	"github.com/egoist/mygo"
)

func main() {
	app := NewApp()
	mygo.App.WhenReady(func() {
		app.start()
		mygo.App.Run()
	})
}
`
	// The ready callback is dropped (it runs the app), so the only reader of
	// app is gone: the declaration must not survive as an unused variable.
	out, _, err := transformMain([]byte(src), "main.go")
	if err != nil {
		t.Fatalf("transform: %v", err)
	}
	got := string(out)
	if _, err := parser.ParseFile(token.NewFileSet(), "main.go", got, 0); err != nil {
		t.Fatalf("generated source does not parse: %v\n%s", err, got)
	}
	if strings.Contains(got, "app := NewApp()") {
		t.Errorf("unused local not rewritten:\n%s", got)
	}
	if !strings.Contains(got, "_ = NewApp()") {
		t.Errorf("constructor call should still run, blanked:\n%s", got)
	}
}

func TestTransformMainDropsWindowCallbackWithRun(t *testing.T) {
	src := `package main

import (
	"github.com/egoist/mygo/ui"

	"github.com/egoist/mygo"
)

func main() {
	mygo.App.WhenReady(func() {
		ui.Open()
		mygo.App.Run()
	})
}
`
	// When the app runs *inside* a ready callback, the whole callback is
	// dropped: replaying it headless would open a real window. The now unused
	// import goes with it.
	out, info, err := transformMain([]byte(src), "main.go")
	if err != nil {
		t.Fatalf("transform: %v", err)
	}
	got := string(out)
	if _, err := parser.ParseFile(token.NewFileSet(), "main.go", got, 0); err != nil {
		t.Fatalf("generated source does not parse: %v\n%s", err, got)
	}
	if strings.Contains(got, "mygo.App.WhenReady") || strings.Contains(got, "window.Open") {
		t.Errorf("window setup should be dropped:\n%s", got)
	}
	if strings.Contains(got, "github.com/egoist/mygo/ui") {
		t.Errorf("orphan import not pruned:\n%s", got)
	}
	if info.Kept != 0 {
		t.Errorf("Kept = %d, want 0 (everything was window setup)", info.Kept)
	}
}

func TestTransformMainPrunesVersionedImport(t *testing.T) {
	// gopkg.in-style paths: the import binds as `yaml` (its package clause),
	// not as the raw path segment "yaml.v2". Usage checking must recognize
	// "yaml." as a use, or the import is wrongly pruned and the generated
	// main does not compile.
	src := `package main

import (
	"log"

	"github.com/foo/bar/v2"
)

func main() {
	log.Print(bar.Get())
	mygo.App.Run()
}
`
	out, _, err := transformMain([]byte(src), "main.go")
	if err != nil {
		t.Fatalf("transform: %v", err)
	}
	if !strings.Contains(string(out), `"github.com/foo/bar/v2"`) {
		t.Fatalf("used versioned import was pruned:\n%s", out)
	}
}

func TestImportIdent(t *testing.T) {
	cases := map[string]string{
		"gopkg.in/yaml.v2":         "yaml",
		"gopkg.in/yaml.v3":         "yaml",
		"github.com/go-jwt/jwt.v3": "jwt",
		"net/url":                  "url",
		"text/template":            "template",
		"example.com/app/samples":  "samples",
		"mygo.dev/my.pkg":          "pkg",
		"github.com/foo/go-bar/v2": "bar",
	}
	for in, want := range cases {
		if got := importIdent(in); got != want {
			t.Errorf("importIdent(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTransformMainKeepsImportWithDifferentPackageClause(t *testing.T) {
	dir := t.TempDir()
	pkgDir := filepath.Join(dir, "pkgdir")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/namecheck\n\ngo 1.27\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "hello.go"), []byte("package sample\n\nfunc Hello() string { return \"hi\" }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	src := []byte("package main\n\nimport \"example.com/namecheck/pkgdir\"\n\nfunc main() { println(sample.Hello()) }\n")
	mainPath := filepath.Join(dir, "main.go")
	if err := os.WriteFile(mainPath, src, 0o644); err != nil {
		t.Fatal(err)
	}
	out, _, err := transformMain(src, mainPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"example.com/namecheck/pkgdir"`) {
		t.Fatalf("needed import was pruned although its package clause is sample:\n%s", out)
	}
}

func TestTransformMainKeepsImportInSubdirectoryMain(t *testing.T) {
	dir := t.TempDir()
	pkgDir := filepath.Join(dir, "pkgdir")
	cmdDir := filepath.Join(dir, "cmd", "tool")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cmdDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/submain\n\ngo 1.27\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "hello.go"), []byte("package sample\n\nfunc Hello() string { return \"hi\" }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	src := []byte("package main\n\nimport \"example.com/submain/pkgdir\"\n\nfunc main() { println(sample.Hello()) }\n")
	mainPath := filepath.Join(cmdDir, "main.go")
	if err := os.WriteFile(mainPath, src, 0o644); err != nil {
		t.Fatal(err)
	}
	out, _, err := transformMain(src, mainPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"example.com/submain/pkgdir"`) {
		t.Fatalf("needed import was pruned in a subdirectory main:\n%s", out)
	}
}

func TestTransformMainRetriesImportAfterNegativeLookup(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/retryname\n\ngo 1.27\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	src := []byte("package main\n\nimport \"example.com/retryname/later\"\n\nfunc main() { println(sample.Hello()) }\n")
	mainPath := filepath.Join(dir, "main.go")
	if err := os.WriteFile(mainPath, src, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := transformMain(src, mainPath); err != nil {
		t.Fatal(err)
	}
	// Package shows up after the first failed name lookup: a later save must
	// retry rather than stay poisoned by a cached negative.
	later := filepath.Join(dir, "later")
	if err := os.MkdirAll(later, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(later, "hello.go"), []byte("package sample\n\nfunc Hello() string { return \"hi\" }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, _, err := transformMain(src, mainPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"example.com/retryname/later"`) {
		t.Fatalf("import stayed pruned after dependency became available:\n%s", out)
	}
}

func TestTransformMainUsesRealImportNameDespiteHeuristicCollision(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/heuristicname\n\ngo 1.27\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pkgDir := filepath.Join(dir, "ant-mobile")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "exit.go"), []byte("package antmobile\n\nfunc ExitCode() int { return 1 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	src := []byte(`package main

import (
	"os"
	"example.com/heuristicname/ant-mobile"
)

func main() {
	mobile := 1
	_ = mobile
	os.Exit(antmobile.ExitCode())
}
`)
	mainPath := filepath.Join(dir, "main.go")
	if err := os.WriteFile(mainPath, src, 0o644); err != nil {
		t.Fatal(err)
	}
	out, _, err := transformMain(src, mainPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), `ant-mobile`) {
		t.Fatalf("unused differently-named import survived because its guessed name collided with a local:\n%s", out)
	}
	if !strings.Contains(string(out), "mobile := 1") {
		t.Fatalf("unrelated local was pruned:\n%s", out)
	}
}

func TestTransformMainKeepsImportWhenNameResolutionFails(t *testing.T) {
	src := []byte("package main\n\nimport \"example.com/no-such-package/strange\"\n\nfunc main() { println(strange.Hello()) }\n")
	out, _, err := transformMain(src, "main.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"example.com/no-such-package/strange"`) {
		t.Fatalf("unresolved import was deleted as if unused:\n%s", out)
	}
}

func TestPathIdent(t *testing.T) {
	cases := map[string]string{
		"samples":  "samples",
		"my-tools": "my_tools",
		"v1.2":     "v1_2",
		"3rdparty": "_3rdparty",
	}
	for in, want := range cases {
		if got := pathIdent("root/" + in); got != want {
			t.Errorf("pathIdent(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSplitList(t *testing.T) {
	got := splitList(" a, b ,,c ")
	want := []string{"a", "b", "c"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

func TestSlug(t *testing.T) {
	cases := map[string]string{
		"IDE 风格":     "IDE",
		"TreeSelect": "TreeSelect",
		"a b/c":      "a-b-c",
	}
	for in, want := range cases {
		if got := slug(in); got != want {
			t.Errorf("slug(%q) = %q, want %q", in, got, want)
		}
	}
}
