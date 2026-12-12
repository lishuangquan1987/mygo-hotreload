package main

// Second pass: every instantiation of a generic symbol that lives in a native
// (bound) package — calls and types alike.
import (
	"fmt"
	"go/ast"
	"go/types"
	"sort"

	"golang.org/x/tools/go/packages"
)

func scanGenerics(dir string) {
	cfg := &packages.Config{
		Mode: packages.NeedName | packages.NeedSyntax | packages.NeedTypes | packages.NeedTypesInfo | packages.NeedDeps | packages.NeedImports,
		Dir:  dir,
	}
	pkgs, err := packages.Load(cfg, "./gallery", "./samples/...")
	if err != nil {
		panic(err)
	}
	count := map[string]int{}
	for _, p := range pkgs {
		for _, f := range p.Syntax {
			ast.Inspect(f, func(n ast.Node) bool {
				switch e := n.(type) {
				case *ast.IndexExpr:
					note(count, p, e)
				case *ast.IndexListExpr:
					note(count, p, e)
				}
				return true
			})
		}
	}
	type kv struct {
		k string
		n int
	}
	var all []kv
	for k, n := range count {
		all = append(all, kv{k, n})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].n > all[j].n })
	fmt.Printf("视图代码里的泛型实例化：%d 处，%d 种\n", len(all), len(all))
	for _, e := range all {
		fmt.Printf("%4d  %s\n", e.n, e.k)
	}
}

func note(count map[string]int, p *packages.Package, x ast.Expr) {
	tv, ok := p.TypesInfo.Types[x]
	if !ok || tv.Type == nil {
		return
	}
	named, ok := tv.Type.(*types.Named)
	if !ok || named.Obj().Pkg() == nil || named.Obj().Pkg().Path() == p.Types.Path() {
		return
	}
	if named.TypeArgs().Len() == 0 { // not an instantiation
		return
	}
	if named.Origin().TypeParams().Len() == 0 {
		return
	}
	count[types.TypeString(tv.Type, func(q *types.Package) string { return q.Name() })]++
}
