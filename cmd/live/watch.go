package main

// Event-driven watching. The predecessor polled every .go file in the tree
// every 250ms (and needed two quiet ticks to be sure), which cost 0-500ms of
// latency and a full-tree stat per tick. inotify/FSEvents/ReadDirectoryChangesW
// deliver the same information in ~1ms and only when something happens —
// which is exactly the difference between "mygo dev" and gopls.

import (
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
)

type watcher struct {
	fsw     *fsnotify.Watcher
	dir     string
	theme   string // absolute path, may be ""
	onGo    func()
	onTheme func()
	quiet   time.Duration

	mu    sync.Mutex
	roots map[string]bool
}

func newWatcher(dir, theme string) (*watcher, error) {
	fsw, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	w := &watcher{
		fsw: fsw, dir: dir, theme: theme,
		roots: map[string]bool{}, quiet: 180 * time.Millisecond,
	}
	w.addTree(dir)
	go w.loop()
	return w, nil
}

func (w *watcher) Close() error { return w.fsw.Close() }

// addTree registers every directory under root. Directories created later are
// picked up from their Create event, so a brand-new package starts rebuilding.
func (w *watcher) addTree(root string) {
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		if p != root && skipDir(d.Name()) {
			return filepath.SkipDir
		}
		w.add(p)
		return nil
	})
}

func (w *watcher) add(dir string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.roots[dir] {
		return
	}
	if err := w.fsw.Add(dir); err == nil {
		w.roots[dir] = true
	}
}

func skipDir(name string) bool {
	switch name {
	case ".git", "node_modules", "vendor", "testdata", ".mygopreview", "mygopreview", ".idea", ".vscode":
		return true
	}
	return strings.HasPrefix(name, ".")
}

// noise filters the write-temp-rename dance every editor does, so one save
// does not turn into three rebuilds.
func noise(path string) bool {
	base := filepath.Base(path)
	if strings.HasPrefix(base, ".") || strings.HasPrefix(base, ".#") || base == "4913" {
		return true // hidden temp files, emacs lockfiles, vim's write probe
	}
	for _, suf := range []string{"~", ".swp", ".swx", ".tmp", ".part", ".crswap", ".goutputstream"} {
		if strings.HasSuffix(base, suf) {
			return true
		}
	}
	return false
}

// loop is single-goroutine: pending flags and the debounce timer live on the
// stack, so there is nothing to lock and no way for two saves to double-fire.
func (w *watcher) loop() {
	var (
		pendGo, pendTheme bool
		timer             *time.Timer
		timerC            <-chan time.Time
	)
	arm := func() {
		if timer == nil {
			timer = time.NewTimer(w.quiet)
			timerC = timer.C
			return
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(w.quiet)
		timerC = timer.C
	}

	for {
		select {
		case ev, ok := <-w.fsw.Events:
			if !ok {
				return
			}
			if noise(ev.Name) {
				continue
			}
			if ev.Op&(fsnotify.Remove|fsnotify.Rename) != 0 {
				// fsnotify drops the watch of a removed/renamed directory;
				// forget it so a later directory with the same path is re-added.
				w.mu.Lock()
				delete(w.roots, ev.Name)
				w.mu.Unlock()
			}
			if ev.Op&(fsnotify.Create|fsnotify.Rename) != 0 {
				if fi, err := os.Stat(ev.Name); err == nil && fi.IsDir() && !skipDir(filepath.Base(ev.Name)) {
					w.addTree(ev.Name)
					// A directory moved/checked out into the tree already
					// contains .go files; watching it alone does not produce
					// per-file events for content that was already there.
					if treeHasGo(ev.Name) {
						pendGo = true
						arm()
					}
					continue
				}
			}
			if ev.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Rename|fsnotify.Remove) == 0 {
				continue
			}
			name := filepath.Clean(ev.Name)
			switch {
			case w.theme != "" && name == w.theme:
				pendTheme = true
				arm()
			case strings.HasSuffix(name, ".go") &&
				!strings.Contains(name, string(filepath.Separator)+".mygopreview"+string(filepath.Separator)) &&
				!strings.Contains(name, string(filepath.Separator)+"mygopreview"+string(filepath.Separator)):
				pendGo = true
				arm()
			}

		case <-timerC:
			timerC = nil
			g, t := pendGo, pendTheme
			pendGo, pendTheme = false, false
			if g && w.onGo != nil {
				go w.onGo()
			}
			if t && w.onTheme != nil {
				go w.onTheme()
			}

		case err, ok := <-w.fsw.Errors:
			if !ok {
				return
			}
			log.Printf("watch: %v", err)
		}
	}
}

func treeHasGo(root string) bool {
	found := false
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if p != root && skipDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		base := filepath.Base(p)
		if strings.HasSuffix(base, ".go") && !strings.HasSuffix(base, "_test.go") &&
			!strings.HasPrefix(base, ".") && !strings.HasPrefix(base, "_") {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	return found
}
