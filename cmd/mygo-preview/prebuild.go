package main

// prebuild.go: editor-driven speculative builds.
//
// The editor extension sees unsaved buffer text before the file reaches the
// disk. It posts the buffer to the tool's control server (/buffer). While the
// designer keeps typing, the tool quietly builds the what-if snapshot into a
// cache entry (.mygopreview/prebuild/cache-<stamp>.exe + its instrumented
// overlay). When the save lands on disk, the supervisor's normal change path
// finds the source stamp in the cache and installs that binary: no wait for
// the compile. A discarded buffer simply leaves an unused cache entry (the
// last few are kept and pruned). A build error for a speculative buffer is
// ignored on purpose: the designer is mid-edit, and the status bar must not
// flash red for code that was never saved.

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type prebuildEntry struct {
	stamp        string
	exe          string
	overlay      map[string]string
	manifest     map[string]fileSites
	instrumented bool
}

type prebuildState struct {
	mu       sync.Mutex
	buf      map[string]string
	cache    map[string]*prebuildEntry
	order    []string
	queued   bool
	closed   bool
	lastNote string
}

func newPrebuildState() *prebuildState {
	return &prebuildState{buf: map[string]string{}, cache: map[string]*prebuildEntry{}}
}

// offer records an editor buffer. file is the absolute path, text its full
// content. The first offer of any buffer schedules a background build.
func (g *gen) offerBuffer(file, text string) {
	pre := g.pre
	if pre == nil || g.noValues {
		return
	}
	pre.mu.Lock()
	pre.buf[file] = text
	if pre.queued || pre.closed {
		pre.mu.Unlock()
		return
	}
	pre.queued = true
	pre.mu.Unlock()
	go g.prebuildLoop()
}

// stopPrebuild ends the background worker on shutdown.
func (g *gen) stopPrebuild() {
	if g.pre == nil {
		return
	}
	g.pre.mu.Lock()
	g.pre.closed = true
	g.pre.mu.Unlock()
}

// prebuildLoop debounces offers: a designer typing a word must not start a
// build per keystroke. 400 ms of quiet after the last offer triggers one.
func (g *gen) prebuildLoop() {
	pre := g.pre
	for {
		time.Sleep(400 * time.Millisecond)
		pre.mu.Lock()
		if pre.closed {
			pre.queued = false
			pre.mu.Unlock()
			return
		}
		buf := make(map[string]string, len(pre.buf))
		for k, v := range pre.buf {
			buf[k] = v
		}
		pre.mu.Unlock()
		g.prebuildOnce(buf)
		pre.mu.Lock()
		// If another offer arrived while building, go round again.
		same := len(pre.buf) == len(buf)
		if same {
			for k, v := range buf {
				if pre.buf[k] != v {
					same = false
					break
				}
			}
		}
		if same {
			pre.queued = false
			pre.mu.Unlock()
			return
		}
		pre.mu.Unlock()
	}
}

