package main

import (
	"bytes"
	"fmt"
	"go/scanner"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
)

// stringLiterals collects a Go file's string literals, unquoted, in order.
func stringLiterals(src []byte) []string {
	fset := token.NewFileSet()
	file := fset.AddFile("", fset.Base(), len(src))
	var s scanner.Scanner
	s.Init(file, src, nil, 0)
	var out []string
	for {
		_, tok, lit := s.Scan()
		if tok == token.EOF {
			return out
		}
		if tok != token.STRING {
			continue
		}
		if v, err := strconv.Unquote(lit); err == nil {
			out = append(out, v)
		}
	}
}

// oneStringChange reports the single literal replaced between two versions of a
// file, when the replacement has the same byte length (the only case that can
// be written over the running image in place). Anything else needs a recompile.
//
// The comparison is positional: the literal sequences of both versions are
// lined up and must differ at exactly one index. A multiset diff would miss
// the most common design-time edit 鈥?a label that appears more than once in a
// file (in a view and in its go:embed'd source, or in two samples) 鈥?because
// changing one occurrence of "淇濆瓨" to "鍌ㄥ瓨" leaves the count of "淇濆瓨" merely
// one lower rather than removing it. The image patcher rewrites every
// occurrence of the old string anyway, so one positional change is enough.
func oneStringChange(oldSrc, newSrc []byte) (old, fresh string, ok bool) {
	if bytes.Equal(oldSrc, newSrc) {
		return "", "", false
	}
	before, after := stringLiterals(oldSrc), stringLiterals(newSrc)
	// A different literal count means a statement was added or removed: the
	// code shape changed, so no in-place patch can express it.
	if len(before) != len(after) {
		return "", "", false
	}
	old, fresh, changed := "", "", 0
	for i := range before {
		if before[i] == after[i] {
			continue
		}
		changed++
		if changed > 1 {
			return "", "", false // several literals moved: compile it
		}
		old, fresh = before[i], after[i]
	}
	if changed != 1 {
		return "", "", false
	}
	if len(old) != len(fresh) {
		return "", "", false // lengths are baked into the machine code
	}
	return old, fresh, true
}

// textOnlyChange looks for exactly one changed file whose only edit is a
// same-length string literal.
func (g *gen) textOnlyChange() (old, fresh string, ok bool) {
	var changed string
	var oldSrc []byte
	changes := 0
	for path, before := range g.content {
		now, err := readFileOrNil(path)
		if err != nil || bytes.Equal(before, now) {
			continue
		}
		changes++
		changed, oldSrc = path, before
	}
	if changes != 1 {
		return "", "", false
	}
	now, err := readFileOrNil(changed)
	if err != nil {
		return "", "", false
	}
	return oneStringChange(oldSrc, now)
}

// textOnlyChangeWhy explains, for verbose logs, why the last edit was not
// patchable: how many files changed and which rule rejected the edit.
func (g *gen) textOnlyChangeWhy() string {
	if g.content == nil {
		return "no source snapshot"
	}
	var changed []string
	for path, before := range g.content {
		now, err := readFileOrNil(path)
		if err != nil || bytes.Equal(before, now) {
			continue
		}
		changed = append(changed, filepath.Base(path))
	}
	if len(changed) != 1 {
		return fmt.Sprintf("%d files changed (%s)", len(changed), strings.Join(changed, ", "))
	}
	return "the edit is not a single same-length literal"
}
