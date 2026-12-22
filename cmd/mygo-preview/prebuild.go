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
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

type prebuildEntry struct {
	stamp        string
	exe          string
	root         string // immutable directory holding exe, overlays and snapshots
	overlay      map[string]string
	manifest     map[string]fileSites
	instrumented bool
}

type prebuildState struct {
	mu        sync.Mutex
	buf       map[string]string
	cache     map[string]*prebuildEntry
	order     []string
	queued    bool
	closed    bool
	lastOffer time.Time
	lastNote  string
}

func newPrebuildState() *prebuildState {
	return &prebuildState{buf: map[string]string{}, cache: map[string]*prebuildEntry{}}
}

// offer records an editor buffer. file is the absolute path, text its full
// content. clear forgets a document's buffer (save/close). The first offer
// schedules a background build; the worker debounces until offers go quiet.
func (g *gen) offerBuffer(file, text string, clear bool) error {
	pre := g.pre
	if pre == nil || g.noValues {
		return nil
	}
	actual, watched := g.watchedPath(file)
	abs, _ := filepath.Abs(file)
	if !clear && !watched {
		return fmt.Errorf("buffer: %q is not a watched Go source", file)
	}
	if !clear {
		if b, err := os.ReadFile(actual); err == nil && string(b) == text {
			clear = true // reverted to disk: do not keep a stale what-if
		}
	}
	pre.mu.Lock()
	if clear {
		if watched {
			delete(pre.buf, actual)
		} else if abs != "" {
			// The file may have been deleted or renamed since the offer. A
			// clear must still release that path's buffer/quota.
			for path := range pre.buf {
				if g.samePath(path, abs) {
					delete(pre.buf, path)
				}
			}
		}
	} else {
		const maxBufferedDocs = 64
		if _, exists := pre.buf[actual]; !exists && len(pre.buf) >= maxBufferedDocs {
			pre.mu.Unlock()
			return fmt.Errorf("buffer: too many unsaved Go documents (max %d)", maxBufferedDocs)
		}
		pre.buf[actual] = text
		pre.lastOffer = time.Now()
	}
	if clear && len(pre.buf) == 0 {
		pre.mu.Unlock()
		return nil // any queued worker will notice the empty map and exit
	}
	if pre.queued || pre.closed {
		pre.mu.Unlock()
		return nil
	}
	pre.queued = true
	pre.mu.Unlock()
	go g.prebuildLoop()
	return nil
}

