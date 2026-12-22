package main

// instrument.go: design-time literal instrumentation.
//
// Ordinary design edits — a button's label, a colour, a gap or font size, a
// boolean option — are Go literals. Without help each one changes the compiled
// package and forces a full compile-and-link plus a process restart. This file
// makes those edits a value swap instead:
//
//   - every safe literal site in the project's own packages is rewritten to a
//     tiny runtime lookup (package-local __mygoPV* helpers in a generated
//     file, backed by hostlib's value table);
//   - a manifest records, per file, the token index of each site, its kind
//     and its target type;
//   - on a save the tool compares the token streams of the built snapshot and
//     the new source. Identical tokens (comment edits) are a no-op; tokens
//     that differ only at manifest sites become a new value table sent to the
//     running host (POST /api/values); any other difference recompiles.
//
// Instrumentation is conservative: only direct call arguments, composite
// literal values, assignment right-hand sides and return results are
// candidates, and constants-requiring builtins (len, cap, min, max, unsafe…)
// are left alone. If type-checking a package fails, the package is left
// untouched so the real compiler reports the error.

import (
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/scanner"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// site is one instrumented literal, identified inside its file by the token
// stream index of the literal token (comments and whitespace are not tokens).
type site struct {
	Key      uint32 `json:"key"`
	Token    int    `json:"token"`
	Kind     string `json:"kind"` // string | int | uint | float | bool
	Type     string `json:"type"` // Go type expression usable in this file
	Bits     int    `json:"bits,omitempty"`
	Unsigned bool   `json:"unsigned,omitempty"`
}

type fileSites struct {
	File        string `json:"file"`
	Transformed bool   `json:"transformed,omitempty"`
	Sites       []site `json:"sites"`
}

// valueUpdate is the JSON shape hostlib.Value accepts.
type valueUpdate struct {
	Key  uint32  `json:"k"`
	Kind string  `json:"kind"`
	S    string  `json:"s,omitempty"`
	I    int64   `json:"i,omitempty"`
	U    uint64  `json:"u,omitempty"`
	F    float64 `json:"f,omitempty"`
	B    bool    `json:"b,omitempty"`
}

// listPkg is the subset of `go list -json` this file needs.
type listPkg struct {
	ImportPath string
	Dir        string
	Name       string
	Export     string
	GoFiles    []string
	CgoFiles   []string
	Deps       []string
	Standard   bool
	DepOnly    bool
	Error      *listError
	Module     *listModule
}

const pvHelperFile = "zz_preview_values.go"

// instrument prepares the overlay for the current project snapshot: it
// type-checks the module's packages, rewrites safe literal sites, adds a
// package-local helper file to each instrumented package, and writes the
// overlay. The unmodified sources on disk are never touched.
func (g *gen) instrument(cfg *config) error {
	t := time.Now()
	// One snapshot serves the stamp, the listing refresh and the type-check:
	// the supervisor passes the round's; a speculative clone takes its own
	// (read through its unsaved-buffer override).
	snap := g.roundSnapshot
	if snap == nil {
		snap = g.sourcesSnapshot()
	}
	stamp := g.sourceStampFrom(snap)
	if stamp != "" && stamp == g.instStamp {
		// The manifest still describes this exact source snapshot. Rewrite
		// the overlay only when a previous round replaced it (a failed
		// instrumented build fell back to the plain overlay).
		if g.instOverlay != nil {
			return g.writeOverlay(g.instOverlay)
		}
		return g.writeOverlay(g.baseOverlay)
	}
	g.manifest = nil
	g.instrumented = false
	g.instOverlay = nil
	// Any adopted overlay from a consumed prebuild belongs to the old stamp;
	// the caller replacing instStamp is about to build a fresh analysis.
	_ = os.RemoveAll(filepath.Join(g.dir, "adopted"))
	writeBase := func() error { return g.writeOverlay(g.baseOverlay) }
	// The listing must see the plain generated entry, never a previous
	// round's instrumented overlay.
	if err := writeBase(); err != nil {
		return err
	}
	g.phase("插桩.stamp", t)

	t = time.Now()
	pkgs, exports, listing := g.packages(snap, false)
	g.phase("插桩.list", t)
	if listing == nil {
		// Instrumentation is an optimization: a project the tool cannot list
		// here still compiles and reloads the old way.
		verbosef("values: go list failed")
		g.instStamp = stamp
		return writeBase()
	}
	if len(pkgs) == 0 {
		verbosef("values: no local packages to instrument")
		g.instStamp = stamp
		return writeBase()
	}
	g.checkEpoch = listing.key

	// Type-check every local package from source, against the export data of
	// the packages outside the module (see listing.go). Each check is
	// 50–250 ms; the whole module is a fraction of a rebuild.
	t = time.Now()
	results, stale := g.checkLocalPackages(pkgs, exports, snap, listing.key)
	if stale {
		// The cached listing could not answer an import (pruned export
		// data, a module package it never saw): relist once and check again.
		verbosef("values: the cached listing could not answer an import; relisting")
		pkgs, exports, listing = g.packages(snap, true)
		if listing != nil {
			results, _ = g.checkLocalPackages(pkgs, exports, snap, listing.key)
		}
	}
	g.phase("插桩.check", t)

	// Initialization functions in one package can call initialization helpers
	// in another (main's setup -> bootstrap.Init). Resolve one-shot
	// reachability over every type-checked package before collecting sites.
	var globalUnits []oneShotUnit
	seenAnalysis := map[*pkgAnalysis]bool{}
	for i := range results {
		for j := range results[i].units {
			u := &results[i].units[j]
			if u.analysis != nil && !seenAnalysis[u.analysis] {
				seenAnalysis[u.analysis] = true
				globalUnits = append(globalUnits, oneShotUnit{files: u.analysis.files, info: u.analysis.info, path: u.pkgPath})
			}
		}
	}
	t = time.Now()
	globalSkip := oneShotFunctionNames(globalUnits)
	sizes := archSizes()
	g.phase("插桩.oneshot", t)
	t = time.Now()
	skipByAnalysis := map[*pkgAnalysis]map[*types.Func]bool{}
	sigByAnalysis := map[*pkgAnalysis]string{}
	for i := range results {
		for j := range results[i].units {
			u := &results[i].units[j]
			localSkip := skipByAnalysis[u.analysis]
			if localSkip == nil {
				localSkip = map[*types.Func]bool{}
				// One pass per package: every file of it shares the skip set.
				for _, f := range u.analysis.files {
					for _, d := range f.Decls {
						fd, ok := d.(*ast.FuncDecl)
						if !ok || fd.Body == nil {
							continue
						}
						if fn, ok := u.info.Defs[fd.Name].(*types.Func); ok && globalSkip[fn.FullName()] {
							localSkip[fn] = true
						}
					}
				}
				skipByAnalysis[u.analysis] = localSkip
			}
			sig, ok := sigByAnalysis[u.analysis]
			if !ok {
				sig = skipSignature(localSkip)
				sigByAnalysis[u.analysis] = sig
			}
			u.sites = g.sitesFor(u.origPath, u.src, sig, func() []siteEdit {
				return collectSites(u.fset, u.astFile, u.src, u.info, u.pkgPath, localSkip, sizes)
			})
		}
	}

	g.phase("插桩.sites", t)
	t = time.Now()
	overlay := make(map[string]string, len(g.baseOverlay)+32)
	for k, v := range g.baseOverlay {
		overlay[k] = v
	}
	manifest := map[string]fileSites{}
	instRoot := filepath.Join(g.dir, "inst")
	instrumentedAny := false
	usedKeys := map[uint32]bool{}
	totalSites := 0

	for _, res := range results {
		if !res.ok || len(res.units) == 0 {
			continue
		}
		// Sort units and sites for deterministic keys.
		sort.Slice(res.units, func(i, j int) bool { return res.units[i].origPath < res.units[j].origPath })
		// Import paths are not filesystem-safe identifiers (and replacing
		// slashes with underscores is not injective). Use a digest so two
		// packages can never share an output file.
		sum := sha1.Sum([]byte(res.pkg.ImportPath))
		pkgKey := hex.EncodeToString(sum[:8])
		pkgOut := filepath.Join(instRoot, pkgKey)
		if err := os.MkdirAll(pkgOut, 0o755); err != nil {
			continue
		}
		// Do not publish any of this package's edits until its helper file has
		// been written: rewritten files without the helper fail with undefined
		// __mygoPV*, and instrumentedAny=false would suppress the plain retry.
		pkgOverlay := map[string]string{}
		pkgManifest := map[string]fileSites{}
		pkgSites := 0
		for _, u := range res.units {
			if len(u.sites) == 0 {
				continue
			}
			sort.Slice(u.sites, func(i, j int) bool { return u.sites[i].start < u.sites[j].start })
			// Keys are hashes of (file, token index), not a global sequence:
			// editing one file must not renumber sites in every other file,
			// or their instrumented overlay content would change and the Go
			// build cache would drop every local package on any save.
			for k := range u.sites {
				key := siteKey(u.origPath, u.sites[k].site.Token)
				for usedKeys[key] {
					key++
				}
				usedKeys[key] = true
				u.sites[k].site.Key = key
				u.sites[k].repl = patchValueKey(u.sites[k].repl, key)
			}
			// Sites are sorted by offset, so one forward pass writes the
			// kept bytes between them. Splicing in place from the end copied
			// the tail once per site: quadratic in the sites of a large file.
			var outBuf bytes.Buffer
			outBuf.Grow(len(u.src) + 64*len(u.sites))
			last := 0
			for _, s := range u.sites {
				outBuf.Write(u.src[last:s.start])
				outBuf.WriteString(s.repl)
				last = s.end
			}
			outBuf.Write(u.src[last:])
			out := outBuf.Bytes()
			dst := filepath.Join(pkgOut, filepath.Base(u.origPath))
			// Unchanged instrumented files are not rewritten: a rewrite is
			// a disk write, a file-watch notification and nothing else.
			if err := g.writeFileCached(dst, out); err != nil {
				continue
			}
			pkgOverlay[u.origPath] = dst
			fs := fileSites{File: u.origPath, Transformed: u.transformed}
			for _, s := range u.sites {
				fs.Sites = append(fs.Sites, s.site)
			}
			pkgManifest[u.origPath] = fs
			pkgSites += len(fs.Sites)
		}
		if pkgSites > 0 {
			helper := g.pvHelperSource(res.pkg.Name)
			hpath := filepath.Join(pkgOut, pvHelperFile)
			if err := g.writeFileCached(hpath, []byte(helper)); err != nil {
				continue
			}
			for k, v := range pkgOverlay {
				overlay[k] = v
			}
			for k, v := range pkgManifest {
				manifest[k] = v
			}
			overlay[filepath.Join(res.pkg.Dir, pvHelperFile)] = hpath
			totalSites += pkgSites
			verbosef("values: %s sites=%d files=%d", res.pkg.ImportPath, pkgSites, len(res.pkg.GoFiles))
			instrumentedAny = true
		}
	}

	g.manifest = manifest
	g.instOverlay = overlay
	g.instrumented = instrumentedAny
	if instrumentedAny {
		g.instStamp = stamp
	} else {
		g.instStamp = "" // let the next round re-analyze (the project may be mid-edit)
	}
	if instrumentedAny {
		if b, err := json.MarshalIndent(manifest, "", "  "); err == nil {
			_ = g.writeFileCached(filepath.Join(g.dir, "sites.json"), b)
		}
	}
	verbosef("values: instrumented=%v packages=%d sites=%d", instrumentedAny, len(results), totalSites)
	g.phase("插桩.write", t)
	return g.writeOverlay(overlay)
}

// siteKey derives a stable, non-zero site key from the file path and the
// literal's token index within it.
func siteKey(path string, tokenIdx int) uint32 {
	sum := sha1.Sum([]byte(strconv.Itoa(tokenIdx) + "\x00" + path))
	k := uint32(sum[0]) | uint32(sum[1])<<8 | uint32(sum[2])<<16 | uint32(sum[3])<<24
	if k == 0 {
		k = 1
	}
	return k
}

// verbosef logs only with MYGO_PREVIEW_VERBOSE set, matching the
// tool's other diagnostics.
func verbosef(format string, a ...any) {
	if os.Getenv("MYGO_PREVIEW_VERBOSE") != "" {
		fmt.Printf("  "+format+"\n", a...)
	}
}

// fileUnit is one parsed file of a local package ready to be rewritten.
type fileUnit struct {
	origPath    string
	src         []byte // the source the compiled build uses (transformed main in app mode)
	transformed bool
	sites       []siteEdit
	// Type-check state shared by all files of the package; sites are collected
	// after the cross-package one-shot reachability pass has finished.
	analysis *pkgAnalysis
	astFile  *ast.File
	info     *types.Info
	fset     *token.FileSet
	pkgPath  string
}

type pkgAnalysis struct {
	files []*ast.File
	info  *types.Info
}

type siteEdit struct {
	start int
	end   int
	repl  string
	site
}

func (g *gen) writeOverlay(replace map[string]string) error {
	ov := overlayJSON{Replace: map[string]string{}}
	for k, v := range replace {
		ov.Replace[k] = v
	}
	b, err := json.MarshalIndent(ov, "", "  ")
	if err != nil {
		return err
	}
	return g.writeFileCached(g.overlay, b)
}

func (g *gen) pvHelperSource(pkgName string) string {
	return "// Code generated by mygo-preview; DO NOT EDIT.\n" +
		"// Runtime lookups for instrumented design-time literals.\n\n" +
		"package " + pkgName + "\n\n" +
		"import host \"" + g.hostPkg + "\"\n\n" +
		"func __mygoPVS(k uint32, def string) string { return host.PVString(k, def) }\n" +
		"func __mygoPVI(k uint32, def int64) int64 { return host.PVInt(k, def) }\n" +
		"func __mygoPVU(k uint32, def uint64) uint64 { return host.PVUint(k, def) }\n" +
		"func __mygoPVF(k uint32, def float64) float64 { return host.PVFloat(k, def) }\n" +
		"func __mygoPVB(k uint32, def bool) bool { return host.PVBool(k, def) }\n"
}

// sourceStamp fingerprints the watched sources plus every build input that can
// change the compiled program without changing a watched .go file: module
// metadata, vendor contents, and target-selecting environment.
func (g *gen) sourceStamp() string {
	return g.sourceStampFrom(nil)
}

// sourceStampFrom is sourceStamp answered from a snapshot the round already
// took; nil reads the tree.
func (g *gen) sourceStampFrom(snap map[string][]byte) string {
	h := sha1.New()
	if snap != nil {
		files := make([]string, 0, len(snap))
		for f := range snap {
			files = append(files, f)
		}
		sort.Strings(files)
		for _, f := range files {
			h.Write([]byte(f))
			// Line endings are not part of the build: an editor that saves a
			// buffer with CRLF while its unsaved text used LF must still hit
			// the speculative build stamped from the buffer.
			h.Write(bytes.ReplaceAll(snap[f], []byte("\r\n"), []byte("\n")))
		}
	} else {
		files := watchFiles(g.root)
		sort.Strings(files)
		for _, f := range files {
			b, err := g.sourceBytes(f)
			if err != nil {
				continue
			}
			h.Write([]byte(f))
			// Line endings are not part of the build: an editor that saves a
			// buffer with CRLF while its unsaved text used LF must still hit
			// the speculative build stamped from the buffer.
			h.Write(bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n")))
		}
	}
	h.Write([]byte("\x00hostPkg=" + g.hostPkg + "\x00"))
	addFile := func(path string) {
		if path == "" {
			return
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return
		}
		h.Write([]byte("\x00file=" + path + "\x00"))
		_, _ = h.Write(b)
	}
	// The project's own metadata and the generated modfile (plus its derived
	// sum file) both decide what a build resolves.
	addFile(filepath.Join(g.root, "go.mod"))
	addFile(filepath.Join(g.root, "go.sum"))
	addFile(filepath.Join(g.root, "go.work"))
	addFile(filepath.Join(g.root, "go.work.sum"))
	addFile(filepath.Join(g.root, "vendor", "modules.txt"))
	addFile(g.modfile)
	if strings.HasSuffix(g.modfile, ".mod") {
		addFile(strings.TrimSuffix(g.modfile, ".mod") + ".sum")
	}
	// Vendor file contents matter too (a replaced module is not represented by
	// modules.txt alone). Walk only when a vendor tree exists.
	vendor := filepath.Join(g.root, "vendor")
	if st, err := os.Stat(vendor); err == nil && st.IsDir() {
		_ = filepath.WalkDir(vendor, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			addFile(path)
			return nil
		})
	}
	for _, k := range []string{"GOFLAGS", "GOOS", "GOARCH", "CGO_ENABLED"} {
		h.Write([]byte("\x00env=" + k + "=" + os.Getenv(k)))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// sourceBytes reads a source as this generator sees it: a speculative clone
// overlays unsaved editor buffers over what is on disk.
func (g *gen) sourceBytes(path string) ([]byte, error) {
	if g.bufOverride != nil {
		if b, ok := g.bufOverride[path]; ok {
			return b, nil
		}
	}
	return os.ReadFile(path)
}

// debugSourceStamp returns both the raw seen-by-this-generator hash and the
// list of files it covers.
func (g *gen) debugSourceFiles() []string {
	return watchFiles(g.root)
}

// readOverlayFirst yields a source file as the build sees it: the generated
// overlay first (the transformed main), then what this generator reads from
// disk (a speculative clone substitutes its unsaved buffers).
func (g *gen) readOverlayFirst(path string) ([]byte, error) {
	if dst, ok := g.baseOverlay[path]; ok {
		return g.sourceBytes(dst)
	}
	if dst, ok := g.overlayPathFor(path); ok {
		return g.sourceBytes(dst)
	}
	return g.sourceBytes(path)
}

// parsePackageFiles reads and parses a package's GoFiles. read yields each
// file's bytes as the build sees it.
func parsePackageFiles(pkgDir string, goFiles []string, read func(string) ([]byte, error)) (fset *token.FileSet, files []*ast.File, names []string, contents [][]byte, err error) {
	fset = token.NewFileSet()
	for _, name := range goFiles {
		if strings.HasPrefix(name, ".") || name == pvHelperFile {
			continue
		}
		path := filepath.Join(pkgDir, name)
		b, rerr := read(path)
		if rerr != nil {
			verbosef("values: read %s: %v", path, rerr)
			return fset, nil, nil, nil, rerr
		}
		af, perr := parser.ParseFile(fset, path, b, 0)
		if perr != nil {
			verbosef("values: parse %s: %v", path, perr)
			return fset, nil, nil, nil, perr
		}
		files = append(files, af)
		names = append(names, path)
		contents = append(contents, b)
	}
	return fset, files, names, contents, nil
}

// fileUnits keeps the parsed files that are user source, each ready for the
// literal rewriting.
func (g *gen) fileUnits(pkgPath string, files []*ast.File, names []string, contents [][]byte, info *types.Info, fset *token.FileSet, an *pkgAnalysis) []fileUnit {
	var units []fileUnit
	for i, file := range files {
		path := names[i]
		src := contents[i]
		// The generated entry file is not user source.
		if strings.HasSuffix(path, "zz_preview_entry.go") {
			continue
		}
		if _, ok := g.baseOverlay[path]; ok {
			// Only the transformed main file is in the base overlay; it is
			// still user source and instrumented below.
			if path != g.transformedMain {
				continue
			}
		}
		transformed := path == g.transformedMain
		units = append(units, fileUnit{
			origPath: path, src: src, transformed: transformed,
			analysis: an, astFile: file, info: info, fset: fset, pkgPath: pkgPath,
		})
	}
	return units
}

// analyzePackage parses and type-checks one local package against export
// data and returns the files with its instrumentable literal edits. The
// production path checks from source (listing.go); this form stays for
// focused tests.
func (g *gen) analyzePackage(pkg listPkg, exports map[string]string) ([]fileUnit, bool) {
	fset, files, names, contents, err := parsePackageFiles(pkg.Dir, pkg.GoFiles, g.readOverlayFirst)
	if err != nil {
		return nil, false
	}
	if len(files) == 0 {
		verbosef("values: %s has no source files in overlay", pkg.ImportPath)
		return nil, false
	}
	imp := importer.ForCompiler(fset, "gc", func(path string) (io.ReadCloser, error) {
		if f, ok := exports[path]; ok && f != "" {
			return os.Open(f)
		}
		// "unsafe" has no export file; the gc importer knows it specially, but
		// the lookup is only called for non-special packages.
		return nil, fmt.Errorf("no export data for %s", path)
	})
	info := &types.Info{
		Types:     make(map[ast.Expr]types.TypeAndValue),
		Defs:      make(map[*ast.Ident]types.Object),
		Uses:      make(map[*ast.Ident]types.Object),
		Implicits: make(map[ast.Node]types.Object),
	}
	conf := types.Config{Importer: imp}
	if _, err := conf.Check(pkg.ImportPath, fset, files, info); err != nil {
		verbosef("values: type-check %s: %v", pkg.ImportPath, err)
		return nil, false
	}
	// Expressions in init/main and in constructors are evaluated once at
	// process start, not when a view is rebuilt. A runtime value table cannot
	// re-run them; instrumenting them would turn a real edit into a no-op.
	an := &pkgAnalysis{files: files, info: info}
	return g.fileUnits(pkg.ImportPath, files, names, contents, info, fset, an), true
}

// oneShotUnit is one type-checked package taking part in the initialization
// reachability analysis.
type oneShotUnit struct {
	files []*ast.File
	info  *types.Info
	path  string
}

type oneShotDecl struct {
	unit *oneShotUnit
	fn   *types.Func
	fd   *ast.FuncDecl
	body *ast.BlockStmt
}

// oneShotFunctionNames marks functions whose bodies do not run on every view
// rebuild: init/main/previewMain, constructors (functions with results), and
// everything they call, including callees in other local packages. This is
// deliberately conservative: losing a hot site only costs a normal compile,
// while treating an initialization expression as a live value makes the
// preview silently show stale state.
func oneShotFunctionNames(units []oneShotUnit) map[string]bool {
	decls := map[string][]*oneShotDecl{}
	var ordered []*oneShotDecl
	localPaths := map[string]bool{}
	var localTypes []types.Type
	for ui := range units {
		u := &units[ui]
		if u.path != "" {
			localPaths[u.path] = true
		}
		for _, obj := range u.info.Defs {
			if tn, ok := obj.(*types.TypeName); ok && tn != nil {
				localTypes = append(localTypes, tn.Type())
			}
		}
		for _, file := range u.files {
			for _, d := range file.Decls {
				fd, ok := d.(*ast.FuncDecl)
				if !ok || fd.Body == nil {
					continue
				}
				fn, ok := u.info.Defs[fd.Name].(*types.Func)
				if !ok {
					continue
				}
				key := fn.FullName()
				if fn.Pkg() != nil {
					localPaths[fn.Pkg().Path()] = true
				}
				decl := &oneShotDecl{unit: u, fn: fn, fd: fd, body: fd.Body}
				decls[key] = append(decls[key], decl)
				ordered = append(ordered, decl)
			}
		}
	}
	skipDecls := map[*oneShotDecl]bool{}
	skipNames := map[string]bool{}
	var queue []*oneShotDecl
	// allowDynamic distinguishes the real startup reachability graph from
	// package-var initializer hints: one dynamic call in an unrelated package
	// var must not call markAll and silence every hot site in the module.
	allowDynamic := map[*oneShotDecl]bool{}
	var mark func(*oneShotDecl, bool)
	mark = func(d *oneShotDecl, allow bool) {
		if d == nil {
			return
		}
		if skipDecls[d] {
			if allow && !allowDynamic[d] {
				allowDynamic[d] = true
				queue = append(queue, d) // rescan with dynamic reachability enabled
			}
			return
		}
		skipDecls[d] = true
		allowDynamic[d] = allow
		skipNames[d.fn.FullName()] = true
		queue = append(queue, d)
	}
	// A dynamic call must not disable every hot site in the module: one
	// interface call in a constructor used to do exactly that (markAll).
	// Instead enumerate the local concrete implementations/methods that can
	// be dispatched to and mark only those (plus their bodies via the queue).
	markTargetFn := func(fn *types.Func, dynamic bool) {
		if fn == nil {
			return
		}
		for _, target := range decls[fn.Origin().FullName()] {
			mark(target, dynamic)
		}
	}
	markInterfaceMethods := func(iface *types.Interface, method *types.Func, dynamic bool) {
		if iface == nil || method == nil || iface.NumMethods() == 0 {
			return
		}
		before := len(skipDecls)
		for _, lt := range localTypes {
			for _, cand := range []types.Type{lt, types.NewPointer(lt)} {
				if !types.Implements(cand, iface) {
					continue
				}
				sel := types.NewMethodSet(cand).Lookup(method.Pkg(), method.Name())
				if sel != nil {
					if fn, ok := sel.Obj().(*types.Func); ok {
						markTargetFn(fn, dynamic)
					}
				}
			}
		}
		if os.Getenv("MYGO_PREVIEW_VERBOSE") != "" && len(skipDecls) > before {
			verbosef("values: interface call %s marks %d local method(s)", method.FullName(), len(skipDecls)-before)
		}
	}
	for _, d := range ordered {
		name := d.fn.Name()
		// A builder-form view (func() ui.Element) also has a result, but it runs
		// on every rebuild and its literals are live. Other result-returning
		// functions are treated as initialization helpers and skipped.
		nonViewResult := d.fd.Type.Results != nil && len(d.fd.Type.Results.List) > 0 && !returnsUIElement(d.fn)
		if name == "init" || name == "main" || name == "previewMain" || nonViewResult {
			mark(d, true)
		}
	}
	var scan func(unit *oneShotUnit, root ast.Node, dynamic bool)
	scan = func(unit *oneShotUnit, root ast.Node, dynamic bool) {
		// Function literals may be widget callbacks that run many times after
		// initialization (a.View wired into ui.View, OnClick handlers). Only
		// references passed at the one-shot level itself are marked.
		var litSpans [][2]token.Pos
		ast.Inspect(root, func(n ast.Node) bool {
			if fl, ok := n.(*ast.FuncLit); ok && fl != nil {
				litSpans = append(litSpans, [2]token.Pos{fl.Pos(), fl.End()})
				return false
			}
			return true
		})
		insideLit := func(n ast.Node) bool {
			if n == nil {
				return false
			}
			for _, sp := range litSpans {
				if n.Pos() >= sp[0] && n.End() <= sp[1] {
					return true
				}
			}
			return false
		}
		markLocalFunc := func(fn *types.Func) {
			if fn == nil {
				return
			}
			markTargetFn(fn, dynamic)
		}
		ast.Inspect(root, func(n ast.Node) bool {
			var markValue func(e ast.Expr)
			markValue = func(e ast.Expr) {
				switch a := e.(type) {
				case *ast.Ident:
					markLocalFunc(fnOfIdent(unit.info, a))
				case *ast.SelectorExpr:
					markLocalFunc(fnOfSelector(unit.info, a))
				case *ast.CompositeLit:
					for _, elt := range a.Elts {
						if kv, ok := elt.(*ast.KeyValueExpr); ok {
							markValue(kv.Value)
						} else {
							markValue(elt)
						}
					}
				case *ast.UnaryExpr:
					markValue(a.X)
				case *ast.ParenExpr:
					markValue(a.X)
				}
			}
			if ds, ok := n.(*ast.DeclStmt); ok {
				if gd, ok := ds.Decl.(*ast.GenDecl); ok && gd.Tok == token.VAR {
					for _, spec := range gd.Specs {
						if vs, ok := spec.(*ast.ValueSpec); ok {
							for _, v := range vs.Values {
								markValue(v)
							}
						}
					}
				}
				return true
			}
			if as, ok := n.(*ast.AssignStmt); ok {
				for _, rhs := range as.Rhs {
					markValue(rhs)
				}
				return true
			}
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if callee := calledFunc(call.Fun, unit.info); callee != nil {
				if targets := decls[callee.Origin().FullName()]; len(targets) > 0 {
					// Multiple init() declarations share FullName; they all
					// must be scanned, not just the first one.
					for _, target := range targets {
						mark(target, dynamic)
					}
				} else if callee.Pkg() == nil && callee.Name() == "Error" {
					// Predeclared error.Error is never implemented by a local
					// init-time method; treating it as dynamic dispatch used
					// to disable every hot site in the module for one err.Error().
				} else if dynamic {
					// A method call on an interface can dispatch only to local
					// concrete types implementing that interface. Mark those
					// methods, not the whole module (reactive.Reader.Get used
					// to wipe every hot site in Gallery).
					if iface := interfaceReceiverType(callee); iface != nil {
						markInterfaceMethods(iface, callee, dynamic)
					}
				}
				// A function value passed directly to a one-shot helper
				// (WhenReady(createWindow), register(onLoad)) runs once too.
				// Skip UI builders/ant options: their callback arguments run
				// on every render or click and their literals must stay hot.
				if !insideLit(call) && !uiOwnedPkg(callee) {
					for _, arg := range call.Args {
						switch a := arg.(type) {
						case *ast.Ident:
							markLocalFunc(fnOfIdent(unit.info, a))
						case *ast.SelectorExpr:
							markLocalFunc(fnOfSelector(unit.info, a))
						}
					}
				}
				return true
			}
			if _, isLit := call.Fun.(*ast.FuncLit); isLit {
				return true
			}
			if tv, ok := unit.info.Types[call.Fun]; ok && tv.Type != nil && !tv.IsType() && !tv.IsBuiltin() {
				// Function-value or interface-variable call: static resolution
				// cannot name the target (it may be in any local package). Named
				// function types and type parameters are callable too; look at
				// the underlying type instead of requiring *types.Signature
				// directly.
				if !dynamic {
					// Package-var hint only: direct targets above are enough.
				} else if tp, isParam := tv.Type.(*types.TypeParam); isParam {
					iface, _ := tp.Constraint().Underlying().(*types.Interface)
					markInterfaceMethods(iface, calledMethodByName(call, iface), dynamic)
				} else if _, isSig := tv.Type.Underlying().(*types.Signature); isSig {
					// Function-valued call targets are collected from their
					// definitions instead: assignment/var/return/composite
					// literals, call arguments, and interface implementations.
					// Marking every local function with the same signature here
					// marked every `func()` sample view one-shot (Gallery went
					// from 7909 hot sites to 17).
				}
			}
			return true
		})
	}
	// Package-level var initializers also run once at process startup.
	// Anything they call or reference is not re-evaluated on a rebuild.
	for ui := range units {
		u := &units[ui]
		for _, file := range u.files {
			for _, decl := range file.Decls {
				gd, ok := decl.(*ast.GenDecl)
				if !ok || gd.Tok != token.VAR {
					continue
				}
				for _, spec := range gd.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok {
						continue
					}
					for _, v := range vs.Values {
						scan(u, v, true)
					}
				}
			}
		}
	}
	for len(queue) > 0 {
		d := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		scan(d.unit, d.body, allowDynamic[d])
	}
	if os.Getenv("MYGO_PREVIEW_VERBOSE") != "" {
		keys := make([]string, 0, len(skipNames))
		for k := range skipNames {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			verbosef("values: initialization-only %s", k)
		}
	}
	return skipNames
}

func fnOfIdent(info *types.Info, id *ast.Ident) *types.Func {
	fn, _ := info.Uses[id].(*types.Func)
	return fn
}

func fnOfSelector(info *types.Info, sel *ast.SelectorExpr) *types.Func {
	if s, ok := info.Selections[sel]; ok {
		if fn, ok := s.Obj().(*types.Func); ok {
			return fn
		}
	}
	fn, _ := info.Uses[sel.Sel].(*types.Func)
	return fn
}

func uiOwnedPkg(fn *types.Func) bool {
	if fn == nil || fn.Pkg() == nil {
		return false
	}
	p := fn.Pkg().Path()
	return strings.HasSuffix(p, "/ui") || strings.HasSuffix(p, "/ant") ||
		strings.HasSuffix(p, "/style") || strings.Contains(p, "/mygo/ui") ||
		strings.Contains(p, "/mygo/ant")
}

func interfaceReceiver(fn *types.Func) bool {
	return interfaceReceiverType(fn) != nil
}

func calledMethodByName(call *ast.CallExpr, iface *types.Interface) *types.Func {
	if iface == nil {
		return nil
	}
	name := ""
	switch f := call.Fun.(type) {
	case *ast.SelectorExpr:
		name = f.Sel.Name
	case *ast.Ident:
		name = f.Name
	}
	if name == "" {
		return nil
	}
	for i := 0; i < iface.NumMethods(); i++ {
		if iface.Method(i).Name() == name {
			return iface.Method(i)
		}
	}
	return nil
}

func interfaceReceiverType(fn *types.Func) *types.Interface {
	sig, ok := fn.Type().(*types.Signature)
	if !ok || sig.Recv() == nil {
		return nil
	}
	t := sig.Recv().Type()
	if ptr, ok := t.(*types.Pointer); ok {
		t = ptr.Elem()
	}
	if named, ok := t.(*types.Named); ok {
		if iface, ok := named.Underlying().(*types.Interface); ok {
			return iface
		}
	}
	if iface, ok := t.Underlying().(*types.Interface); ok {
		return iface
	}
	return nil
}

// oneShotFunctions is the single-package form used by focused tests.
func oneShotFunctions(files []*ast.File, info *types.Info) map[*types.Func]bool {
	names := oneShotFunctionNames([]oneShotUnit{{files: files, info: info}})
	out := map[*types.Func]bool{}
	for _, file := range files {
		for _, d := range file.Decls {
			if fd, ok := d.(*ast.FuncDecl); ok && fd.Body != nil {
				if fn, ok := info.Defs[fd.Name].(*types.Func); ok && names[fn.FullName()] {
					out[fn] = true
				}
			}
		}
	}
	return out
}

// returnsUIElement reports whether fn's only result is mygo's ui.Element, the
// builder-view shape whose body is re-run for every render.
func returnsUIElement(fn *types.Func) bool {
	sig, ok := fn.Type().(*types.Signature)
	if !ok || sig.Results().Len() != 1 {
		return false
	}
	t := sig.Results().At(0).Type()
	if ptr, ok := t.(*types.Pointer); ok {
		t = ptr.Elem()
	}
	named, ok := t.(*types.Named)
	if !ok || named.Obj() == nil || named.Obj().Name() != "Element" || named.Obj().Pkg() == nil {
		return false
	}
	return strings.HasSuffix(named.Obj().Pkg().Path(), "/ui")
}

// calledFunc returns the statically known function a call expression invokes.
func calledFunc(fun ast.Expr, info *types.Info) *types.Func {
	switch f := fun.(type) {
	case *ast.Ident:
		fn, _ := info.Uses[f].(*types.Func)
		return fn
	case *ast.SelectorExpr:
		fn, _ := info.Uses[f.Sel].(*types.Func)
		return fn
	case *ast.IndexExpr:
		return calledFunc(f.X, info)
	case *ast.IndexListExpr:
		return calledFunc(f.X, info)
	}
	return nil
}

var (
	archSizesOnce sync.Once
	archSizesVal  types.Sizes
)

// archSizes reports the pointer/int widths of the target the go command will
// build. The preview tool normally builds for the host, but GOARCH may be set
// explicitly; using 64 bits for int on a 32-bit target lets a hot value wrap.
func archSizes() types.Sizes {
	archSizesOnce.Do(func() {
		arch := os.Getenv("GOARCH")
		// GOARCH may come from `go env -w` rather than this process's
		// environment; ask the go command so int/uint width follows the build.
		if out, err := exec.Command("go", "env", "GOARCH").Output(); err == nil {
			if s := strings.TrimSpace(string(out)); s != "" {
				arch = s
			}
		}
		if arch == "" {
			arch = runtime.GOARCH
		}
		archSizesVal = types.SizesFor("gc", arch)
	})
	return archSizesVal
}

// overlayPathFor resolves a source path through the generated-file map used
// for the transformed main file when instrumentation runs on it directly.
func (g *gen) overlayPathFor(path string) (string, bool) {
	if path == g.transformedMain {
		return filepath.Join(g.dir, "app", "main_preview.go.txt"), true
	}
	return "", false
}

// collectSites finds candidate literals in one type-checked file and builds
// their replacements. Positions are byte offsets in src.
func collectSites(fset *token.FileSet, file *ast.File, src []byte, info *types.Info, pkgPath string, skipFuncs map[*types.Func]bool, sizes types.Sizes) []siteEdit {
	tf := fset.File(file.Pos())
	if tf == nil {
		return nil
	}
	// A file with a dot import makes type spelling ambiguous (bare names
	// could belong to the imported package); leave it untouched.
	for _, imp := range file.Imports {
		if imp.Name != nil && imp.Name.Name == "." {
			return nil
		}
	}
	importName := fileImportNames(file, info)
	typeExprOf := func(t types.Type) (string, bool) {
		return expressibleType(t, pkgPath, importName)
	}
	// Token index of each byte offset in the token stream (comments skipped),
	// matching the scanner the hot-path comparison uses.
	tokAt := map[int]int{}
	{
		fset2 := token.NewFileSet()
		f2 := fset2.AddFile("", fset2.Base(), len(src))
		var sc scanner.Scanner
		sc.Init(f2, src, nil, 0)
		idx := 0
		for {
			pos, tok, _ := sc.Scan()
			if tok == token.EOF {
				break
			}
			tokAt[f2.Offset(pos)] = idx
			idx++
		}
	}
	var edits []siteEdit
	add := func(expr ast.Expr) {
		var litTok token.Token
		var litText string
		var b bool
		switch e := expr.(type) {
		case *ast.BasicLit:
			litTok, litText = e.Kind, e.Value
		case *ast.Ident:
			if e.Name != "true" && e.Name != "false" {
				return
			}
			obj := info.Uses[e]
			c, ok := obj.(*types.Const)
			if !ok || c.Pkg() != nil {
				return // shadowed or not the predeclared constant
			}
			b = e.Name == "true"
			litTok = token.IDENT
			litText = e.Name
		default:
			return
		}
		tv, ok := info.Types[expr]
		if !ok || tv.Type == nil {
			return
		}
		t := tv.Type
		if _, ok := t.(*types.TypeParam); ok {
			return
		}
		// Untyped literals take their default type outside const contexts
		// (the positions we instrument are always runtime expressions).
		if bt, ok := t.(*types.Basic); ok && bt.Info()&types.IsUntyped != 0 {
			t = types.Default(t)
		}
		ub, ok := t.Underlying().(*types.Basic)
		if !ok {
			return
		}
		typeExpr, ok := typeExprOf(t)
		if !ok {
			return
		}
		var kind, repl string
		bits := 64
		if b, ok := t.Underlying().(*types.Basic); ok {
			switch b.Kind() {
			case types.Int8, types.Uint8:
				bits = 8
			case types.Int16, types.Uint16:
				bits = 16
			case types.Int32, types.Uint32:
				bits = 32
			case types.Float32:
				bits = 32
			case types.Int, types.Uint, types.Uintptr:
				// Int/Uint/Uintptr are pointer-sized on the target.
				if sizes != nil {
					bits = int(sizes.Sizeof(t)) * 8
				}
			}
		}
		unsigned := false
		switch {
		case ub.Info()&types.IsString != 0:
			if litTok != token.STRING {
				return
			}
			v, err := strconv.Unquote(litText)
			if err != nil {
				return
			}
			_ = v
			kind = "string"
			call := fmt.Sprintf("__mygoPVS(%s, %s)", placeholderKey, litText)
			if typeExpr == "string" {
				repl = call
			} else {
				repl = typeExpr + "(" + call + ")"
			}
		case ub.Info()&types.IsBoolean != 0:
			if litTok != token.IDENT {
				return
			}
			kind = "bool"
			call := fmt.Sprintf("__mygoPVB(%s, %s)", placeholderKey, litText)
			if typeExpr == "bool" {
				repl = call
			} else {
				repl = typeExpr + "(" + call + ")"
			}
		case ub.Info()&types.IsInteger != 0:
			if litTok != token.INT {
				return
			}
			clean := strings.ReplaceAll(litText, "_", "")
			if ub.Info()&types.IsUnsigned != 0 {
				if _, err := strconv.ParseUint(clean, 0, 64); err != nil {
					return
				}
				kind = "uint"
				unsigned = true
				repl = fmt.Sprintf("%s(__mygoPVU(%s, %s))", typeExpr, placeholderKey, litText)
			} else {
				if _, err := strconv.ParseInt(clean, 0, 64); err != nil {
					return
				}
				kind = "int"
				repl = fmt.Sprintf("%s(__mygoPVI(%s, %s))", typeExpr, placeholderKey, litText)
			}
		case ub.Info()&types.IsFloat != 0:
			if litTok != token.INT && litTok != token.FLOAT {
				return
			}
			clean := strings.ReplaceAll(litText, "_", "")
			if _, err := strconv.ParseFloat(clean, 64); err != nil {
				return
			}
			if bits == 32 {
				if _, err := strconv.ParseFloat(clean, 32); err != nil {
					return
				}
			}
			kind = "float"
			repl = fmt.Sprintf("%s(__mygoPVF(%s, %s))", typeExpr, placeholderKey, litText)
		default:
			return
		}
		start := tf.Offset(expr.Pos())
		end := tf.Offset(expr.End())
		if start < 0 || end <= start || end > len(src) {
			return
		}
		if _, dup := tokAt[start]; !dup {
			return
		}
		_ = b
		edits = append(edits, siteEdit{
			start: start, end: end, repl: repl,
			site: site{Token: tokAt[start], Kind: kind, Type: typeExpr, Bits: bits, Unsigned: unsigned},
		})
	}
	// Keys get filled in later (file order); temporarily use 0.
	_ = add
	// Walk the file once. Const declarations are skipped wholesale (their
	// values must stay constants), and switch case lists too (their values
	// are often intended as constants). Composite literal types are not
	// visited as elements, so array lengths in types stay untouched.
	var walk func(n ast.Node) bool
	walk = func(n ast.Node) bool {
		if n == nil {
			return false
		}
		switch x := n.(type) {
		case *ast.FuncDecl:
			if x.Name != nil {
				if fn, ok := info.Defs[x.Name].(*types.Func); ok && skipFuncs[fn] {
					return false
				}
			}
		case *ast.GenDecl:
			// Package-level constants must stay constant, and package-level
			// vars are computed once at init: a runtime lookup there would
			// never be re-evaluated by a reload.
			if x.Tok == token.CONST || x.Tok == token.VAR {
				return false
			}
		case *ast.CaseClause:
			// Case expressions are constant contexts and stay untouched; the
			// bodies are ordinary runtime code and must be walked recursively.
			for _, s := range x.Body {
				ast.Inspect(s, walk)
			}
			return false
		case *ast.CallExpr:
			if skipCall(x, info) || isOnceCall(x, info) {
				return false // constant-requiring builtin: leave untouched
			}
			// A conversion to a type parameter cannot name a concrete type
			// in the replacement: skip those.
			if tv, ok := info.Types[x.Fun]; ok && tv.IsType() {
				if _, isTP := tv.Type.(*types.TypeParam); isTP {
					return false
				}
			}
			for _, a := range x.Args {
				add(a)
			}
		case *ast.CompositeLit:
			for _, e := range x.Elts {
				if kv, ok := e.(*ast.KeyValueExpr); ok {
					add(kv.Value)
				} else {
					add(e)
				}
			}
		case *ast.AssignStmt:
			for _, r := range x.Rhs {
				add(r)
			}
		case *ast.ReturnStmt:
			for _, r := range x.Results {
				add(r)
			}
		}
		return true
	}
	ast.Inspect(file, func(node ast.Node) bool {
		if node == nil {
			return false
		}
		return walk(node)
	})
	return edits
}

// isOnceCall reports calls whose function literal argument runs at most once
// (sync.Once.Do / OnceFunc / OnceValue / OnceValues). Its literals are not
// live design-time values: a runtime value swap would report success while
// the initializer never runs again.
func isOnceCall(call *ast.CallExpr, info *types.Info) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	switch sel.Sel.Name {
	case "Do", "OnceFunc", "OnceValue", "OnceValues":
	default:
		return false
	}
	if id, ok := sel.X.(*ast.Ident); ok {
		if pn, ok := info.Uses[id].(*types.PkgName); ok && pn.Imported().Path() == "sync" {
			return true
		}
	}
	t := info.TypeOf(sel.X)
	return t != nil && strings.Contains(t.String(), "sync.Once")
}

// skipCall reports calls that must stay compile-time constant expressions:
// constant-capable builtins and the unsafe package's size/offset builtins.
func skipCall(call *ast.CallExpr, info *types.Info) bool {
	switch f := call.Fun.(type) {
	case *ast.Ident:
		obj, ok := info.Uses[f].(*types.Builtin)
		if !ok {
			return false
		}
		switch obj.Name() {
		case "len", "cap", "min", "max", "complex", "real", "imag":
			return true
		}
		return false
	case *ast.SelectorExpr:
		if id, ok := f.X.(*ast.Ident); ok {
			if pkgName, ok := info.Uses[id].(*types.PkgName); ok {
				if pkgName.Imported().Path() == "unsafe" {
					return true
				}
			}
		}
	}
	return false
}

// qualifierFor returns a types.Qualifier that renders package names the way
// the file refers to them (respecting import aliases and dot imports).
// fileImportNames maps every import path this file uses to the name it is
// bound to there (explicit alias, the package's own name, or the name a
// selector uses when they differ).
func fileImportNames(file *ast.File, info *types.Info) map[string]string {
	local := map[string]string{}
	for _, imp := range file.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}
		if imp.Name != nil {
			if imp.Name.Name == "." || imp.Name.Name == "_" {
				continue
			}
			local[path] = imp.Name.Name
			continue
		}
		if obj, ok := info.Implicits[imp]; ok {
			if pn, ok := obj.(*types.PkgName); ok {
				local[path] = pn.Name()
			}
		}
		if _, ok := local[path]; !ok {
			if name := referencedPkgName(file, info, path); name != "" {
				local[path] = name
			}
		}
		if _, ok := local[path]; !ok {
			if base := path; base != "" {
				if i := strings.LastIndexByte(base, '/'); i >= 0 {
					base = base[i+1:]
				}
				local[path] = base
			}
		}
	}
	return local
}

