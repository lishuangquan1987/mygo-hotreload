package main

// checkcache.go: a package's source type-check, kept between rounds.
//
// A save changes one package; the packages that import it see a changed
// dependency, everything else sees exactly what it saw last round. The
// checker therefore remembers each successful type-check under a key of the
// package's own bytes plus the keys of the module packages it imports
// (their keys are computed first: dependencies sit at a lower level). A
// round then re-checks the edited package and its importers only.
//
// The cache is keyed by the listing's key as a whole: module files, build
// flags or export data changed means nothing may be reused. It is shared
// per project, so a speculative prebuild clone reuses the supervisor's
// checks; the units it hands out are copies, because each round fills in
// their sites.

import (
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"go/types"
	"os"
	"sort"
	"strings"
	"sync"
)

type cachedCheck struct {
	key   string
	pkg   *types.Package
	units []fileUnit
	err   bool
}

var checkCache = struct {
	mu    sync.Mutex
	epoch string
	byPkg map[string]cachedCheck
}{byPkg: map[string]cachedCheck{}}

// extPackages keeps one *types.Package per import path outside the module
// for as long as the listing holds. go/types compares type identities, not
// names: a local package remembered from last round and one checked now
// must see the very same style.Color, or the same type is reported as
// incompatible. Imports are serialised so two checks cannot create two
// instances of one path.
var extPackages = struct {
	mu     sync.Mutex
	epoch  string
	byPath map[string]*types.Package
}{byPath: map[string]*types.Package{}}

// extPackage answers an import from export data, the same instance every
// time within the listing's lifetime.
func (c *sourceChecker) extPackage(path string) (*types.Package, error) {
	extPackages.mu.Lock()
	defer extPackages.mu.Unlock()
	if extPackages.epoch != c.epoch {
		extPackages.epoch = c.epoch
		extPackages.byPath = map[string]*types.Package{}
	}
	if p, ok := extPackages.byPath[path]; ok {
		return p, nil
	}
	p, err := c.gc.Import(path)
	if err != nil {
		return nil, err
	}
	extPackages.byPath[path] = p
	return p, nil
}

// cacheKey fingerprints a package as the checker sees it.
func (c *sourceChecker) cacheKey(p listPkg, names []string, contents [][]byte) string {
	h := sha1.New()
	fmt.Fprintf(h, "%s\x00%s\x00", c.epoch, p.ImportPath)
	for i, path := range names {
		h.Write([]byte(path))
		h.Write(bytes.ReplaceAll(contents[i], []byte("\r\n"), []byte("\n")))
	}
	c.keysMu.Lock()
	for _, d := range p.Deps {
		if key, ok := c.keys[d]; ok {
			fmt.Fprintf(h, "%s=%s\x00", d, key)
		}
	}
	c.keysMu.Unlock()
	return hex.EncodeToString(h.Sum(nil))
}

// cachedResult returns the remembered result under exactly this key, with
// the units copied (the caller fills their sites in). A nil result means
// nothing is remembered for this package as it stands.
func (c *sourceChecker) cachedResult(path, key string) *checkResult {
	checkCache.mu.Lock()
	defer checkCache.mu.Unlock()
	if checkCache.epoch != c.epoch {
		return nil
	}
	old, ok := checkCache.byPkg[path]
	if !ok || old.key != key || old.err {
		return nil
	}
	return &checkResult{pkg: old.pkg, units: append([]fileUnit(nil), old.units...)}
}

// remember keeps the outcome for the next round, and publishes the package's
// key for the packages that import it. A package that does not check now is
// not kept: it is re-checked once the editor fixes it.
func (c *sourceChecker) remember(path, key string, r *checkResult) {
	c.keysMu.Lock()
	c.keys[path] = key
	c.keysMu.Unlock()
	checkCache.mu.Lock()
	if checkCache.epoch != c.epoch {
		checkCache.epoch = c.epoch
		checkCache.byPkg = map[string]cachedCheck{}
	}
	kept := cachedCheck{key: key, err: r.err != nil}
	if r.err == nil {
		kept.pkg, kept.units = r.pkg, append([]fileUnit(nil), r.units...)
	}
	checkCache.byPkg[path] = kept
	checkCache.mu.Unlock()
}

// skipSignature fingerprints a one-shot skip set: a file's sites depend on
// exactly which functions were excluded from instrumentation.
func skipSignature(skip map[*types.Func]bool) string {
	names := make([]string, 0, len(skip))
	for fn := range skip {
		names = append(names, fn.FullName())
	}
	sort.Strings(names)
	sum := sha1.Sum([]byte(strings.Join(names, "\x00")))
	return hex.EncodeToString(sum[:])
}

type cachedSites struct {
	key   string
	sites []siteEdit
}

// sitesCache keeps a file's literal sites while its bytes and the one-shot
// skip set it was collected under are unchanged: collecting them over a
// Gallery-sized module is a sixth of a second per round for the same result.
var sitesCache = struct {
	mu     sync.Mutex
	epoch  string
	byFile map[string]cachedSites
}{byFile: map[string]cachedSites{}}

// sitesFor answers a file's literal sites from the cache when the file and
// the skip set are those they were collected for. Offsets index the raw
// bytes, so line endings are part of the key.
func (g *gen) sitesFor(path string, src []byte, sig string, compute func() []siteEdit) []siteEdit {
	sum := sha1.Sum(src)
	key := hex.EncodeToString(sum[:]) + "\x00" + sig
	sitesCache.mu.Lock()
	if sitesCache.epoch != g.checkEpoch {
		sitesCache.epoch = g.checkEpoch
		sitesCache.byFile = map[string]cachedSites{}
	}
	if c, ok := sitesCache.byFile[path]; ok && c.key == key {
		sitesCache.mu.Unlock()
		return append([]siteEdit(nil), c.sites...)
	}
	sitesCache.mu.Unlock()
	sites := compute()
	sitesCache.mu.Lock()
	sitesCache.byFile[path] = cachedSites{key: key, sites: sites}
	sitesCache.mu.Unlock()
	return sites
}

// writeFileCached is writeFileIfChanged for a file this generator wrote: the
// hash of what it last wrote is remembered, so an unchanged file is neither
// read again nor written again.
func (g *gen) writeFileCached(path string, data []byte) error {
	sum := sha1.Sum(data)
	h := hex.EncodeToString(sum[:])
	if g.written == nil {
		g.written = map[string]string{}
	}
	if g.written[path] == h {
		if _, err := os.Stat(path); err == nil {
			return nil
		}
	}
	if err := writeFileIfChanged(path, data); err != nil {
		return err
	}
	g.written[path] = h
	return nil
}
