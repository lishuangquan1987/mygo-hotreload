//go:build !windows

package hostlib

import "fmt"

// TextPatch replaces one string literal with another of the same byte length.
type TextPatch struct {
	Old string `json:"old"`
	New string `json:"new"`
}

// patchTextInProcess is Windows-only: elsewhere the preview falls back to a
// recompile, which is always correct.
func patchTextInProcess(pairs []TextPatch) (int, error) {
	return 0, fmt.Errorf("in-place text patching is only implemented on Windows")
}
