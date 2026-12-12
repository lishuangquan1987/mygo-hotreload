// Scans every ui.Local call in the app's view code and reports the concrete
// type arguments: the shim can only wrap types the native side can name.
package main

import (
	"fmt"
	"go/ast"
	"go/types"
	"os"
	"sort"

	"golang.org/x/tools/go/packages"
)

func main() {
	if os.Getenv("GENERICS") != "" {
		scanGenerics(os.Args[1])
		return
	}
	cfg := &packages.Config{
		Mode: packages.NeedName | packages.NeedSyntax | packages.NeedTypes | packages.NeedTypesInfo | packages.NeedDeps | packages.NeedImports,
		Dir:  os.Args[1],
	}
	pkgs, err := packages.Load(cfg, "./gallery", "./samples/...")
	if err != nil {
		panic(err)
	}
	perType := map[string]int{}
	files := map[string]int{}
	total := 0
	for _, p := range pkgs {
		for _, f := range p.Syntax {
			ast.Inspect(f, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "Local" {
					return true
				}
				if fn, ok := p.TypesInfo.Uses[sel.Sel].(*types.Func); !ok || fn.Pkg() == nil || fn.Pkg().Path() != "github.com/egoist/mygo/ui" {
					return true
				}
				total++
				inst, _ := p.TypesInfo.Instances[sel.Sel]
				t := inst.TypeArgs.At(0)
				perType[t.String()]++
				files[p.Fset.Position(call.Pos()).Filename]++
				return true
			})
		}
	}

	type kv struct {
		t string
		n int
	}
	var all []kv
	for t, n := range perType {
		all = append(all, kv{t, n})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].n > all[j].n })
	fmt.Printf("ui.Local 调用点: %d，不同 T: %d，涉及文件: %d\n\n", total, len(all), len(files))
	for _, e := range all {
		fmt.Printf("%4d  %s\n", e.n, e.t)
	}
}