// stopPrebuild ends the background worker on shutdown.
func (g *gen) stopPrebuild() {
	if g.pre == nil {
		return
	}
	g.pre.mu.Lock()
	g.pre.closed = true
	g.pre.mu.Unlock()
	// The cache is process-local; remove its disk state on shutdown. (Startup
	// also clears it to cover crashes and killed processes.)
	_ = os.RemoveAll(filepath.Join(g.dir, "prebuild"))
	_ = os.RemoveAll(filepath.Join(g.dir, "adopted"))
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
		// Real debounce: an offer during the sleep resets the quiet window.
		if !pre.lastOffer.IsZero() && time.Since(pre.lastOffer) < 400*time.Millisecond {
			pre.mu.Unlock()
			continue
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
	if pre == nil {
		return
	}
	if g.dir == "" {
		return
	}
	preDir := filepath.Join(g.dir, "prebuild")
	// Snapshot the serialized state the supervisor owns. A speculative
	// clone has its own gen; sharing the maps directly would race with a
	// save landing in the middle of a build. The epoch pins it: if the
	// supervisor regenerates or installs while we compile, the result
	// belongs to a source state that has already moved on and is dropped.
	baseOverlay, transformedMain, epoch, target, entryCfg, snapViews, snapCross := g.snapshotGen()
	override := map[string][]byte{}
	textByPath := map[string]string{}
	for f, text := range buf {
		verbosef("prebuild: offered %q (root %q, transformed %q)", f, g.root, transformedMain)
		actual, ok := g.watchedPath(f)
		if !ok {
			verbosef("prebuild: ignored %q (not a watched Go source)", f)
			continue
		}
		onDisk, err := os.ReadFile(actual)
		if err == nil && string(onDisk) == text {
			continue
		}
		override[actual] = []byte(text)
		textByPath[actual] = text
		verbosef("prebuild: canonical %q, main=%v", actual, transformedMain != "" && g.samePath(actual, transformedMain))
	}
	if len(override) == 0 {
		return
	}
	stampGen := &gen{
		root:            g.root,
		modfile:         g.modfile,
		hostPkg:         g.hostPkg,
		transformedMain: transformedMain,
		bufOverride:     override,
	}
	stamp := stampGen.sourceStamp()
	pre.mu.Lock()
	_, have := pre.cache[stamp]
	pre.mu.Unlock()
	if have {
		return
	}
	// Every cache entry owns a directory named by its stamp. Nothing may
	// overwrite another entry's overlays while it is cached or being consumed.
	entryDir := filepath.Join(preDir, "entry-"+stamp)
	_ = os.RemoveAll(entryDir)
	if err := os.MkdirAll(entryDir, 0o755); err != nil {
		return
	}
	cleanup := func() { _ = os.RemoveAll(entryDir) }
	buildTarget := target
	if transformedMain == "" {
		// Library mode has no main-file overlay; its generated wrapper lives
		// in the supervisor's lib directory. Copy that directory so the build
		// never compiles a file the next setup round is rewriting.
		if !strings.HasPrefix(target, "./") {
			cleanup()
			return
		}
		libSrc := filepath.Join(g.root, filepath.FromSlash(strings.TrimPrefix(target, "./")))
		libDst := filepath.Join(entryDir, "target")
		if err := copyTree(libSrc, libDst); err != nil {
			cleanup()
			return
		}
		rel, err := filepath.Rel(g.root, libDst)
		if err != nil || strings.HasPrefix(rel, "..") {
			cleanup()
			return
		}
		buildTarget = "./" + filepath.ToSlash(rel)
	}

	// Snapshot all generated inputs (the entry, transformed main, etc.) too:
	// the supervisor may regenerate them concurrently while this build runs.
	base := map[string]string{}
	mainBuffered := false
	var mainInfo *mainInfo
	if transformedMain != "" {
		for f := range textByPath {
			if g.samePath(f, transformedMain) {
				mainBuffered = true
				break
			}
		}
	}
	buildCross := snapCross
	buildViews := snapViews
	entryNeedsRegen := mainBuffered
	if g.proj != nil {
		freshViews := g.proj.allViews(g.proj.refreshParsed(override))
		if !sameViewInfos(freshViews, snapViews) {
			buildViews = freshViews
			entryNeedsRegen = true
		}
		otherPkgBuffered := false
		for f := range textByPath {
			if !g.samePath(filepath.Dir(f), g.proj.pkgDir) {
				otherPkgBuffered = true
				break
			}
		}
		if otherPkgBuffered {
			buildCross = collectCrossViewsOverlay(g.root, g.proj.path, g.proj.pkgDir, override)
			if !sameCrossViews(buildCross, snapCross) {
				entryNeedsRegen = true
			}
		}
	}
	for orig, dst := range baseOverlay {
		if mainBuffered && g.samePath(orig, transformedMain) {
			continue // replaced by this buffer below
		}
		snap := filepath.Join(entryDir, "generated", prebuildFileName(orig, dst))
		if err := os.MkdirAll(filepath.Dir(snap), 0o755); err != nil {
			cleanup()
			return
		}
		if err := copyFile(dst, snap); err != nil {
			cleanup()
			return
		}
		base[orig] = snap
	}
	for f, text := range textByPath {
		if transformedMain != "" && g.samePath(f, transformedMain) {
			// main.go is compiled through the generated entry transform.
			out, info, terr := transformMain([]byte(text), f)
			if terr != nil {
				cleanup()
				return
			}
			dst := filepath.Join(entryDir, "app", "main_preview.go.txt")
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				cleanup()
				return
			}
			if err := os.WriteFile(dst, out, 0o644); err != nil {
				cleanup()
				return
			}
			verbosef("prebuild: wrote main snapshot %s (%d bytes)", dst, len(out))
			mainInfo = &info
			for k := range base {
				if g.samePath(k, f) {
					delete(base, k)
				}
			}
			base[f] = dst
			continue
		}
		dst := filepath.Join(entryDir, "src", prebuildFileName(f, f))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			cleanup()
			return
		}
		if err := os.WriteFile(dst, []byte(text), 0o644); err != nil {
			cleanup()
			return
		}
		// This mapping is what makes logic-only edits in files with zero
		// instrumentable sites visible to the speculative build.
		base[f] = dst
	}
	if mainBuffered {
		// The generated entry embeds values derived from main.go (window size,
		// whether previewMain exists). A buffered change to those must get an
		// entry matching the what-if main, not the supervisor's old one.
		if mainInfo == nil || entryCfg == nil || g.proj == nil {
			cleanup()
			return
		}
		entryCfg.mainInfo = *mainInfo
		if mainInfo.Width > 0 && !entryCfg.sizeSet {
			entryCfg.width = mainInfo.Width
		}
		if mainInfo.Height > 0 && !entryCfg.sizeSet {
			entryCfg.height = mainInfo.Height
		}
	}
	if entryNeedsRegen {
		if entryCfg == nil || g.proj == nil {
			cleanup()
			return
		}
		entryGen := &gen{
			root: g.root, dir: entryDir, hostPkg: g.hostPkg, proj: g.proj,
			views: buildViews, crossViews: buildCross,
			state: g.state, navFile: g.navFile,
		}
		entryBytes := entryGen.appEntry(entryCfg, g.proj)
		entryDst := filepath.Join(entryDir, "app", "entry.go.txt")
		if err := os.MkdirAll(filepath.Dir(entryDst), 0o755); err != nil {
			cleanup()
			return
		}
		if err := os.WriteFile(entryDst, entryBytes, 0o644); err != nil {
			cleanup()
			return
		}
		entryKey := filepath.Join(g.proj.pkgDir, "zz_preview_entry.go")
		delete(base, entryKey)
		base[entryKey] = entryDst
	}

	// -modfile derives the sum file beside the mod file. Snapshot both so the
	// build never reads the supervisor's live, concurrently rewritten copies.
	buildMod := filepath.Join(entryDir, "build.mod")
	if err := copyFile(g.modfile, buildMod); err != nil {
		cleanup()
		return
	}
	buildSum := filepath.Join(entryDir, "build.sum")
	if b, err := os.ReadFile(g.sumfile); err == nil {
		if err := os.WriteFile(buildSum, b, 0o644); err != nil {
			cleanup()
			return
		}
	}

	g2 := &gen{
		root:            g.root,
		dir:             entryDir,
		modfile:         buildMod,
		sumfile:         buildSum,
		overlay:         filepath.Join(entryDir, "overlay.json"),
		target:          buildTarget,
		hostPkg:         g.hostPkg,
		proj:            g.proj,
		tag:             g.tag,
		state:           g.state,
		navFile:         g.navFile,
		views:           buildViews,
		crossViews:      buildCross,
		baseOverlay:     base,
		transformedMain: transformedMain,
		bufOverride:     override,
		buildOut:        filepath.Join(entryDir, "cache.tmp.exe"),
	}
	if err := g2.instrument(nil); err != nil {
		verbosef("prebuild: instrument: %v", err)
		cleanup()
		return
	}
	if g.epochNow() != epoch {
		verbosef("prebuild: discarded (sources moved on)")
		cleanup()
		return
	}
	if !g2.instrumented || g2.instOverlay == nil {
		cleanup()
		return
	}
	if _, _, err := g2.build(); err != nil {
		verbosef("prebuild: speculative build failed (ignored): %v", err)
		cleanup()
		return
	}
	exe := filepath.Join(entryDir, "cache.exe")
	if err := os.Rename(g2.buildOut, exe); err != nil {
		cleanup()
		return
	}
	entry := &prebuildEntry{stamp: stamp, exe: exe, root: entryDir, overlay: g2.instOverlay, manifest: g2.manifest, instrumented: g2.instrumented}
	pre.mu.Lock()
	if g.epochNow() != epoch {
		pre.mu.Unlock()
		cleanup()
		return
	}
	// Do not let a stale order entry for the same stamp evict this one later.
	order := pre.order[:0]
	for _, s := range pre.order {
		if s != stamp {
			order = append(order, s)
		}
	}
	pre.order = order
	pre.cache[stamp] = entry
	pre.order = append(pre.order, stamp)
	// Keep at most four speculative builds; older ones are deleted.
	for len(pre.order) > 4 {
		old := pre.order[0]
		pre.order = pre.order[1:]
		if e := pre.cache[old]; e != nil {
			_ = os.RemoveAll(e.root)
		}
		delete(pre.cache, old)
	}
	pre.mu.Unlock()
	if os.Getenv("MYGO_PREVIEW_VERBOSE") != "" {
		fmt.Printf("%s  prebuild: cached %s (%d sites)\n", g.tag, filepath.Base(entryDir), len(g2.manifest))
	}
}