// expressibleType renders t as a Go type expression that may be written in
// a file of package pkgPath with the import names the file already has.
// Only named basic types, their pointers, slices, arrays, maps and the
// predeclared basics are rendered; anything else (type parameters, named
// container types, structs, interfaces) is rejected so the replacement can
// never fail to compile.
func expressibleType(t types.Type, pkgPath string, imports map[string]string) (string, bool) {
	switch x := t.(type) {
	case *types.Named:
		obj := x.Obj()
		if obj == nil {
			return "", false
		}
		// An instantiated generic type needs its type arguments in the
		// spelling; emitting only the base name cannot compile.
		if x.TypeArgs() != nil && x.TypeArgs().Len() > 0 {
			return "", false
		}
		if _, ok := x.Underlying().(*types.Basic); !ok {
			return "", false
		}
		if obj.Pkg() == nil {
			return obj.Name(), true
		}
		if obj.Pkg().Path() == pkgPath {
			// Same package: unexported named types are just as visible.
			// (A function-local type cannot be named at package scope; its
			// parent is the enclosing function and has no package scope.)
			if obj.Parent() != obj.Pkg().Scope() {
				return "", false
			}
			return obj.Name(), true
		}
		name, ok := imports[obj.Pkg().Path()]
		if !ok || !obj.Exported() {
			return "", false
		}
		return name + "." + obj.Name(), true
	case *types.Basic:
		if x.Info()&types.IsUntyped != 0 {
			return "", false
		}
		return x.Name(), true
	case *types.Pointer:
		elem, ok := expressibleType(x.Elem(), pkgPath, imports)
		if !ok {
			return "", false
		}
		return "*" + elem, true
	case *types.Slice:
		elem, ok := expressibleType(x.Elem(), pkgPath, imports)
		if !ok {
			return "", false
		}
		return "[]" + elem, true
	case *types.Array:
		elem, ok := expressibleType(x.Elem(), pkgPath, imports)
		if !ok {
			return "", false
		}
		return fmt.Sprintf("[%d]%s", x.Len(), elem), true
	case *types.Map:
		k, ok := expressibleType(x.Key(), pkgPath, imports)
		if !ok {
			return "", false
		}
		v, ok := expressibleType(x.Elem(), pkgPath, imports)
		if !ok {
			return "", false
		}
		return "map[" + k + "]" + v, true
	}
	return "", false
}

