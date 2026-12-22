package main

// Event-driven source watching for the preview tool.
//
// The predecessor polled every .go file's ModTime every 150ms. That misses a
// whole class of edits: on NTFS an in-place overwrite of the same length can
// leave LastWriteTime where it was (the metadata update is deferred), and a
// same-length literal edit — the one case the in-place text patch exists for
// — is exactly such an overwrite. fsnotify goes through ReadDirectoryChangesW /
// inotify / FSEvents, which report the write itself, so it sees what the
// clock-based poller cannot.
//
// The mtime poll stays as a fallback: a filesystem without change events
// (some network shares, some containers) degrades to the old behaviour rather
// than to "nothing ever reloads".

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/fsnotify/fsnotify"
)

// sourceWatcher reports .go changes under one project root.
type sourceWatcher struct {
	fsw  *fsnotify.Watcher
	root string
	// quiet is the fallback poll interval; the debounce is adaptive and
	// never waits longer than maxQuiet for a burst to settle.
	quiet    time.Duration
	maxQuiet time.Duration
	// changed receives one value per debounced change burst; it has a buffer
	// of one so a change that arrives while the supervisor is building is
	// not lost, and not doubled either.
	changed chan string
	roots   map[string]bool
	closed  chan struct{}
	// lastDebounce is how long the most recent burst was held before it was
	// handed over: latency between the save and the rebuild, which the
	// supervisor's round timing reports as its own phase.
	lastDebounce atomic.Int64
}

// newSourceWatcher watches root. The returned channel receives the name of
// the first file of each change burst, after the burst goes quiet.
func newSourceWatcher(root string, interval time.Duration) (*sourceWatcher, error) {
	fsw, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	w := &sourceWatcher{
		fsw: fsw, root: root, quiet: interval,
		// A save is normally 1–3 writes a few ms apart. Waiting a full poll
		// interval (150 ms) before even looking at the disk was most of the
		// edit-to-visible latency for a one-save edit; settle in ~30 ms of
		// silence instead, but never hold a continuous stream of writes
		// longer than maxQuiet.
		maxQuiet: 120 * time.Millisecond,
		changed:  make(chan string, 1),
		roots:    map[string]bool{},
		closed:   make(chan struct{}),
	}
	w.addTree(root)
	if !w.roots[filepath.Clean(root)] {
		w.fsw.Close()
		return nil, fmt.Errorf("watch %s: no directory watch could be registered", root)
	}
	go w.loop()
	return w, nil
}

func (w *sourceWatcher) Close() {
	select {
	case <-w.closed:
	default:
		close(w.closed)
		w.fsw.Close()
	}
}

// debounce reports how long the last change burst was held before delivery.
func (w *sourceWatcher) debounce() time.Duration {
	return time.Duration(w.lastDebounce.Load())
}

// addTree registers every directory under root. Directories created later are
// picked up from their Create event, so a brand-new package starts rebuilding.
func (w *sourceWatcher) addTree(root string) {
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		if p != root && skipDirName(d.Name()) {
			return filepath.SkipDir
		}
		if err := w.fsw.Add(p); err == nil {
			w.roots[filepath.Clean(p)] = true
		}
		return nil
	})
}

// skipDirName mirrors watchFiles: the preview's own output, dependencies and
// test data are not sources.
func skipDirName(name string) bool {
	switch name {
	case "vendor", "node_modules", "testdata":
		return true
	}
	return strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_")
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

// loop is single-goroutine: the pending flag and debounce timer live on the
// stack, so there is nothing to lock and no way for two saves to double-fire.
func (w *sourceWatcher) loop() {
	var (
		pending string
		timer   *time.Timer
		timerC  <-chan time.Time
		burstAt time.Time
	)
	arm := func() {
		quiet := 30 * time.Millisecond
		// Debounce from the last write, but never stretch the wait for one
		// burst (a long stream of writes, e.g. a generator) past maxQuiet.
		if rem := w.maxQuiet - time.Since(burstAt); rem < quiet {
			quiet = rem
			if quiet < 5*time.Millisecond {
				quiet = 5 * time.Millisecond
			}
		}
		if timer == nil {
			timer = time.NewTimer(quiet)
			timerC = timer.C
			return
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(quiet)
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
			if ev.Op&fsnotify.Create != 0 {
				if fi, err := os.Stat(ev.Name); err == nil && fi.IsDir() && !skipDirName(filepath.Base(ev.Name)) {
					w.addTree(ev.Name)
					continue
				}
			}
			if ev.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Rename|fsnotify.Remove) == 0 {
				continue
			}
			base := filepath.Base(ev.Name)
			if !strings.HasSuffix(base, ".go") || strings.HasSuffix(base, "_test.go") ||
				strings.HasPrefix(base, "_") {
				continue
			}
			if pending == "" {
				pending = filepath.Base(ev.Name)
				burstAt = time.Now()
			}
			arm()

		case <-timerC:
			timerC = nil
			if pending != "" {
				w.lastDebounce.Store(int64(time.Since(burstAt)))
			}
			if pending == "" {
				continue
			}
			name := pending
			pending = ""
			select {
			case w.changed <- name:
			default: // a burst is already queued: this one joins it
			}

		case err, ok := <-w.fsw.Errors:
			if !ok {
				return
			}
			_ = err // a lost watch (deleted dir) is recovered by the next rebuild's addTree

		case <-w.closed:
			return
		}
	}
}
