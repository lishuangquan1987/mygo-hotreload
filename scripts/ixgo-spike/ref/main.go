// The compiled twin of view.go.txt: same view, same size.
package main

import (
	"image/png"
	"os"

	"github.com/egoist/mygo/ui"
	button "github.com/lishuangquan1987/mygo-antdesign/samples/button"
)

func main() {
	tt := ui.NewTester(button.Basic, 900, 620)
	f, err := os.Create(os.Args[1])
	if err != nil {
		panic(err)
	}
	defer f.Close()
	png.Encode(f, tt.Image())
}
