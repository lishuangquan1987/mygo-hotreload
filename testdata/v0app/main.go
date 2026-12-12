// A small mygo v0.x app: the shape nearly every real project has — a state
// holder, a *T.View method taking a *ui.Context, and a main that opens a
// window. mygo-preview must preview it without touching a line of this file.
package main

import (
	"log"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

var pages = []string{"Overview", "Gallery", "Settings"}

// App holds the state; View is a function of it.
type App struct {
	page  int
	count int
	name  string
}

// NewApp is the constructor the preview calls to build the view's owner.
func NewApp() *App { return &App{} }

func (a *App) View(c *ui.Context) {
	ui.Row(c).Fill().Children(func() {
		ui.Column(c).Width(180).FillHeight().Padding(12).Gap(6).
			Background(ui.Hex("#f4f4f7")).Children(func() {
			ui.Text(c, "mygo v0").FontSize(14)
			for i, p := range pages {
				i := i
				if ui.Button(c, p).Width(150).Height(32).Clicked() {
					a.page = i
				}
			}
		})
		ui.Column(c).Fill().Grow(1).Padding(24).Gap(12).Children(func() {
			ui.Textf(c, "page %d", a.page).FontSize(22)
			if ui.Button(c, "click me").Clicked() {
				a.count++
			}
			ui.Textf(c, "clicks %d", a.count).FontSize(16)
			ui.TextInput(c, &a.name).Width(220)
			ui.Textf(c, "hello, %s", a.name).FontSize(13)
		})
	})
}

func main() {
	app := NewApp()
	mygo.App.WhenReady(func() {
		mygo.NewWindow(mygo.WindowOptions{
			Title:   "mygo v0 fixture",
			Width:   760,
			Height:  520,
			Content: ui.View(app.View),
		})
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
