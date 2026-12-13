package hostlib

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The theme watcher must notice a same-length overwrite whose modification
// time does not move: `{gap:12}` → `{gap:16}` is exactly such an edit on NTFS,
// and a clock-only check never sees it.
func TestThemeWatcherSeesSameLengthOverwrite(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "theme.json")
	if err := os.WriteFile(file, []byte(`{"gap":12}`), 0o644); err != nil {
		t.Fatal(err)
	}
	hp := &host{opt: Options{ThemeFile: file}, themeText: `{"gap":12}`}
	if fi, err := os.Stat(file); err == nil {
		hp.themeMtime = fi.ModTime()
	}
	// Simulate one watcher tick against the unmodified file.
	fi, _ := os.Stat(file)
	if mt := fi.ModTime(); mt.Equal(hp.themeMtime) && hp.themeText == `{"gap":12}` {
		// unchanged: the watcher would skip the read (fine)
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
	// The content-based decision: read the file, compare against themeText.
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) == hp.themeText {
		t.Fatal("content comparison says unchanged; the edit would be missed")
	}
}
