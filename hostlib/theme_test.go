package hostlib

import (
	"errors"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The theme watcher's per-tick decision, extracted so it can be tested:
// mtime is only the "worth reading" hint, content is the change verdict, and
// the mtime is recorded on every read — a read that leaves it stale would
// re-read the file ten times a second forever.
func TestThemeWorthReading(t *testing.T) {
	old := time.Unix(1000, 0)
	fresh := time.Unix(2000, 0)
	if themeWorthReading(old, old, 1) {
		t.Fatal("unchanged mtime mid-cycle: the watcher would re-read 10x/s")
	}
	if !themeWorthReading(fresh, old, 1) {
		t.Fatal("moved mtime: the hint must trigger a read")
	}
	if !themeWorthReading(old, old, 50) || !themeWorthReading(old, old, 100) {
		t.Fatal("every 50th tick is the floor for filesystems that lie about mtime")
	}
	if themeWorthReading(old, old, 49) || themeWorthReading(old, old, 51) {
		t.Fatal("only ticks that are a multiple of 50 read the file")
	}
}

// The theme watcher must notice a same-length overwrite whose modification
// time does not move: `{gap:12}` → `{gap:16}` is exactly such an edit on NTFS,
// and a clock-only check never sees it. The 50-tick floor read is what
// carries such an edit, which is why themeWorthReading has the floor at all.
func TestThemeWatcherSeesSameLengthOverwrite(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "theme.json")
	if err := os.WriteFile(file, []byte(`{"gap":12}`), 0o644); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	mt, recorded := fi.ModTime(), fi.ModTime()
	// Tick 1 with an unchanged mtime: skip (the hint saw nothing).
	if themeWorthReading(mt, recorded, 1) {
		t.Fatal("an unchanged mtime mid-cycle must not trigger a read")
	}

	// Overwrite with the same length, then force the mtime backwards so a
	// clock-only check would be fooled.
	if err := os.WriteFile(file, []byte(`{"gap":16}`), 0o644); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(file, past, past); err != nil {
		t.Fatal(err)
	}
	fi, _ = os.Stat(file)
	mt = fi.ModTime()
	if !mt.Equal(recorded) {
		t.Skip("the filesystem updated the mtime after all; the lying-mtime path is untestable here")
	}
	// The 50-tick floor is what rescues the edit.
	if !themeWorthReading(mt, recorded, 50) {
		t.Fatal("the floor read is what rescues an edit whose mtime does not move")
	}
	// The content verdict, which is what the tick does with the read.
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) == `{"gap":12}` {
		t.Fatal("content comparison says unchanged; the edit would be missed")
	}
	// After the read the mtime is recorded even when the content was the
	// same: leaving it stale means re-reading 10x/s forever.
	recorded = mt // what watchTheme does after reading
	if themeWorthReading(mt, recorded, 1) {
		t.Fatal("the mtime must be recorded even when the content was unchanged")
	}
}

// fakeTester is a controllable tester for the host-level regression tests.
type fakeTester struct {
	closed    int
	clicked   []string
	labels    []string
	rects     map[string]rect
	img       *image.RGBA
	textInput bool
	dirty     bool
	// rejectLabel counts how many ClickLabel attempts fail before succeeding:
	// 1 forces replayNav's fallback path (the direct click misses, as for a
	// row scrolled out of view), any value > 0 exercises the scan.
	rejectLabel int
}

func (f *fakeTester) Image() *image.RGBA {
	if f.img == nil {
		return image.NewRGBA(image.Rect(0, 0, 1, 1))
	}
	return f.img
}
func (f *fakeTester) Close()                                 { f.closed++ }
func (f *fakeTester) Click(x, y float32)                     {}
func (f *fakeTester) Press(x, y float32, mods []string)      {}
func (f *fakeTester) Release(x, y float32)                   {}
func (f *fakeTester) Move(x, y float32)                      {}
func (f *fakeTester) Scroll(x, y, dx, dy float32)            {}
func (f *fakeTester) Type(text string)                       {}
func (f *fakeTester) Compose(text string, caret int)         {}
func (f *fakeTester) KeyDown(mods []string, key string) bool { return true }
func (f *fakeTester) KeyUp(key string) bool                  { return true }
func (f *fakeTester) SetDark(dark bool)                      {}
func (f *fakeTester) Resize(w, h float32)                    {}
func (f *fakeTester) SetScale(scale float32)                 {}
func (f *fakeTester) Cursor() string                         { return "default" }
func (f *fakeTester) Find(text string) (rect, bool) {
	r, ok := f.rects[text]
	return r, ok
}
func (f *fakeTester) ClickLabel(text string) error {
	if f.rejectLabel > 0 {
		f.rejectLabel-- // fail the first attempts, then the label "comes into view"
		return errors.New("clipped copy: not clickable")
	}
	f.clicked = append(f.clicked, text)
	return nil
}
func (f *fakeTester) Texts() []string       { return f.labels }
func (f *fakeTester) TextInputActive() bool { return f.textInput }
func (f *fakeTester) Dirty() bool           { return f.dirty }

