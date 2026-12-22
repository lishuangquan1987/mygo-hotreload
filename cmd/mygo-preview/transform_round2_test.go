package main

import (
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

func TestTransformMainCleansNestedUnusedLocals(t *testing.T) {
	src := `package main
import (
	"log"
	"os"
)
func run() error { return nil }
func use(string) {}
func main() {
	if err := run(); err != nil {
		msg := err.Error()
		log.Fatal(msg)
	}
	for _, p := range []string{"a", "b"} {
		label := p
		if p == "a" {
			log.Fatal(label)
		}
		use(p)
	}
	switch x := 1; x {
	case 1:
		tmp := x
		log.Fatal(tmp)
	}
	os.Exit(1)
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
	for _, want := range []string{"_ = err.Error()", "_ = p", "_ = x", "use(p)"} {
		if !strings.Contains(got, want) {
			t.Errorf("output missing %q:\n%s", want, got)
		}
	}
	for _, dead := range []string{"msg", "label", "tmp", "log.Fatal", "os.Exit"} {
		if strings.Contains(got, dead) {
			t.Errorf("dropped construct %q survived:\n%s", dead, got)
		}
	}
	if !strings.Contains(got, "for _, p := range") || !strings.Contains(got, "switch x := 1; x") {
		t.Errorf("loop/switch setup was dropped:\n%s", got)
	}
	if info.Dropped == 0 {
		t.Error("Dropped was not incremented")
	}
}

func TestTransformMainTurnsPartialShortDeclIntoAssignment(t *testing.T) {
	src := `package main
import "log"
func load() error { return nil }
func main() {
	err := load()
	if err != nil { log.Fatal(err) }
	app, err := NewApp()
	if err != nil { log.Fatal(err) }
	app.Run()
}
type App struct{}
func NewApp() (*App, error) { return &App{}, nil }
func (a *App) Run() {}
`
	out, _, err := transformMain([]byte(src), "main.go")
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if !strings.Contains(got, "_, err = NewApp()") {
		t.Fatalf("app/err := after blanking app must become a plain assignment, got:\n%s", got)
	}
	if strings.Contains(got, "_, err := NewApp()") {
		t.Fatalf("partial short declaration with no new variable survives:\n%s", got)
	}
}
