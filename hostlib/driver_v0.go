//go:build mygo_v0

// Driver for mygo v0.x (views take a *ui.Context, Tester sizes are ints).
//
// The build tag keeps this file out of this repository's own build, which
// targets mygo v1.x. mygo-preview copies it over driver.go (dropping the tag)
// when the project it previews depends on mygo v0.x.
package hostlib

import (
	"fmt"
	"image"

	"github.com/egoist/mygo/ui"
)

// newTester builds the headless tester for a mygo v0.x view. Two shapes are
// views: func(*ui.Context) and the builder form func(*ui.Context)
// ui.Element (it renders and hands back the element it built — the element is
// dropped here, the tester holds the tree). Anything else (Run() error, a
// constructor) is not a view and is rejected by name.
func newTester(view any, w, h float32) (tester, error) {
	switch v := view.(type) {
	case func(c *ui.Context):
		return &driver{tt: ui.NewTester(v, int(w), int(h))}, nil
	case func(c *ui.Context) ui.Element:
		return &driver{tt: ui.NewTester(func(c *ui.Context) { _ = v(c) }, int(w), int(h))}, nil
	}
	return nil, fmt.Errorf("hostlib: mygo v0.x views take func(*ui.Context) or func(*ui.Context) ui.Element, got %T", view)
}

type driver struct {
	// held is what HoldModifiers currently holds: the click's modifiers must
	// survive the whole press (a physical ctrl+click holds Ctrl through down
	// and up) and go up with it, never sticking to later events.
	tt     *ui.Tester
	held   ui.Modifiers
	v0Down map[ui.Key]bool // keys held through Tester.KeyDown
	v0Shot map[ui.Key]bool // modified keys whose KeyDown already emitted release
}

func (d *driver) Image() *image.RGBA { return d.tt.Image() }

// Dirty reports whether the view asked for another frame (animation, pending
// layout); an idle UI then costs one atomic load instead of a rasterise.
func (d *driver) Dirty() bool { return d.tt.FramePending() }

// Close hides the tester's window; mygo v0.x has no explicit tester close.
func (d *driver) Close() { d.tt.SetWindowHidden(true) }

func (d *driver) Click(x, y float32) { d.tt.ClickAt(x, y) }

func (d *driver) Press(x, y float32, mods []string) {
	m := d.mods(mods)
	if m != d.held {
		// HoldModifiers holds until HoldModifiers(0): set or clear, as the
		// physical keys would have moved between two presses.
		d.tt.HoldModifiers(m)
		d.held = m
	}
	d.tt.Press(x, y)
}

func (d *driver) Release(x, y float32) {
	d.tt.Release(x, y)
	if d.held != 0 {
		d.tt.HoldModifiers(0) // the modifiers go up with the button
		d.held = 0
	}
}

func (d *driver) Move(x, y float32) { d.tt.Move(x, y) }

func (d *driver) Scroll(x, y, dx, dy float32) { d.tt.Scroll(x, y, dx, dy) }

func (d *driver) Type(text string)               { d.tt.Type(text) }
func (d *driver) Compose(text string, caret int) { d.tt.Compose(text, caret) }

func (d *driver) KeyDown(mods []string, key string) bool {
	k, ok := keyFor(key)
	if !ok {
		return false
	}
	// The v0 Tester.KeyDown has no modifier argument. Tester.Key does, but
	// emits a complete press+release pair: remember that so the matching DOM
	// keyup does not send a second, unmatched release. Unmodified keys use
	// the real down/up pair, as holding Enter/arrows expects.
	if len(mods) > 0 {
		d.tt.Key(d.mods(mods), k)
		if d.v0Shot == nil {
			d.v0Shot = map[ui.Key]bool{}
		}
		d.v0Shot[k] = true
		return true
	}
	// A modified KeyDown emitted a complete press+release. If its DOM keyup
	// was lost (focus change), a later plain keydown must not be swallowed
	// by that stale "shot" marker.
	delete(d.v0Shot, k)
	d.tt.KeyDown(k)
	if d.v0Down == nil {
		d.v0Down = map[ui.Key]bool{}
	}
	d.v0Down[k] = true
	return true
}

func (d *driver) KeyUp(key string) bool {
	k, ok := keyFor(key)
	if !ok {
		return false
	}
	if d.v0Shot[k] {
		delete(d.v0Shot, k)
		return true // Tester.Key already released this modified key
	}
	if d.v0Down[k] {
		delete(d.v0Down, k)
		d.tt.KeyUp(k)
	}
	return true
}

func (d *driver) SetDark(dark bool)      { d.tt.SetDark(dark) }
func (d *driver) Resize(w, h float32)    { d.tt.SetSize(int(w), int(h)) }
func (d *driver) SetScale(scale float32) { d.tt.SetScale(scale) }

func (d *driver) TextInputActive() bool {
	active, _ := d.tt.TextInputActive()
	return active
}

func (d *driver) InputMethodAllowed() bool {
	active, noInputMethod := d.tt.TextInputActive()
	return active && !noInputMethod
}

func (d *driver) Find(text string) (rect, bool) {
	r, ok := d.tt.Find(text)
	return rect{X: r.X, Y: r.Y, W: r.W, H: r.H}, ok
}

func (d *driver) Texts() []string { return d.tt.Texts() }

func (d *driver) ClickLabel(text string) error { return d.tt.Click(text) }

func (d *driver) Cursor() string {
	switch d.tt.Cursor() {
	case ui.CursorPointer:
		return "pointer"
	case ui.CursorText:
		return "text"
	case ui.CursorMove:
		return "move"
	case ui.CursorResizeEW:
		return "ew-resize"
	case ui.CursorResizeNS:
		return "ns-resize"
	case ui.CursorResizeNWSE:
		return "nwse-resize"
	case ui.CursorResizeNESW:
		return "nesw-resize"
	case ui.CursorNotAllowed:
		return "not-allowed"
	case ui.CursorCrosshair:
		return "crosshair"
	case ui.CursorGrab, ui.CursorGrabbing:
		return "grab"
	case ui.CursorResizeN, ui.CursorResizeS:
		return "ns-resize"
	case ui.CursorResizeE, ui.CursorResizeW:
		return "ew-resize"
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
