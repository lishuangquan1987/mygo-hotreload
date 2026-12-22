package main

// listing.go: the build graph between rounds.
//
// `go list -deps -json -export <target>` says which packages a build
// compiles and where their export data lives. On a Gallery-sized module that
// one command opens several thousand source files: three to ten seconds on a
// machine whose file reads are scanned in real time. A rebuild round used to
// pay it before `go build` paid the same scan again, so the listing alone was
// a third of a round.
//
// The listing only changes when the module files, the toolchain, the build
// flags or the set of package directories change, so it is kept between
// rounds under a key of exactly those inputs, and each package's file list
// is refreshed from the round's source snapshot. Export data is then only
// needed for packages outside the module (their sources never change between
// go.mod edits): the module's own packages are type-checked from source, so
// no export data is compiled for them at all. When the listing cannot answer
// an import (missing export data, a module package it does not know), the
// round relists once and checks again — the old behaviour is the fallback.

import (
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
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
)

// listModule is the part of go list's Module field the listing depends on.
type listModule struct {
	Dir     string
	Main    bool
	Replace *listReplace
}

// listReplace is a replace directive that points at a directory: those
// sources live outside the project snapshot and can change under the cache.
type listReplace struct{ Dir string }

// listError is go list's Error field (present with -e).
type listError struct{ Err string }

// pkgListing is one project's build graph as `go list` reported it.
type pkgListing struct {
	// key covers module files, build flags, the toolchain, the target and the
	// set of directories holding Go sources.
	key string
	// pkgs are the module's own packages, in go list's dependency order
	// (a dependency always precedes its importers).
	pkgs []listPkg
	// exports maps an import path to the export-data file go list produced.
	exports map[string]string
	// replaced are directories a replace directive points at, and replacedSum
	// fingerprints their sources: a checkout that changed needs a relist.
	replaced    []string
	replacedSum string
}

var listings = struct {
	mu     sync.Mutex
	byRoot map[string]*pkgListing
}{byRoot: map[string]*pkgListing{}}

// dropListing forgets a project's listing, forcing the next one to relist.
func dropListing(root string) {
	listings.mu.Lock()
	delete(listings.byRoot, root)
	listings.mu.Unlock()
}

var goToolVersion = sync.OnceValue(func() string {
	out, err := exec.Command("go", "env", "GOVERSION").Output()
	if err != nil || len(strings.TrimSpace(string(out))) == 0 {
		return runtime.Version()
	}
	return strings.TrimSpace(string(out))
})

// listingInputs fingerprints what decides a listing besides the sources:
// module files, build flags and the toolchain. A handful of small files.
func (g *gen) listingInputs() string {
	h := sha1.New()
	add := func(path string) {
		if path == "" {
			return
		}
		b, err := os.ReadFile(path)
		if err != nil {
			fmt.Fprintf(h, "\x00%s:missing", path)
			return
		}
		fmt.Fprintf(h, "\x00%s\x00", path)
		h.Write(b)
	}
	for _, name := range []string{"go.mod", "go.sum", "go.work", "go.work.sum"} {
		add(filepath.Join(g.root, name))
	}
	add(g.modfile)
	if strings.HasSuffix(g.modfile, ".mod") {
		add(strings.TrimSuffix(g.modfile, ".mod") + ".sum")
	}
	for _, k := range []string{"GOFLAGS", "GOOS", "GOARCH", "GOARM", "GO386", "GOMIPS", "CGO_ENABLED", "GOWORK", "GOEXPERIMENT"} {
		fmt.Fprintf(h, "\x00env=%s=%s", k, os.Getenv(k))
	}
	h.Write([]byte("\x00target=" + g.target))
	h.Write([]byte("\x00tool=" + goToolVersion()))
	return hex.EncodeToString(h.Sum(nil))
}

