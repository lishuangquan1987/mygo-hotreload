// Command mygo-frame renders a mygo project's views as a static HTML site —
// without compiling the project.
//
//	go run ./cmd/mygo-frame -project ../mygo-antdesign
//	go run ./cmd/mygo-frame -project ../mygo-antdesign -serve 127.0.0.1:7780
//
// How it works: the app's packages are loaded with go/types (deps stay
// compiled), every func(*ui.Context) is discovered, its call tree is walked
// into a Node model, and that model is rendered as HTML. mygo's native element
// API mirrors CSS properties, so the styles translate mechanically; component
// libraries (ant) are an extension pack; anything unmapped renders as a
// labeled placeholder and is counted in the coverage footer.
package main

import (
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"

	"github.com/lishuangquan1987/mygo-hotreload/internal/frame"
)

func main() {
	project := flag.String("project", ".", "app module directory")
	pattern := flag.String("pattern", "./...", "package patterns to analyze")
	out := flag.String("out", "", "output directory (default: <project>/.mygopreview/frame)")
	title := flag.String("title", "", "site title")
	serve := flag.String("serve", "", "serve the site on this address (e.g. 127.0.0.1:7780)")
	flag.Parse()

	if *out == "" {
		*out = filepath.Join(*project, ".mygopreview", "frame")
	}
	st, err := frame.Run(frame.Options{
		Project: *project,
		Pattern: *pattern,
		Out:     *out,
		Title:   *title,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "mygo-frame:", err)
		os.Exit(1)
	}
	fmt.Printf("wireframe 已生成 → %s\n", *out)
	fmt.Printf("  视图函数 %d · 组件调用 %d · 已映射 %d · 未映射组件 %d 种\n",
		st.Views, st.Calls+st.Mapped, st.Mapped, len(st.Unknown))
	fmt.Printf("  装载 %.2fs · 分析 %.2fs · 输出 %.2fs\n", st.LoadMS/1000, st.WalkMS/1000, st.RenderMS/1000)
	if len(st.Unknown) > 0 {
		n := 0
		for k := range st.Unknown {
			if n == 12 {
				break
			}
			fmt.Printf("    %s ×%d\n", k, st.Unknown[k])
			n++
		}
		if len(st.Unknown) > 12 {
			fmt.Printf("    … 其余 %d 种\n", len(st.Unknown)-12)
		}
	}

	if *serve != "" {
		fmt.Printf("预览地址  http://%s/\n", *serve)
		http.Handle("/", http.FileServer(http.Dir(*out)))
		if err := http.ListenAndServe(*serve, nil); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
}