// A replayed step must stay in the log: the next rebuild fetches that log,
// and without it a second rebuild in a row landed on the home page.
func TestReplayNavKeepsStepsForTheNextRebuild(t *testing.T) {
	hp := &host{w: 400, h: 300, scale: 1}
	tt := &fakeTester{
		labels:      []string{"Settings"},
		rects:       map[string]rect{"Settings": {X: 10, Y: 20, W: 80, H: 24}},
		rejectLabel: 1, // one direct click misses, one takes the fallback path
	}
	hp.tt = tt
	hp.mu.Lock()
	n := hp.replayNav([]string{"Settings", "Settings"})
	hp.mu.Unlock()
	if n != 2 {
		t.Fatalf("applied = %d, want 2", n)
	}
	if len(hp.navLog) != 2 || hp.navLog[0] != "Settings" || hp.navLog[1] != "Settings" {
		t.Fatalf("replayed steps were not kept for the next rebuild: %v", hp.navLog)
	}
}

// Replay navigation holds the host lock and used to reach clickText, which
// re-locks the same non-reentrant mutex: a label the driver cannot click
// directly deadlocked the host. It must use the locked variant and finish.
func TestReplayNavDoesNotDeadlock(t *testing.T) {
	hp := &host{w: 400, h: 300, scale: 1}
	tt := &fakeTester{
		labels:      []string{"Settings"},
		rects:       map[string]rect{"Settings": {X: 10, Y: 20, W: 80, H: 24}},
		rejectLabel: 1, // the first direct click misses: the replay must take the fallback
	}
	hp.tt = tt

	done := make(chan int, 1)
	go func() {
		hp.mu.Lock()
		n := hp.replayNav([]string{"Settings"})
		hp.mu.Unlock()
		done <- n
	}()
	select {
	case n := <-done:
		if n != 1 {
			t.Fatalf("replayed %d click(s), want 1", n)
		}
		// The fallback scanned and clicked through the locked variant: with
		// the pre-fix code this test never got here (deadlock).
		if len(tt.clicked) == 0 {
			t.Fatal("the fallback path did not click")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("replayNav deadlocked: the lock was taken twice (clickText from under the held lock)")
	}
}

// A view switch that fails to build must leave the previous tester serving:
// the old one used to be closed before newTester ran, so every later call
// hit a closed tester with no way back.
func TestSwitchViewKeepsOldTesterOnFailure(t *testing.T) {
	hp := &host{w: 200, h: 100, scale: 1}
	old := &fakeTester{}
	hp.tt = old

	// A view of a type newTester rejects.
	d, errMsg := hp.switchView(12345)
	if errMsg == "" {
		t.Fatal("an invalid view must fail")
	}
	_ = d
	if hp.tt != tester(old) {
		t.Fatal("the old tester was replaced on failure")
	}
	if old.closed != 0 {
		t.Fatalf("the old tester was closed %d time(s) on failure; it must keep serving", old.closed)
	}

	// A successful switch closes the old tester exactly once.
	hp.views = map[string]any{"v": func() {}}
	v := hp.views["v"]
	if _, errMsg := hp.switchView(v); errMsg != "" {
		t.Fatalf("a valid switch failed: %s", errMsg)
	}
	if old.closed != 1 {
		t.Fatalf("the old tester was closed %d time(s) on success, want 1", old.closed)
	}
}

// A reload whose view no longer builds must keep the old tester alive too.
func TestReloadKeepsOldTesterOnFailure(t *testing.T) {
	hp := &host{w: 200, h: 100, scale: 1, viewName: "gone"}
	old := &fakeTester{}
	hp.tt = old
	hp.views = map[string]any{} // the named view vanished from the registry

	if _, errMsg := hp.reload(); errMsg == "" {
		t.Fatal("a missing view must fail the reload")
	}
	if hp.tt != tester(old) || old.closed != 0 {
		t.Fatal("a failed reload must leave the old tester serving, unclosed")
	}
}

// contentBox mixes Find rects (DIPs) with the raster scan (device pixels);
// at scale 2 the scan's bounds used to double the measured box. They must be
// brought into the same unit before the mix.
func TestContentBoxConvertsPixelScanToDIPs(t *testing.T) {
	const scale = 2
	img := image.NewRGBA(image.Rect(0, 0, 400, 200))
	// Black everywhere (the top-left pixel is the background sample), a red
	// content block covering device pixels 100..300 x 50..150 — 100x50 DIPs
	// at scale 2, away from the corner so the bg sample is real background.
	for y := 0; y < 200; y++ {
		for x := 0; x < 400; x++ {
			img.Set(x, y, color.RGBA{A: 255}) // black background
		}
	}
	for y := 50; y < 150; y++ {
		for x := 100; x < 300; x++ {
			img.Set(x, y, color.RGBA{R: 255, A: 255}) // red content
		}
	}
	hp := &host{w: 400, h: 200, scale: scale, tt: &fakeTester{img: img}}
	hp.mu.Lock()
	w, h := hp.contentBox()
	hp.mu.Unlock()
	// The block spans device pixels 100..299 (100x50 DIPs of extent); the
	// scan's inclusive index bounds land within one DIP of the true extent.
	if w < 99 || w > 100 || h < 49 || h > 50 {
		t.Fatalf("contentBox = %.2fx%.2f DIPs, want ~100x50 (the device-pixel scan must be divided by scale %d)", w, h, scale)
	}
}
