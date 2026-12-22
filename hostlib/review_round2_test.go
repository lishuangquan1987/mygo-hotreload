package hostlib

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestKeyForPrintableCharacters(t *testing.T) {
	cases := map[string]ui.Key{
		"A": ui.KeyA, "z": ui.KeyZ,
		"0": ui.Key0, "9": ui.Key9,
		"-": ui.KeyMinus, "=": ui.KeyEqual, "[": ui.KeyBracketLeft,
		":": ui.KeySemicolon, "?": ui.KeySlash, "_": ui.KeyMinus,
		")": ui.Key0, "!": ui.Key1, "+": ui.KeyEqual,
		"@": ui.Key2, "#": ui.Key3, "$": ui.Key4, "%": ui.Key5, "^": ui.Key6,
		"&": ui.Key7, "*": ui.Key8, "(": ui.Key9,
	}
	for name, want := range cases {
		got, ok := keyFor(name)
		if !ok || got != want {
			t.Errorf("keyFor(%q) = %v, %v; want %v", name, got, ok, want)
		}
	}
	if k, ok := keyFor("€"); ok {
		t.Errorf("non-ASCII printable %q mapped to %v; it should stay text input", "€", k)
	}
}

func TestSameOriginRequest(t *testing.T) {
	cases := []struct {
		name   string
		host   string
		origin string
		site   string
		want   bool
	}{
		{"loopback cli", "127.0.0.1:5180", "", "", true},
		{"localhost page", "localhost:5180", "http://localhost:5180", "same-origin", true},
		{"ipv6", "[::1]:5180", "http://[::1]:5180", "same-origin", true},
		{"foreign origin", "127.0.0.1:5180", "http://evil.example", "", false},
		{"dns rebinding host", "evil.example:5180", "http://evil.example:5180", "same-origin", false},
		{"cross site", "127.0.0.1:5180", "", "cross-site", false},
		{"sandbox null origin", "127.0.0.1:5180", "null", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("POST", "http://"+tc.host+"/api/input", strings.NewReader("{}"))
			r.Host = tc.host
			if tc.origin != "" {
				r.Header.Set("Origin", tc.origin)
			}
			if tc.site != "" {
				r.Header.Set("Sec-Fetch-Site", tc.site)
			}
			if got := sameOriginRequest(r); got != tc.want {
				t.Fatalf("sameOriginRequest = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestRequireWriteGuards(t *testing.T) {
	newReq := func(method, ct, origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://127.0.0.1:5180/api/input", strings.NewReader("{}"))
		r.Host = "127.0.0.1:5180"
		if ct != "" {
			r.Header.Set("Content-Type", ct)
		}
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		rw := httptest.NewRecorder()
		requireWrite(rw, r, true)
		return rw
	}
	if rw := newReq("GET", "application/json", ""); rw.Code != 405 {
		t.Errorf("GET code = %d, want 405", rw.Code)
	}
	if rw := newReq("POST", "application/json", "http://evil.example"); rw.Code != 403 {
		t.Errorf("cross-origin code = %d, want 403", rw.Code)
	}
	if rw := newReq("POST", "text/plain", ""); rw.Code != 415 {
		t.Errorf("text/plain code = %d, want 415", rw.Code)
	}
	if rw := newReq("POST", "application/json", "http://127.0.0.1:5180"); rw.Code != 200 || rw.Body.Len() != 0 {
		t.Errorf("valid request rejected: code=%d body=%q", rw.Code, rw.Body.String())
	}
}

func TestFitDimensionsUseAppCanvas(t *testing.T) {
	hp := &host{w: 100, h: 60, maxW: 1280, maxH: 800}
	if hp.fitWidth() != 1280 || hp.fitHeight() != 800 {
		t.Fatalf("fit dimensions = %vx%v, want 1280x800", hp.fitWidth(), hp.fitHeight())
	}
	// Hosts constructed directly in tests have no Serve-provided max size.
	hp2 := &host{w: 320, h: 180}
	if hp2.fitWidth() != 320 || hp2.fitHeight() != 180 {
		t.Fatalf("fallback fit dimensions = %vx%v, want 320x180", hp2.fitWidth(), hp2.fitHeight())
	}
}

func TestRestoreStateRemovesStaleWithoutLoader(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "state.json")
	if err := os.WriteFile(file, []byte(`{"x":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	restoreState(Options{StateFile: file, App: struct{}{}})
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("stale state file without a loader should be removed, stat err = %v", err)
	}
}

func TestRegistryWriteKeepsConcurrentPreviews(t *testing.T) {
	dir := t.TempDir()
	p1 := registryWrite(dir, Entry{Name: "a", Path: "E:/proj", URL: "http://127.0.0.1:1/", PID: 101})
	p2 := registryWrite(dir, Entry{Name: "a", Path: "E:/proj", URL: "http://127.0.0.1:2/", PID: 202})
	if p1 == "" || p2 == "" || p1 == p2 {
		t.Fatalf("registry paths = %q, %q; want two distinct files", p1, p2)
	}
	for _, p := range []string{p1, p2} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("registry entry %s missing: %v", p, err)
		}
	}
}

func TestRealPointerClickRecordsNavigation(t *testing.T) {
	tt := &fakeTester{
		labels: []string{"Button"},
		rects:  map[string]rect{"Button": {X: 10, Y: 20, W: 80, H: 24}},
	}
	hp := &host{tt: tt}
	hp.input(input{Kind: "pressedown", X: 40, Y: 30})
	hp.input(input{Kind: "pressup", X: 40, Y: 30})
	hp.mu.Lock()
	got := append([]string(nil), hp.navLog...)
	hp.mu.Unlock()
	if len(got) != 1 || got[0] != "Button" {
		t.Fatalf("real click navLog = %v, want [Button]", got)
	}
	// A drag that releases away from the press label is not a navigation click.
	hp.input(input{Kind: "pressedown", X: 40, Y: 30})
	hp.input(input{Kind: "pressup", X: 200, Y: 200})
	hp.mu.Lock()
	n := len(hp.navLog)
	hp.mu.Unlock()
	if n != 1 {
		t.Fatalf("drag added a navigation entry: %d", n)
	}
}

type roundTripApp struct{ loaded int }

func (*roundTripApp) SaveState() ([]byte, error) { return []byte(`{"x":1}`), nil }
func (a *roundTripApp) LoadState([]byte) error   { a.loaded++; return nil }

func TestRestoreStateReportsConsumedAndSkipsPointerReplay(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "state.json")
	if err := os.WriteFile(file, []byte(`{"x":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	app := &roundTripApp{}
	consumed := restoreState(Options{StateFile: file, App: app})
	if !consumed || app.loaded != 1 {
		t.Fatalf("restoreState consumed=%v loaded=%d, want true/1", consumed, app.loaded)
	}
	tt := &fakeTester{labels: []string{"Increment"}, rects: map[string]rect{"Increment": {X: 5, Y: 5, W: 90, H: 30}}}
	hp := &host{tt: tt, opt: Options{App: app}}
	hp.input(input{Kind: "pressedown", X: 20, Y: 20})
	hp.input(input{Kind: "pressup", X: 20, Y: 20})
	if len(hp.navLog) != 0 {
		t.Fatalf("real click on a SaveState app was logged for replay: %v", hp.navLog)
	}
}