// dirFingerprint hashes the set of directories holding Go sources: a new or
// removed package directory changes the graph, an edit inside an existing one
// does not.
func dirFingerprint(snap map[string][]byte) string {
	dirs := make([]string, 0, len(snap))
	seen := map[string]bool{}
	for path := range snap {
		d := filepath.Dir(path)
		if !seen[d] {
			seen[d] = true
			dirs = append(dirs, d)
		}
	}
	sort.Strings(dirs)
	h := sha1.New()
	for _, d := range dirs {
		h.Write([]byte(d))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// filesFingerprint hashes every Go file under the given directories.
func filesFingerprint(dirs []string) string {
	h := sha1.New()
	var files []string
	for _, dir := range dirs {
		_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if strings.HasSuffix(path, ".go") {
				files = append(files, path)
			}
			return nil
		})
	}
	sort.Strings(files)
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		h.Write([]byte(f))
		h.Write(b)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// packages answers the module's packages and the export data of everything
// else the build imports, from the cache when its key still holds. force
// relists. A nil listing means go list failed.
func (g *gen) packages(snap map[string][]byte, force bool) ([]listPkg, map[string]string, *pkgListing) {
	key := g.listingInputs() + "\x00" + dirFingerprint(snap)
	listings.mu.Lock()
	l := listings.byRoot[g.root]
	if force || l == nil || l.key != key {
		listings.mu.Unlock()
		l = g.relist(key)
		if l == nil {
			return nil, nil, nil
		}
		listings.mu.Lock()
		listings.byRoot[g.root] = l
	}
	listings.mu.Unlock()
	if len(l.replaced) > 0 && filesFingerprint(l.replaced) != l.replacedSum {
		verbosef("values: a replaced module changed under the cached listing; relisting")
		l = g.relist(key)
		if l == nil {
			return nil, nil, nil
		}
		listings.mu.Lock()
		listings.byRoot[g.root] = l
		listings.mu.Unlock()
	}
	return l.refresh(snap), l.exports, l
}

// relist runs go list for the target and keeps what the next rounds need.
func (g *gen) relist(key string) *pkgListing {
	all, err := g.goList()
	if err != nil {
		return nil
	}
	rootClean := filepath.Clean(g.root) + string(filepath.Separator)
	genClean := filepath.Clean(g.dir)
	l := &pkgListing{key: key, exports: map[string]string{}}
	replaced := map[string]bool{}
	for _, p := range all {
		if p.Export != "" {
			l.exports[p.ImportPath] = p.Export
		}
		if p.Module != nil && p.Module.Replace != nil && p.Module.Replace.Dir != "" && !p.Module.Main {
			replaced[p.Module.Replace.Dir] = true
		}
		if p.Standard || p.Dir == "" || len(p.GoFiles) == 0 || len(p.CgoFiles) > 0 {
			continue
		}
		clean := filepath.Clean(p.Dir)
		if !strings.HasPrefix(clean+string(filepath.Separator), rootClean) {
			continue
		}
		// Generated state lives under .mygopreview (hostlib copy, prebuild
		// clones, generated entries): never instrument the preview's own
		// machinery, whichever directory is the current work dir.
		if strings.HasPrefix(clean, genClean+string(filepath.Separator)) || clean == genClean ||
			strings.Contains(string(filepath.Separator)+strings.TrimPrefix(clean, rootClean), string(filepath.Separator)+".mygopreview"+string(filepath.Separator)) {
			continue
		}
		l.pkgs = append(l.pkgs, p)
	}
	for d := range replaced {
		l.replaced = append(l.replaced, d)
	}
	sort.Strings(l.replaced)
	if len(l.replaced) > 0 {
		l.replacedSum = filesFingerprint(l.replaced)
	}
	return l
}

// refresh re-derives each package's GoFiles from the round's snapshot: files
// added, removed or given another build tag inside a known package directory
// are seen without a relist. Packages left without files drop out.
func (l *pkgListing) refresh(snap map[string][]byte) []listPkg {
	byDir := map[string][]string{}
	for path := range snap {
		base := filepath.Base(path)
		if strings.HasSuffix(base, "_test.go") || base == pvHelperFile {
			continue
		}
		dir := filepath.Dir(path)
		byDir[dir] = append(byDir[dir], base)
	}
	out := make([]listPkg, 0, len(l.pkgs))
	for _, p := range l.pkgs {
		names := byDir[filepath.Clean(p.Dir)]
		sort.Strings(names)
		files := make([]string, 0, len(names))
		for _, name := range names {
			path := filepath.Join(p.Dir, name)
			if skippedByTagOverlay(path, snap) {
				continue
			}
			// go list keeps the files whose package clause names the package.
			// One whose clause cannot be read is kept: the type-check then
			// fails on it, exactly as go list reported an error for it.
			if pkg, ok := packageClause(snap[path]); ok && pkg != p.Name {
				continue
			}
			files = append(files, name)
		}
		if len(files) == 0 {
			continue
		}
		p.GoFiles = files
		out = append(out, p)
	}
	return out
}

// packageClause reads a file's package clause without parsing the file.
func packageClause(src []byte) (string, bool) {
	f, err := parser.ParseFile(token.NewFileSet(), "", src, parser.PackageClauseOnly)
	if err != nil || f.Name == nil {
		return "", false
	}
	return f.Name.Name, true
}

// goList runs `go list` for the target and decodes every package of the
// build graph, packages outside the module included (their export data is
// what the type-checker imports).
func (g *gen) goList() ([]listPkg, error) {
	args := []string{"list", "-modfile=" + g.modfile, "-overlay=" + g.overlay, "-export", "-deps", "-e", "-json", g.target}
	cmd := exec.Command("go", args...)
	cmd.Dir = g.root
	configureChildProcess(cmd)
	out, err := cmd.Output()
	if err != nil && len(out) == 0 {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(out))
	var pkgs []listPkg
	for {
		var p listPkg
		if derr := dec.Decode(&p); derr != nil {
			break
		}
		pkgs = append(pkgs, p)
	}
	return pkgs, nil
}

// pkgCheck is one local package's type-check outcome.
type pkgCheck struct {
	pkg   listPkg
	units []fileUnit
	ok    bool
}

type checkResult struct {
	pkg   *types.Package
	units []fileUnit
	err   error
}

// sourceChecker type-checks the module's packages from source, each against
// the export data of everything outside the module and the already-checked
// source of the module's other packages. Packages run a dependency level at
// a time, so an import always finds its package finished.
type sourceChecker struct {
	g       *gen
	snap    map[string][]byte
	exports map[string]string
	local   map[string]listPkg
	order   []string
	fset    *token.FileSet
	gc      types.Importer
	mu      sync.Mutex
	done    map[string]*checkResult
	busy    map[string]bool
	// stale is set when the cached listing could not answer an import:
	// missing export data, or a module package the listing does not know.
	stale bool
	// epoch is the listing's key: every cached check belongs to it (module
	// files or export data changed means nothing may be reused).
	epoch  string
	keysMu sync.Mutex
	keys   map[string]string
}

// checkLocalPackages type-checks every local package and returns the results
// in pkgs order, with stale reporting whether the listing needs a relist.
func (g *gen) checkLocalPackages(pkgs []listPkg, exports map[string]string, snap map[string][]byte, epoch string) (results []pkgCheck, stale bool) {
	c := &sourceChecker{
		g: g, snap: snap, exports: exports,
		local: map[string]listPkg{},
		fset:  token.NewFileSet(),
		done:  map[string]*checkResult{},
		busy:  map[string]bool{},
		epoch: epoch, keys: map[string]string{},
	}
	// One importer for every external package, opening the export files the
	// listing named. A file that has vanished (a pruned build cache) or an
	// import the listing never saw marks the listing stale.
	c.gc = importer.ForCompiler(c.fset, "gc", func(path string) (io.ReadCloser, error) {
		f := exports[path]
		if f == "" {
			// An import the listing never saw (a dependency first used by the
			// file just saved): export data has to be produced once.
			c.markStale()
			return nil, fmt.Errorf("no export data for %s", path)
		}
		rc, err := os.Open(f)
		if err != nil {
			c.markStale()
			return nil, err
		}
		return rc, nil
	})
	for _, p := range pkgs {
		c.local[p.ImportPath] = p
		c.order = append(c.order, p.ImportPath)
	}
	return c.run(), c.stale
}

func (c *sourceChecker) markStale() {
	c.mu.Lock()
	c.stale = true
	c.mu.Unlock()
}

// Import is the importer go/types calls for every import of a local package.
func (c *sourceChecker) Import(path string) (*types.Package, error) {
	if path == "unsafe" {
		return types.Unsafe, nil
	}
	if _, isLocal := c.local[path]; isLocal {
		r := c.check(path)
		return r.pkg, r.err
	}
	// One *types.Package per import path for as long as the listing holds:
	// a package remembered from last round and one checked now must agree
	// on the identity of every type they share.
	return c.extPackage(path)
}

// run checks the packages level by level, four at a time.
func (c *sourceChecker) run() []pkgCheck {
	level := make(map[string]int, len(c.order))
	maxLevel := 0
	for _, path := range c.order {
		lv := 0
		for _, d := range c.local[path].Deps {
			if _, isLocal := c.local[d]; isLocal && level[d] >= lv {
				lv = level[d] + 1
			}
		}
		level[path] = lv
		if lv > maxLevel {
			maxLevel = lv
		}
	}
	out := make([]pkgCheck, len(c.order))
	sem := make(chan struct{}, 4)
	for lv := 0; lv <= maxLevel; lv++ {
		var wg sync.WaitGroup
		for i, path := range c.order {
			if level[path] != lv {
				continue
			}
			wg.Add(1)
			go func(i int, path string) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				r := c.check(path)
				if r.err != nil || len(r.units) == 0 {
					verbosef("values: skipped %s (ok=%v units=%d err=%v)", path, r.err == nil, len(r.units), r.err)
				}
				out[i] = pkgCheck{pkg: c.local[path], units: r.units, ok: r.err == nil}
			}(i, path)
		}
		wg.Wait()
	}
	return out
}

