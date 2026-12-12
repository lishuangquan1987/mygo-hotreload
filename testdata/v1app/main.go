// A small mygo v1.x app: views take no argument, state is bound through
// signals. mygo-preview must detect the generation by the Tester API and pick
// the v1 driver, then drive clicks and typing just like a v0 app.
package main

import (
	"encoding/json"
	"log"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	s "github.com/egoist/mygo/style"
)

var pages = []string{"Overview", "Gallery", "Settings"}

// App holds the state the signals bind to.
type App struct {
	page   *ui.Signal[int]
	clicks *ui.Signal[int]
	name   *ui.Signal[string]
}

// NewApp builds the state once, outside the view.
func NewApp() *App {
	return &App{page: ui.NewSignal(0), clicks: ui.NewSignal(0), name: ui.NewSignal("")}
}

func (a *App) View() {
	ui.Row().Style(s.Of(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Hex("#ffffff")))).Children(func() {
		ui.Column().Style(s.Of(s.Width(190), s.Height(s.Fill), s.Padding(12), s.Gap(6), s.Background(s.Hex("#f4f4f7")))).Children(func() {
			ui.Text("mygo v1").Style(s.Of(s.FontSize(14), s.FontWeight(s.Bold)))
			for i, p := range pages {
				idx := i
				ui.Button(p).Style(s.Of(s.Width(s.Fill), s.Height(34))).OnClick(func() { a.page.Set(idx) })
			}
		})
		ui.Column().Style(s.Of(s.Width(s.Fill), s.Height(s.Fill), s.Padding(24), s.Gap(14))).Children(func() {
			ui.Textf("page %d", a.page).Style(s.Of(s.FontSize(24), s.FontWeight(s.Bold)))
			ui.Button("click me").Style(s.Of(s.Width(120), s.Height(32))).OnClick(func() {
				a.clicks.Update(func(v int) int { return v + 1 })
			})
			ui.Textf("clicks %d", a.clicks).Style(s.Of(s.FontSize(16), s.TextColor(s.Hex("#555555"))))
			ui.TextInput(a.name).Style(s.Of(s.Width(220), s.Height(30)))
			ui.Textf("hello, %s", a.name).Style(s.Of(s.FontSize(13), s.TextColor(s.Hex("#888888"))))
		})
	})
}

// SaveState/LoadState make this app's state survive a recompile: mygo-preview
// dumps it before replacing the process and restores it in the new one. Both
// methods are optional — without them a rebuild starts from zero.
func (a *App) SaveState() ([]byte, error) {
	return json.Marshal(map[string]any{
		"page":   a.page.Get(),
		"clicks": a.clicks.Get(),
		"name":   a.name.Get(),
	})
}

func (a *App) LoadState(b []byte) error {
	var st struct {
		Page   int    `json:"page"`
		Clicks int    `json:"clicks"`
		Name   string `json:"name"`
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return err
	}
	a.page.Set(st.Page)
	a.clicks.Set(st.Clicks)
	a.name.Set(st.Name)
	return nil
}

func main() {
	a := NewApp()
	mygo.App.WhenReady(func() {
		mygo.NewWindow(mygo.WindowOptions{
			Title:   "mygo v1 fixture",
			Width:   760,
			Height:  520,
			Content: ui.View(a.View),
		})
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