// referencedPkgName finds the local name of an import by looking at how this
// file uses it.
func referencedPkgName(file *ast.File, info *types.Info, path string) string {
	name := ""
	ast.Inspect(file, func(n ast.Node) bool {
		if name != "" {
			return false
		}
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if id, ok := sel.X.(*ast.Ident); ok {
				if pn, ok := info.Uses[id].(*types.PkgName); ok && pn.Imported().Path() == path {
					name = id.Name
					return false
				}
			}
		}
		return true
	})
	return name
}

const placeholderKey = "__MYGO_KEY__"

// patchValueKey fills the key placeholder in a generated replacement.
func patchValueKey(repl string, key uint32) string {
	return strings.Replace(repl, placeholderKey, strconv.FormatUint(uint64(key), 10), 1)
}

// valueOnlyChanges compares the built snapshot's token streams against the
// files on disk. It returns the new runtime values when every difference is
// at an instrumented literal site (ok=true, changed=true), ok with no changes
// for comment-only edits, or ok=false when a recompile is needed. snapshot is
// the exact disk content the comparison consumed: callers record that, not a
// fresh read, or a save landing in between would be marked applied unheeded.
// A snapshot passed by the caller is read instead of the disk, so the
// comparison sees exactly the bytes the round started from and the round
// reads the tree once.
func (g *gen) valueOnlyChanges(taken ...map[string][]byte) (updates []valueUpdate, changed bool, ok bool, snapshot map[string][]byte) {
	if !g.instrumented || len(g.manifest) == 0 || g.content == nil {
		verbosef("values: no manifest (instrumented=%v manifest=%d content=%d)", g.instrumented, len(g.manifest), len(g.content))
		return nil, false, false, nil
	}
	files := watchFiles(g.root)
	// New or deleted files are structural.
	if len(files) != len(g.content) {
		verbosef("values: file count changed (%d -> %d)", len(g.content), len(files))
		return nil, false, false, nil
	}
	for _, f := range files {
		if _, tracked := g.content[f]; !tracked {
			verbosef("values: new file %s", f)
			return nil, false, false, nil
		}
	}
	snapshot = make(map[string][]byte, len(files))
	var read func(string) ([]byte, error)
	if len(taken) > 0 && taken[0] != nil {
		read = func(f string) ([]byte, error) {
			if b, ok := taken[0][f]; ok {
				return b, nil
			}
			// A file the snapshot could not read: ask the disk, so a transient
			// error is reported rather than taken for identical content.
			return os.ReadFile(f)
		}
	} else {
		read = os.ReadFile
	}
	for _, f := range files {
		before := g.content[f]
		now, err := read(f)
		if err != nil {
			return nil, false, false, nil
		}
		snapshot[f] = now
		if bytes.Equal(before, now) {
			continue
		}
		// Reconstruct the uninstrumented source the previous build was made
		// from (the transformed main for app mode).
		oldBuild := before
		if g.transformedMain == f {
			out, _, terr := transformMain(before, f)
			if terr != nil {
				return nil, false, false, nil
			}
			oldBuild = out
		}
		if oldBuild == nil {
			verbosef("values: no old source for %s", f)
			return nil, false, false, nil
		}
		newBuild := now
		fs, hasSites := g.manifest[f]
		if hasSites && fs.Transformed {
			out, _, err := transformMain(now, f)
			if err != nil {
				return nil, false, false, nil
			}
			newBuild = out
		} else if g.transformedMain == f {
			out, _, err := transformMain(now, f)
			if err != nil {
				return nil, false, false, nil
			}
			newBuild = out
		}
		// //go:build / //go:embed / etc. are comments to go/scanner but are
		// compiler directives. A comment-only optimization must not skip them.
		if !sameBuildDirectives(oldBuild, newBuild) {
			verbosef("values: compiler directive changed in %s", f)
			return nil, false, false, nil
		}
		// A cgo file's C preamble, #cgo flags and //export comments are
		// compiled into the binary even though go/scanner reports them as
		// comments. Never take the comment-only shortcut on such a file.
		if !bytes.Equal(oldBuild, newBuild) && (importsC(oldBuild) || importsC(newBuild)) {
			verbosef("values: cgo source changed in %s", f)
			return nil, false, false, nil
		}
		oldToks := scanTokens(oldBuild)
		newToks := scanTokens(newBuild)
		if len(oldToks) != len(newToks) {
			verbosef("values: token count changed in %s (%d -> %d)", f, len(oldToks), len(newToks))
			return nil, false, false, nil
		}
		byTok := map[int]site{}
		for _, s := range fs.Sites {
			byTok[s.Token] = s
		}
		for i := range oldToks {
			o, n := oldToks[i], newToks[i]
			if o.tok == n.tok && o.text == n.text {
				continue
			}
			s, instrumented := byTok[i]
			if !instrumented {
				verbosef("values: unmapped token change in %s at token %d (%s %q -> %s %q)", f, i, o.tok, o.text, n.tok, n.text)
				return nil, false, false, nil
			}
			upd, ok := validateSiteValue(s, n)
			if !ok {
				verbosef("values: new value not valid for site %d (%s %s -> %s %q)", s.Key, s.Kind, s.Type, n.tok, n.text)
				return nil, false, false, nil
			}
			updates = append(updates, upd)
			changed = true
		}
	}
	return updates, changed, true, snapshot
}

