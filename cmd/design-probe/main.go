// Command design-probe runs the design interpreter against a view package
// and prints the resulting tree as JSON.
package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/lishuangquan1987/mygo-hotreload/design"
)

func main() {
	dir := "."
	view := ""
	if len(os.Args) > 1 {
		dir = os.Args[1]
	}
	if len(os.Args) > 2 {
		view = os.Args[2]
	}
	theme := map[string]any{"scale": 1.4, "gap": 20.0, "title": "hot theme"}
	res, err := design.Parse(dir, view, theme)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	out, _ := json.MarshalIndent(res, "", "  ")
	fmt.Println(string(out))
	for _, d := range res.Diags {
		fmt.Fprintln(os.Stderr, "diag:", d)
	}
}
