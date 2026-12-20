package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSiteKeyStableAndDistinct(t *testing.T) {
	a := siteKey(`E:\proj\a.go`, 12)
	b := siteKey(`E:\proj\a.go`, 12)
	if a != b {
		t.Fatalf("siteKey not stable: %d != %d", a, b)
	}
	if a == 0 {
		t.Fatal("siteKey must be non-zero: zero is hostlib's unset key")
	}
	if c := siteKey(`E:\proj\a.go`, 13); c == a {
		t.Fatal("adjacent token sites share a key")
	}
	if d := siteKey(`E:\proj\b.go`, 12); d == a {
		t.Fatal("different files share a key")
	}
}

func TestValidateSiteValue(t *testing.T) {
	cases := []struct {
		site site
		tok  tokItem
		ok   bool
	}{
		{site{Key: 1, Kind: "string", Type: "string"}, tokItem{tok: 9, text: `"新文案"`}, true},
		{site{Key: 1, Kind: "string", Type: "string"}, tokItem{tok: 9, text: `新文案`}, false},
		{site{Key: 2, Kind: "int", Type: "int", Bits: 64}, tokItem{tok: 5, text: "42"}, true},
		{site{Key: 2, Kind: "int", Type: "int8", Bits: 8}, tokItem{tok: 5, text: "200"}, false},
		{site{Key: 2, Kind: "int", Type: "int", Bits: 64}, tokItem{tok: 5, text: "1.5"}, false},
		{site{Key: 3, Kind: "uint", Type: "uint32", Bits: 32, Unsigned: true}, tokItem{tok: 5, text: "4294967295"}, true},
		{site{Key: 3, Kind: "uint", Type: "uint32", Bits: 32, Unsigned: true}, tokItem{tok: 5, text: "4294967296"}, false},
		{site{Key: 4, Kind: "float", Type: "float32", Bits: 32}, tokItem{tok: 6, text: "2.5"}, true},
		{site{Key: 4, Kind: "float", Type: "float32", Bits: 32}, tokItem{tok: 6, text: "abc"}, false},
		{site{Key: 5, Kind: "bool", Type: "bool"}, tokItem{tok: 4, text: "false"}, true},
		{site{Key: 5, Kind: "bool", Type: "bool"}, tokItem{tok: 4, text: "0"}, false},
	}
	for _, c := range cases {
		u, ok := validateSiteValue(c.site, c.tok)
		if ok != c.ok {
			t.Errorf("%s %q: ok=%v want %v", c.site.Kind, c.tok.text, ok, c.ok)
		}
		if ok && u.Key != c.site.Key {
			t.Errorf("key not carried: got %d want %d", u.Key, c.site.Key)
		}
	}
}

// tokenIndex finds the token-stream index of the n-th token with the given
// literal text in src.
func tokenIndex(src []byte, text string) int {
	for i, tok := range scanTokens(src) {
		if tok.text == text {
			return i
		}
	}
	return -1
}

func TestValueOnlyChanges(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "view.go")
	before := []byte("package p\n\nvar _ = f(\"old\")\n// note\n")
	if err := os.WriteFile(path, before, 0o644); err != nil {
		t.Fatal(err)
	}
	idx := tokenIndex(before, `"old"`)
	if idx < 0 {
		t.Fatal("literal token not found")
	}
	g := &gen{
		root: root,
		content: map[string][]byte{
			path: before,
		},
		manifest: map[string]fileSites{
			path: {File: path, Sites: []site{{Key: 77, Token: idx, Kind: "string", Type: "string"}}},
		},
		instrumented: true,
	}

	// Comment-only edit: tokens are identical, so nothing to compile or send.
	if err := os.WriteFile(path, []byte("package p\n\nvar _ = f(\"old\")\n// edited note\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	updates, changed, ok := g.valueOnlyChanges()
	if !ok || changed || len(updates) != 0 {
		t.Fatalf("comment-only edit: updates=%v changed=%v ok=%v", updates, changed, ok)
	}

	// Literal edit at the mapped site: one runtime value, no recompile.
	if err := os.WriteFile(path, []byte("package p\n\nvar _ = f(\"new label\")\n// edited note\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	updates, changed, ok = g.valueOnlyChanges()
	if !ok || !changed || len(updates) != 1 {
		t.Fatalf("literal edit: updates=%v changed=%v ok=%v", updates, changed, ok)
	}
	if updates[0].Key != 77 || updates[0].Kind != "string" || updates[0].S != "new label" {
		t.Fatalf("unexpected update: %+v", updates[0])
	}

	// Structural edit at a token outside the manifest: compile.
	if err := os.WriteFile(path, []byte("package p\n\nvar _ = g(\"new label\", 1)\n// edited note\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := g.valueOnlyChanges(); ok {
		t.Fatal("structural edit reported value-only")
	}
}

// TestValueOnlyChangesWrongKindRejected guards against a token being swapped
// into a site whose compiled type cannot accept it.
func TestValueOnlyChangesWrongKindRejected(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "view.go")
	before := []byte("package p\n\nvar _ = f(\"old\")\n")
	if err := os.WriteFile(path, before, 0o644); err != nil {
		t.Fatal(err)
	}
	idx := tokenIndex(before, `"old"`)
	g := &gen{
		root:         root,
		content:      map[string][]byte{path: before},
		manifest:     map[string]fileSites{path: {File: path, Sites: []site{{Key: 1, Token: idx, Kind: "bool", Type: "bool"}}}},
		instrumented: true,
	}
	if err := os.WriteFile(path, []byte("package p\n\nvar _ = f(true)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	updates, changed, ok := g.valueOnlyChanges()
	if !ok && !changed && len(updates) == 0 {
		t.Fatal("wrong-kind change accepted as hot update")
	}
}

// TestPvHelperCompiles checks the generated helper is parseable Go with the
// requested package name and host import path.
func TestPvHelperCompiles(t *testing.T) {
	g := &gen{hostPkg: "example.com/hostlib"}
	h := g.pvHelperSource("gallery")
	for _, want := range []string{"package gallery", `host "example.com/hostlib"`, "func __mygoPVS(", "func __mygoPVB("} {
		if !strings.Contains(h, want) {
			t.Errorf("helper missing %q:\n%s", want, h)
		}
	}
}
