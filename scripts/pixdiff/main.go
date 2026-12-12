// Compares two PNG frames and reports where they differ, so a hover or a
// click can be shown to have changed actual pixels (no image libraries).
//
//	go run ./scripts/pixdiff shots/hover-before.png shots/hover-after.png
package main

import (
	"fmt"
	"image"
	"image/png"
	"os"
)

func load(path string) image.Image {
	f, err := os.Open(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	return img
}

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: pixdiff a.png b.png")
		os.Exit(2)
	}
	a, b := load(os.Args[1]), load(os.Args[2])
	ab, bb := a.Bounds(), b.Bounds()
	if ab.Dx() != bb.Dx() || ab.Dy() != bb.Dy() {
		fmt.Printf("different sizes: %dx%d vs %dx%d\n", ab.Dx(), ab.Dy(), bb.Dx(), bb.Dy())
		os.Exit(1)
	}
	minX, minY, maxX, maxY, n := ab.Dx(), ab.Dy(), -1, -1, 0
	for y := 0; y < ab.Dy(); y++ {
		for x := 0; x < ab.Dx(); x++ {
			r1, g1, b1, a1 := a.At(x, y).RGBA()
			r2, g2, b2, a2 := b.At(x, y).RGBA()
			if r1 != r2 || g1 != g2 || b1 != b2 || a1 != a2 {
				n++
				if x < minX {
					minX = x
				}
				if y < minY {
					minY = y
				}
				if x > maxX {
					maxX = x
				}
				if y > maxY {
					maxY = y
				}
			}
		}
	}
	if n == 0 {
		fmt.Println("identical")
		return
	}
	fmt.Printf("%d pixels differ (%.2f%%), area x %d..%d y %d..%d\n",
		n, 100*float64(n)/float64(ab.Dx()*ab.Dy()), minX, maxX, minY, maxY)
}
