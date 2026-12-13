package main

import "testing"

// The common design-time edit: one label changes while the same word stays
// elsewhere in the file (a second sample, or the go:embed'd copy of the
// source). This must be patchable in place, not recompiled.
func TestOneStringChangeRepeatedLabel(t *testing.T) {
	old := []byte("a := \"保存\"\nb := \"保存\"\nc := \"其它\"\n")
	fresh := []byte("a := \"保存\"\nb := \"储存\"\nc := \"其它\"\n")
	o, n, ok := oneStringChange(old, fresh)
	if !ok || o != "保存" || n != "储存" {
		t.Fatalf("got ok=%v %q->%q, want 保存->储存", ok, o, n)
	}
}

// A comment is not a literal: changing only a comment must not be mistaken
// for a code change, and changing a comment alongside a literal is still one
// literal change.
func TestOneStringChangeIgnoresComments(t *testing.T) {
	old := []byte("// 保存\nx(\"保存\")\n")
	fresh := []byte("// 储存\nx(\"保存\")\n")
	if _, _, ok := oneStringChange(old, fresh); ok {
		t.Fatal("comment-only edit reported as a literal change")
	}
}

// Different lengths, two literals, and a changed literal count are structural
// edits that only a recompile can express.
func TestOneStringChangeRejects(t *testing.T) {
	cases := [][2]string{
		{"x(\"abc\")", "x(\"abcd\")"},                // length
		{"x(\"a\"); y(\"b\")", "x(\"c\"); y(\"d\")"}, // two literals
		{"x(\"a\")", "x(\"a\"); x(\"a\")"},           // count changed
		{"x(\"a\")", "x(\"a\")"},                     // nothing
	}
	for _, c := range cases {
		if _, _, ok := oneStringChange([]byte(c[0]), []byte(c[1])); ok {
			t.Errorf("%q -> %q: reported patchable", c[0], c[1])
		}
	}
}