// check type-checks one package once; a concurrent request finds the result.
// A package still being checked is a dependency cycle (the levels made every
// real dependency finish first): it is reported, as the compiler would.
func (c *sourceChecker) check(path string) *checkResult {
	c.mu.Lock()
	if r, ok := c.done[path]; ok {
		c.mu.Unlock()
		return r
	}
	if c.busy[path] {
		c.mu.Unlock()
		return &checkResult{err: fmt.Errorf("import cycle not allowed: %s", path)}
	}
	c.busy[path] = true
	p := c.local[path]
	c.mu.Unlock()
	r := c.checkLocal(p)
	c.mu.Lock()
	c.done[path] = r
	delete(c.busy, path)
	c.mu.Unlock()
	return r
}

// read yields a file as the build sees it: the overlay first, then the
// snapshot, then the disk.
func (c *sourceChecker) read(path string) ([]byte, error) {
	if dst, ok := c.g.baseOverlay[path]; ok {
		return c.g.sourceBytes(dst)
	}
	if dst, ok := c.g.overlayPathFor(path); ok {
		return c.g.sourceBytes(dst)
	}
	if b, ok := c.snap[path]; ok {
		return b, nil
	}
	return c.g.sourceBytes(path)
}

func (c *sourceChecker) checkLocal(p listPkg) *checkResult {
	var names []string
	var contents [][]byte
	for _, name := range p.GoFiles {
		if strings.HasPrefix(name, ".") || name == pvHelperFile {
			continue
		}
		path := filepath.Join(p.Dir, name)
		b, err := c.read(path)
		if err != nil {
			return &checkResult{err: err}
		}
		names = append(names, path)
		contents = append(contents, b)
	}
	if len(names) == 0 {
		return &checkResult{err: fmt.Errorf("%s has no source files", p.ImportPath)}
	}
	// The files as this round reads them, plus what the packages it imports
	// resolved to, identify the check: an unchanged package is answered
	// from the last round's.
	key := c.cacheKey(p, names, contents)
	if r := c.cachedResult(p.ImportPath, key); r != nil {
		c.remember(p.ImportPath, key, r)
		verbosef("values: %s unchanged since its last check", p.ImportPath)
		return r
	}
	var files []*ast.File
	for i, path := range names {
		af, err := parser.ParseFile(c.fset, path, contents[i], 0)
		if err != nil {
			c.remember(p.ImportPath, key, &checkResult{err: err})
			return &checkResult{err: err}
		}
		files = append(files, af)
	}
	// The listing's dependency graph must still describe this package: an
	// import of a module package it does not list as a dependency (one first
	// used by the file just saved) would be checked out of order, so relist.
	listed := map[string]bool{}
	for _, d := range p.Deps {
		listed[d] = true
	}
	for _, af := range files {
		for _, imp := range af.Imports {
			ipath, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				continue
			}
			if _, isLocal := c.local[ipath]; isLocal && !listed[ipath] {
				verbosef("values: %s now imports %s, which the listing does not know as its dependency; relisting", p.ImportPath, ipath)
				c.markStale()
			}
		}
	}
	info := &types.Info{
		Types:     make(map[ast.Expr]types.TypeAndValue),
		Defs:      make(map[*ast.Ident]types.Object),
		Uses:      make(map[*ast.Ident]types.Object),
		Implicits: make(map[ast.Node]types.Object),
	}
	tpkg, err := (&types.Config{Importer: c}).Check(p.ImportPath, c.fset, files, info)
	if err != nil {
		r := &checkResult{err: err}
		c.remember(p.ImportPath, key, r)
		return r
	}
	an := &pkgAnalysis{files: files, info: info}
	units := c.g.fileUnits(p.ImportPath, files, names, contents, info, c.fset, an)
	verbosef("values: checked %s from source (%d files)", p.ImportPath, len(files))
	r := &checkResult{pkg: tpkg, units: units}
	c.remember(p.ImportPath, key, r)
	return r
}
