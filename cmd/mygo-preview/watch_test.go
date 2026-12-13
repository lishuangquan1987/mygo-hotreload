package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A same-length overwrite whose LastWriteTime does not move must still count
// as a source change. This is the edit the in-place text patch exists for,
// and NTFS may defer the metadata update that a clock-based poller reads.
func TestSourcesChangedIgnoresMtime(t *testing.T) {
	root := t.TempDir()
	f := filepath.Join(root, "a.go")
	if err := os.WriteFile(f, []byte("package a\n\nvar s = \"保存\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	g := &gen{root: root}
	g.rememberSources()
	if g.sourcesChanged() {
		t.Fatal("unchanged tree reported as changed")
	}
	if err := os.WriteFile(f, []byte("package a\n\nvar s = \"储存\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Force the stale-mtime case even on filesystems that would update it.
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(f, past, past); err != nil {
		t.Fatal(err)
	}
	if !g.sourcesChanged() {
		t.Fatal("same-length edit with unchanged mtime was not detected")
	}
	old, fresh, ok := g.textOnlyChange()
	if !ok || old != "保存" || fresh != "储存" {
		t.Fatalf("textOnlyChange = %q->%q ok=%v, want 保存->储存", old, fresh, ok)
	}
}

// The watcher reports a same-length overwrite as an event, which is why the
// tool no longer relies on modification times to notice saves.
func TestWatcherSeesSameLengthOverwrite(t *testing.T) {
	root := t.TempDir()
	f := filepath.Join(root, "a.go")
	if err := os.WriteFile(f, []byte("package a\n\nvar s = \"保存\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	w, err := newSourceWatcher(root, 20*time.Millisecond)
	if err != nil {
		t.Skipf("fsnotify unavailable: %v", err)
	}
	defer w.Close()
	time.Sleep(100 * time.Millisecond) // let the watch register
	if err := os.WriteFile(f, []byte("package a\n\nvar s = \"储存\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	select {
	case name := <-w.changed:
		if name != "a.go" {
			t.Fatalf("reported %s, want a.go", name)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no change event for a same-length overwrite")
	}
}