// prebuildOnce clones the generator against the what-if sources and builds.
func (g *gen) prebuildOnce(buf map[string]string) {
	pre := g.pre
	preDir := filepath.Join(g.dir, "prebuild")
	if preDir == "" || g.dir == "" {
		return
	}
	// Snapshot the serialized state the supervisor owns. A speculative
	// clone has its own gen; sharing the maps directly would race with a
	// save landing in the middle of a build. The epoch pins it: if the
	// supervisor regenerates or installs while we compile, the result
	// belongs to a source state that has already moved on and is dropped.
	baseOverlay, transformedMain, epoch := g.snapshotGen()
	override := map[string][]byte{}
	changed := false
	for f, text := range buf {
		verbosef("prebuild: offered %q (root %q, transformed %q)", f, g.root, transformedMain)
		onDisk, err := os.ReadFile(f)
		if err == nil && string(onDisk) == text {
			continue
		}
		if strings.EqualFold(filepath.Clean(f), filepath.Clean(transformedMain)) {
			// The app's main file is compiled through the generated entry
			// transform: write the what-if transformed copy into the
			// speculative dir and point the clone's overlay at it.
			out, _, terr := transformMain([]byte(text), f)
			if terr != nil {
				return
			}
			if err := os.MkdirAll(filepath.Join(preDir, "app"), 0o755); err != nil {
				return
			}
			dst := filepath.Join(preDir, "app", "main_preview.go.txt")
			if err := os.WriteFile(dst, out, 0o644); err != nil {
				return
			}
			for k := range baseOverlay {
				if strings.EqualFold(filepath.Clean(k), filepath.Clean(f)) {
					baseOverlay[k] = dst
				}
			}
			if _, ok := baseOverlay[f]; !ok {
				baseOverlay[f] = dst
			}
			// The stamp must describe what the editor would save: the
			// untransformed buffer, exactly like the disk file after save.
			override[f] = []byte(text)
			changed = true
			continue
		}
		override[f] = []byte(text)
		changed = true
	}
	if !changed {
		return
	}
	g2 := &gen{
		root:            g.root,
		dir:             preDir,
		modfile:         g.modfile,
		overlay:         filepath.Join(preDir, "overlay.json"),
		target:          g.target,
		hostPkg:         g.hostPkg,
		proj:            g.proj,
		tag:             g.tag,
		baseOverlay:     baseOverlay,
		transformedMain: transformedMain,
		bufOverride:     override,
		buildOut:        filepath.Join(preDir, "cache.tmp.exe"),
	}
	if err := os.MkdirAll(preDir, 0o755); err != nil {
		return
	}
	stamp := g2.sourceStamp()
	pre.mu.Lock()
	_, have := pre.cache[stamp]
	pre.mu.Unlock()
	if have {
		return
	}
	if err := g2.instrument(nil); err != nil {
		verbosef("prebuild: instrument: %v", err)
		return
	}
	if g.epochNow() != epoch {
		verbosef("prebuild: discarded (sources moved on)")
		return
	}
	if !g2.instrumented || g2.instOverlay == nil {
		return
	}
	if _, _, err := g2.build(); err != nil {
		verbosef("prebuild: speculative build failed (ignored): %v", err)
		return
	}
	exe := filepath.Join(preDir, "cache-"+stamp[:12]+".exe")
	if err := os.Rename(g2.buildOut, exe); err != nil {
		os.Remove(g2.buildOut)
		return
	}
	entry := &prebuildEntry{stamp: stamp, exe: exe, overlay: g2.instOverlay, manifest: g2.manifest, instrumented: g2.instrumented}
	pre.mu.Lock()
	if g.epochNow() != epoch {
		pre.mu.Unlock()
		os.Remove(exe)
		return
	}
	pre.cache[stamp] = entry
	pre.order = append(pre.order, stamp)
	// Keep at most four speculative builds; older ones are deleted.
	for len(pre.order) > 4 {
		old := pre.order[0]
		pre.order = pre.order[1:]
		if e := pre.cache[old]; e != nil {
			os.Remove(e.exe)
		}
		delete(pre.cache, old)
	}
	pre.mu.Unlock()
	if os.Getenv("MYGO_PREVIEW_VERBOSE") != "" {
		fmt.Printf("%s  prebuild: cached %s (%d sites)\n", g.tag, filepath.Base(exe), len(g2.manifest))
	}
}

// snapshotGen copies the generated-file state under the supervisor's lock.
func (g *gen) snapshotGen() (map[string]string, string, int64) {
	g.srcMu.Lock()
	defer g.srcMu.Unlock()
	base := make(map[string]string, len(g.baseOverlay))
	for k, v := range g.baseOverlay {
		base[k] = v
	}
	return base, g.transformedMain, g.preEpoch
}

func (g *gen) epochNow() int64 {
	g.srcMu.Lock()
	defer g.srcMu.Unlock()
	return g.preEpoch
}

// dropPrebuild removes one consumed cache entry.
func (g *gen) dropPrebuild(stamp string) {
	pre := g.pre
	if pre == nil {
		return
	}
	pre.mu.Lock()
	delete(pre.cache, stamp)
	pre.mu.Unlock()
}

// lookupPrebuild returns the speculative build matching the sources now on
// disk, if any. The stamp covers the same watched files as sourceStamp, so a
// hit means the cached binary was compiled from exactly this saved state.
func (g *gen) lookupPrebuild() *prebuildEntry {
	pre := g.pre
	if pre == nil {
		return nil
	}
	stamp := g.sourceStamp()
	pre.mu.Lock()
	defer pre.mu.Unlock()
	entry := pre.cache[stamp]
	if entry == nil {
		if os.Getenv("MYGO_PREVIEW_VERBOSE") != "" {
			keys := make([]string, 0, len(pre.cache))
			for k := range pre.cache {
				keys = append(keys, k[:12])
			}
			fmt.Printf("%s  prebuild: miss %s (have %v)\n", g.tag, stamp[:12], keys)
		}
		return nil
	}
	if _, err := os.Stat(entry.exe); err != nil {
		delete(pre.cache, stamp)
		return nil
	}
	return entry
}

// prebuildHash is exposed for tests: a deterministic stamp of the given files.
func prebuildHash(files map[string]string) string {
	h := sha1.New()
	keys := make([]string, 0, len(files))
	for k := range files {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		h.Write([]byte(k))
		h.Write([]byte{0})
		h.Write([]byte(files[k]))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// parseBufferRequest decodes the extension's /buffer payload.
func parseBufferRequest(body []byte) (file, text string, err error) {
	var in struct {
		File string `json:"file"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return "", "", err
	}
	if in.File == "" || !strings.HasSuffix(in.File, ".go") {
		return "", "", fmt.Errorf("buffer: not a .go file")
	}
	return in.File, in.Text, nil
}