// sameBuildDirectives compares the comments the Go tool reads as build
// constraints or directives. Ordinary comments remain a no-op.
func sameBuildDirectives(a, b []byte) bool {
	left, right := buildDirectives(a), buildDirectives(b)
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

func importsC(src []byte) bool {
	f, err := parser.ParseFile(token.NewFileSet(), "", src, parser.ImportsOnly)
	if err != nil {
		return false
	}
	for _, imp := range f.Imports {
		if p, err := strconv.Unquote(imp.Path.Value); err == nil && p == "C" {
			return true
		}
	}
	return false
}

type buildDirective struct {
	text     string
	tokIndex int // non-comment tokens before the comment: position matters too
}

func buildDirectives(src []byte) []buildDirective {
	fset := token.NewFileSet()
	f := fset.AddFile("", fset.Base(), len(src))
	var sc scanner.Scanner
	sc.Init(f, src, nil, scanner.ScanComments)
	var out []buildDirective
	tokens := 0
	for {
		_, tok, lit := sc.Scan()
		if tok == token.EOF {
			break
		}
		if tok != token.COMMENT {
			tokens++
			continue
		}
		if !strings.HasPrefix(lit, "//") {
			continue
		}
		lit = strings.ReplaceAll(lit, "\r\n", "\n")
		if strings.HasPrefix(lit, "//go:") || strings.HasPrefix(lit, "// +build") {
			out = append(out, buildDirective{text: lit, tokIndex: tokens})
		}
	}
	return out
}

type tokItem struct {
	tok  token.Token
	text string
}

func scanTokens(src []byte) []tokItem {
	fset := token.NewFileSet()
	f := fset.AddFile("", fset.Base(), len(src))
	var sc scanner.Scanner
	sc.Init(f, src, nil, 0) // comments skipped
	var out []tokItem
	for {
		_, tok, lit := sc.Scan()
		if tok == token.EOF {
			break
		}
		text := lit
		if text == "" {
			text = tok.String()
		}
		out = append(out, tokItem{tok: tok, text: text})
	}
	return out
}

// validateSiteValue checks that the new token is a legal value for the site's
// compiled type and converts it to a host value update.
func validateSiteValue(s site, t tokItem) (valueUpdate, bool) {
	u := valueUpdate{Key: s.Key, Kind: s.Kind}
	switch s.Kind {
	case "string":
		if t.tok != token.STRING {
			return u, false
		}
		v, err := strconv.Unquote(t.text)
		if err != nil {
			return u, false
		}
		// encoding/json replaces invalid UTF-8 bytes with U+FFFD; a Go string
		// literal may legitimately contain them via \xff escapes. Let the
		// compiler carry such a value instead of silently corrupting it.
		if !utf8.ValidString(v) {
			return u, false
		}
		u.S = v
	case "bool":
		if t.tok != token.IDENT || (t.text != "true" && t.text != "false") {
			return u, false
		}
		u.B = t.text == "true"
	case "int":
		if t.tok != token.INT {
			return u, false
		}
		v, err := strconv.ParseInt(strings.ReplaceAll(t.text, "_", ""), 0, 64)
		if err != nil {
			return u, false
		}
		if inRangeInt(v, s.Bits) != nil && s.Bits > 0 && s.Bits < 64 {
			return u, false
		}
		u.I = v
	case "uint":
		if t.tok != token.INT {
			return u, false
		}
		v, err := strconv.ParseUint(strings.ReplaceAll(t.text, "_", ""), 0, 64)
		if err != nil {
			return u, false
		}
		if s.Bits > 0 && s.Bits < 64 && v >= uint64(1)<<s.Bits {
			return u, false
		}
		u.U = v
	case "float":
		if t.tok != token.INT && t.tok != token.FLOAT {
			return u, false
		}
		bits := 64
		if s.Bits == 32 {
			bits = 32
		}
		v, err := strconv.ParseFloat(strings.ReplaceAll(t.text, "_", ""), bits)
		if err != nil {
			return u, false
		}
		u.F = v
	default:
		return u, false
	}
	return u, true
}

func inRangeInt(v int64, bits int) error {
	if bits <= 0 || bits >= 64 {
		return nil
	}
	min := -(int64(1) << (bits - 1))
	max := (int64(1) << (bits - 1)) - 1
	if v < min || v > max {
		return fmt.Errorf("out of range")
	}
	return nil
}
