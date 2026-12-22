// Driver for mygo v1.x (the generation this repository builds against).
//
// mygo-preview replaces this file with driver_v0.go when the target project
// depends on mygo v0.x — see hostlib/driver_v0.go and cmd/mygo-preview.
package hostlib

import (
	"fmt"
	"image"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// newTester builds the headless tester for a mygo v1.x view. Two shapes are
// views: func() and the builder form func() ui.Element.
func newTester(view any, w, h float32) (tester, error) {
	switch v := view.(type) {
	case func():
		return &driver{tt: ui.NewTester(v, w, h)}, nil
	case func() ui.Element:
		return &driver{tt: ui.NewTester(func() { _ = v() }, w, h)}, nil
	}
	return nil, fmt.Errorf("hostlib: mygo v1.x views take func() or func() ui.Element, got %T", view)
}

type driver struct {
	// held is what HoldModifiers currently holds: the click's modifiers must
	// survive the whole press (a physical ctrl+click holds Ctrl through down
	// and up) and go up with it, never sticking to later events.
	tt   *ui.Tester
	held ui.Modifiers
}

func (d *driver) Image() *image.RGBA { return d.tt.Image() }
func (d *driver) Close()             { d.tt.Close() }

// Dirty: mygo v1.x has no pending-frame query, so every poll re-rasterises.
// The host's pixel comparison then keeps an idle UI from re-encoding.
func (d *driver) Dirty() bool { return true }

func (d *driver) Click(x, y float32) {
	d.tt.ClickAt(ui.Point{X: x, Y: y})
}

func (d *driver) Press(x, y float32, mods []string) {
	m := d.mods(mods)
	if m != d.held {
		// HoldModifiers holds until HoldModifiers(0): set or clear, as the
		// physical keys would have moved between two presses.
		d.tt.HoldModifiers(m)
		d.held = m
	}
	d.tt.Press(ui.Point{X: x, Y: y}, m)
}

func (d *driver) Release(x, y float32) {
	d.tt.Release(ui.Point{X: x, Y: y})
	if d.held != 0 {
		d.tt.HoldModifiers(0) // the modifiers go up with the button
		d.held = 0
	}
}

func (d *driver) Move(x, y float32) { d.tt.MoveTo(ui.Point{X: x, Y: y}) }

func (d *driver) Scroll(x, y, dx, dy float32) {
	d.tt.Scroll(ui.Point{X: x, Y: y}, dx, dy)
}

func (d *driver) Type(text string)               { d.tt.Type(text) }
func (d *driver) Compose(text string, caret int) { d.tt.Compose(text, caret) }

func (d *driver) KeyDown(mods []string, key string) bool {
	k, ok := keyFor(key)
	if !ok {
		return false
	}
	d.tt.KeyPress(d.mods(mods), k)
	return true
}

func (d *driver) KeyUp(key string) bool {
	k, ok := keyFor(key)
	if !ok {
		return false
	}
	d.tt.KeyRelease(0, k)
	return true
}

func (d *driver) SetDark(dark bool)      { d.tt.SetDark(dark) }
func (d *driver) Resize(w, h float32)    { d.tt.Resize(w, h) }
func (d *driver) SetScale(scale float32) { d.tt.SetScale(scale) }

// TextInputActive reports whether the focused element takes text, as the
// window tells input methods. The page uses it to route typed keys: while
// a text field holds the focus, "r" must type, not rebuild the preview.
func (d *driver) TextInputActive() bool {
	active, _ := d.tt.TextInputActive()
	return active
}

// InputMethodAllowed is false for a focused text widget with NoInputMethod:
// keys still go to the widget, but the hidden IME textarea must stay unfocused.
func (d *driver) InputMethodAllowed() bool {
	active, noInputMethod := d.tt.TextInputActive()
	return active && !noInputMethod
}

func (d *driver) Find(text string) (rect, bool) {
	r, ok := d.tt.Find(text)
	return rect{X: r.X, Y: r.Y, W: r.W, H: r.H}, ok
}

// LabelAt returns the accessible label under a pointer, using one accessibility
// snapshot. It is optional for the host (the v0 driver may not expose the same
// data); iterating Find over every label on a Gallery-size page is far too slow
// to run while holding the input lock for every real click.
func (d *driver) LabelAt(x, y float32) string {
	name, bestArea := "", float32(0)
	for _, a := range d.tt.AccessAll() {
		if a.Name == "" || a.Offscreen || a.Bounds.W <= 0 || a.Bounds.H <= 0 {
			continue
		}
		b := a.Bounds
		if x < b.X || x > b.X+b.W || y < b.Y || y > b.Y+b.H {
			continue
		}
		area := b.W * b.H
		if name == "" || area < bestArea {
			name, bestArea = a.Name, area
		}
	}
	if name == "" {
		return ""
	}
	// AccessInfo.Name is the accessible name of the row/control and may join
	// an icon label with the text ("按钮 Button"). The navigation log needs a
	// label Find(text) accepts verbatim, so use the accessible name only to
	// narrow the few raw labels that can be under this point.
	best := ""
	bestArea = 0
	for _, label := range d.tt.Texts() {
		if label == "" || !strings.Contains(name, label) {
			continue
		}
		r, ok := d.tt.Find(label)
		if !ok || r.W <= 0 || r.H <= 0 || x < r.X || x > r.X+r.W || y < r.Y || y > r.Y+r.H {
			continue
		}
		area := r.W * r.H
		if best == "" || area < bestArea {
			best, bestArea = label, area
		}
	}
	return best
}

func (d *driver) Texts() []string { return d.tt.Texts() }

func (d *driver) ClickLabel(text string) error { return d.tt.Click(text) }

func (d *driver) Cursor() string {
	switch d.tt.Cursor() {
	case s.CursorPointer:
		return "pointer"
	case s.CursorText:
		return "text"
	case s.CursorMove:
		return "move"
	case s.CursorResizeEW:
		return "ew-resize"
	case s.CursorResizeNS:
		return "ns-resize"
	case s.CursorResizeNWSE:
		return "nwse-resize"
	case s.CursorResizeNESW:
		return "nesw-resize"
	case s.CursorNotAllowed:
		return "not-allowed"
	case s.CursorCrosshair:
		return "crosshair"
	case s.CursorGrab, s.CursorGrabbing:
		return "grab"
	default:
		return "default"
	}
}

func (d *driver) mods(names []string) ui.Modifiers {
	var m ui.Modifiers
	for _, n := range names {
		switch n {
		case "ctrl":
			m |= ui.Ctrl
		case "shift":
			m |= ui.Shift
		case "alt":
			m |= ui.Alt
		case "meta":
			m |= ui.Super
		}
	}
	return m
}
