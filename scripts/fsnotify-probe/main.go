package main

// Checks that fsnotify on this platform reports a same-length overwrite whose
// LastWriteTime does not move (NTFS can defer the metadata update). Run:
//
//	go run ./scripts/fsnotify-probe

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/fsnotify/fsnotify"
)

func main() {
	dir, _ := os.MkdirTemp("", "fsp")
	defer os.RemoveAll(dir)
	f := filepath.Join(dir, "a.go")
	_ = os.WriteFile(f, []byte("package a\n\nvar s = \"保存\"\n"), 0o644)
	w, err := fsnotify.NewWatcher()
	if err != nil {
		panic(err)
	}
	defer w.Close()
	if err := w.Add(dir); err != nil {
		panic(err)
	}
	time.Sleep(200 * time.Millisecond)
	before, _ := os.Stat(f)
	_ = os.WriteFile(f, []byte("package a\n\nvar s = \"储存\"\n"), 0o644)
	after, _ := os.Stat(f)
	fmt.Printf("mtime moved: %v\n", !before.ModTime().Equal(after.ModTime()))
	select {
	case ev := <-w.Events:
		fmt.Printf("event: %v %v\n", ev.Op, filepath.Base(ev.Name))
	case <-time.After(2 * time.Second):
		fmt.Println("NO EVENT within 2s")
	}
}