func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		return copyFile(path, target)
	})
}

func sameCrossViews(a, b []crossView) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func sameViewInfos(a, b []viewInfo) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// prebuildFileName keeps snapshots in a per-entry directory without collisions:
// two packages can both contain main.go.
func prebuildFileName(path, original string) string {
	sum := sha1.Sum([]byte(path))
	return hex.EncodeToString(sum[:8]) + "-" + filepath.Base(original)
}

// snapshotGen copies the generated-file state under the supervisor's lock.
func (g *gen) snapshotGen() (map[string]string, string, int64, string, *config, []viewInfo, []crossView) {
	g.srcMu.Lock()
	defer g.srcMu.Unlock()
	base := make(map[string]string, len(g.baseOverlay))
	for k, v := range g.baseOverlay {
		base[k] = v
	}
	var cfg *config
	if g.entryConfig != nil {
		c := *g.entryConfig
		cfg = &c
	}
	views := append([]viewInfo(nil), g.views...)
	cross := append([]crossView(nil), g.crossViews...)
	return base, g.transformedMain, g.preEpoch, g.target, cfg, views, cross
}

func (g *gen) epochNow() int64 {
	g.srcMu.Lock()
	defer g.srcMu.Unlock()
	return g.preEpoch
}

// lookupPrebuild takes the speculative build matching the sources now on disk,
// if any. The entry is removed from the cache under the lock, so the worker
// cannot evict its executable while the supervisor is installing it. The stamp
// covers the same inputs as sourceStamp, so a hit describes this saved state.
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
				if len(k) >= 12 {
					keys = append(keys, k[:12])
				}
			}
			fmt.Printf("%s  prebuild: miss %s (have %v)\n", g.tag, stamp[:12], keys)
		}
		return nil
	}
	if _, err := os.Stat(entry.exe); err != nil {
		delete(pre.cache, stamp)
		order := pre.order[:0]
		for _, s := range pre.order {
			if s != stamp {
				order = append(order, s)
			}
		}
		pre.order = order
		if entry.root != "" {
			_ = os.RemoveAll(entry.root)
		}
		return nil
	}
	delete(pre.cache, stamp)
	order := pre.order[:0]
	for _, s := range pre.order {
		if s != stamp {
			order = append(order, s)
		}
	}
	pre.order = order
	return entry
}

