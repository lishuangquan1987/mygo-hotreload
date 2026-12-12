package main

import (
	"bytes"
	"go/scanner"
	"go/token"
	"strconv"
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
func oneStringChange(oldSrc, newSrc []byte) (old, fresh string, ok bool) {
	if bytes.Equal(oldSrc, newSrc) {
		return "", "", false
	}
	removed, added := literalDiff(stringLiterals(oldSrc), stringLiterals(newSrc))
	if len(removed) != 1 || len(added) != 1 {
		return "", "", false // a structural edit: compile it
	}
	if len(removed[0]) != len(added[0]) {
		return "", "", false // lengths are baked into the machine code
	}
	if removed[0] == added[0] {
		return "", "", false
	}
	return removed[0], added[0], true
}

// literalDiff compares two literal multisets.
func literalDiff(before, after []string) (removed, added []string) {
	count := make(map[string]int, len(before))
	for _, s := range before {
		count[s]++
	}
	for _, s := range after {
		count[s]--
	}
	for _, s := range before { // deterministic order: follow the source
		if count[s] > 0 {
			removed = append(removed, s)
			count[s]--
		}
	}
	for _, s := range after {
		if count[s] < 0 {
			added = append(added, s)
			count[s]++
		}
	}
	return removed, added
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
