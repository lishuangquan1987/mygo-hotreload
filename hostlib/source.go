package hostlib

import (
	"embed"
	"io/fs"
)

//go:embed *.go
var sourceFS embed.FS

// Sources returns this package's own source files. cmd/mygo-preview vendors a
// private copy of the host into every project it previews, which keeps a
// single compiled binary self-contained (no checkout, no network) and lets it
// pick the driver that matches the project's mygo generation.
func Sources() fs.FS { return sourceFS }