// adoptPrebuild copies the consumed entry's overlays into a stable directory
// owned by the supervisor. The cache directory can then be removed, and the
// g.instOverlay paths remain valid for later same-stamp reuse.
func (g *gen) adoptPrebuild(pre *prebuildEntry) error {
	if pre == nil || pre.root == "" {
		return fmt.Errorf("prebuild: entry has no snapshot directory")
	}
	destRoot := filepath.Join(g.dir, "adopted", pre.stamp)
	_ = os.RemoveAll(destRoot)
	if err := os.MkdirAll(destRoot, 0o755); err != nil {
		return err
	}
	overlay := make(map[string]string, len(pre.overlay))
	rootClean := filepath.Clean(pre.root)
	for orig, dst := range pre.overlay {
		rel, err := filepath.Rel(rootClean, filepath.Clean(dst))
		if err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
			target := filepath.Join(destRoot, rel)
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			if err := copyFile(dst, target); err != nil {
				return err
			}
			overlay[orig] = target
		} else {
			// Generated files such as zz_preview_entry.go may still live in
			// the supervisor's app directory; they are already stable there.
			overlay[orig] = dst
		}
	}
	// Old adopted copies belong to overlays that are no longer current.
	if entries, err := os.ReadDir(filepath.Join(g.dir, "adopted")); err == nil {
		for _, e := range entries {
			if e.Name() != pre.stamp {
				_ = os.RemoveAll(filepath.Join(g.dir, "adopted", e.Name()))
			}
		}
	}
	g.instOverlay = overlay
	g.manifest = pre.manifest
	g.instrumented = pre.instrumented
	g.instStamp = pre.stamp
	return nil
}

// finishPrebuild removes a consumed cache entry after its binary was installed
// and its overlays were copied by adoptPrebuild.
func (g *gen) finishPrebuild(pre *prebuildEntry) {
	if pre != nil && pre.root != "" {
		_ = os.RemoveAll(pre.root)
	}
}

// samePath is the filesystem's identity rule for paths coming from different
// producers (editor URIs, directory walks, overlay keys).
func (g *gen) samePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// watchedPath resolves an editor buffer path to the exact absolute path the
// watcher and overlay use, and rejects sources outside the watched set.
func (g *gen) watchedPath(file string) (string, bool) {
	if !strings.HasSuffix(file, ".go") {
		return "", false
	}
	abs, err := filepath.Abs(file)
	if err != nil {
		return "", false
	}
	for _, f := range watchFiles(g.root) {
		af, err := filepath.Abs(f)
		if err == nil && g.samePath(af, abs) {
			return filepath.Clean(af), true
		}
	}
	return "", false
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

// parseBufferRequest decodes the extension's /buffer payload. clear removes a
// document's unsaved offer when it is saved or closed.
func parseBufferRequest(body []byte) (file, text string, clear bool, err error) {
	var in struct {
		File  string `json:"file"`
		Text  string `json:"text"`
		Clear bool   `json:"clear"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return "", "", false, err
	}
	if in.File == "" || !strings.HasSuffix(in.File, ".go") {
		return "", "", false, fmt.Errorf("buffer: not a .go file")
	}
	return in.File, in.Text, in.Clear, nil
}
