package hostlib

import (
	"embed"
	"io/fs"
	"strings"
)

//go:embed *.go
var sourceFS embed.FS

// Sources returns this package's own source files, test files excluded: the
// go:embed pattern itself cannot express the exclusion, and shipping the
// host's tests into every vendored copy would leak them into the previewed
// project. cmd/mygo-preview walks exactly what this FS returns (files and
// directory listings), so the filter must hold for both.
func Sources() fs.FS {
	return filteredFS{fs: sourceFS}
}

// filteredFS is a read-only view of the embedded sources without *_test.go.
type filteredFS struct{ fs embed.FS }

func (f filteredFS) Open(name string) (fs.File, error) {
	if isTestSource(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return f.fs.Open(name)
}

// ReadDir makes filteredFS an fs.ReadDirFS: a plain Open-based fallback would
// hand out the whole embedded listing, test files included.
func (f filteredFS) ReadDir(name string) ([]fs.DirEntry, error) {
	entries, err := fs.ReadDir(f.fs, name)
	if err != nil {
		return nil, err
	}
	out := entries[:0]
	for _, e := range entries {
		if e.IsDir() || !isTestSource(e.Name()) {
			out = append(out, e)
		}
	}
	return out, nil
}

func isTestSource(name string) bool {
	return strings.HasSuffix(name, "_test.go")
}
