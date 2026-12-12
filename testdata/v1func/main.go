// A mygo v1.x app whose root view is a plain exported function instead of a
// method: the other shape the preview detects (func AppView() building ui.*).
package main

import (
	"log"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	s "github.com/egoist/mygo/style"
)

var (
	clicks = ui.NewSignal(0)
	name   = ui.NewSignal("")
)

// AppView is the root view: no arguments, builds ui elements.
func AppView() {
	ui.Column().Style(s.Of(s.Width(s.Fill), s.Height(s.Fill), s.Padding(24), s.Gap(12), s.Background(s.Hex("#ffffff")))).Children(func() {
		ui.Text("mygo v1, function view").Style(s.Of(s.FontSize(20), s.FontWeight(s.Bold)))
		ui.Button("click me").Style(s.Of(s.Width(120), s.Height(32))).OnClick(func() {
			clicks.Update(func(v int) int { return v + 1 })
		})
		ui.Textf("clicks %d", clicks).Style(s.Of(s.FontSize(16)))
		ui.TextInput(name).Style(s.Of(s.Width(220), s.Height(30)))
		ui.Textf("hello, %s", name).Style(s.Of(s.FontSize(13), s.TextColor(s.Hex("#888888"))))
	})
}

func main() {
	mygo.App.WhenReady(func() {
		mygo.NewWindow(mygo.WindowOptions{
			Title:   "mygo v1 func fixture",
			Width:   640,
			Height:  400,
			Content: ui.View(AppView),
		})
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
