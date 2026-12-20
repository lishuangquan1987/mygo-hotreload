package hostlib

// values.go: runtime values for instrumented design-time literals.
//
// The preview tool rewrites safe literal sites in the previewed packages as
// thin calls into the PV* functions below (through a generated per-package
// wrapper). A missing key returns the literal compiled into the binary. The
// tool can then push a new value table (POST /api/values) and rebuild the view
// tree in place: no compile and no process restart for label, colour, bool or
// numeric edits.
//
// The table is an immutable snapshot read through an atomic pointer, so the
// instrumented code pays one atomic load and a map lookup on the frame path
// and never blocks on the HTTP goroutine.

import "sync/atomic"

// Value is one literal site's current value. Key is the site's dense number
// assigned by the tool; only the field matching Kind is read.
type Value struct {
	Key  uint32  `json:"k"`
	Kind string  `json:"kind"` // string | int | uint | float | bool
	S    string  `json:"s,omitempty"`
	I    int64   `json:"i,omitempty"`
	U    uint64  `json:"u,omitempty"`
	F    float64 `json:"f,omitempty"`
	B    bool    `json:"b,omitempty"`
}

type valueSnapshot struct {
	strs   map[uint32]string
	ints   map[uint32]int64
	uints  map[uint32]uint64
	floats map[uint32]float64
	bools  map[uint32]bool
}

var values atomic.Pointer[valueSnapshot]

// hasValues reports whether any runtime values are active.
func hasValues() bool { return values.Load() != nil }

// applyValues merges vals into a fresh snapshot and publishes it atomically.
// Unknown keys and unknown kinds are ignored; the wrappers fall back to their
// compiled-in default.
func applyValues(vals []Value) {
	old := values.Load()
	next := &valueSnapshot{}
	if old != nil {
		next.strs = cloneMap(old.strs)
		next.ints = cloneMap(old.ints)
		next.uints = cloneMap(old.uints)
		next.floats = cloneMap(old.floats)
		next.bools = cloneMap(old.bools)
	}
	for _, v := range vals {
		switch v.Kind {
		case "string":
			if next.strs == nil {
				next.strs = map[uint32]string{}
			}
			next.strs[v.Key] = v.S
		case "int":
			if next.ints == nil {
				next.ints = map[uint32]int64{}
			}
			next.ints[v.Key] = v.I
		case "uint":
			if next.uints == nil {
				next.uints = map[uint32]uint64{}
			}
			next.uints[v.Key] = v.U
		case "float":
			if next.floats == nil {
				next.floats = map[uint32]float64{}
			}
			next.floats[v.Key] = v.F
		case "bool":
			if next.bools == nil {
				next.bools = map[uint32]bool{}
			}
			next.bools[v.Key] = v.B
		}
	}
	values.Store(next)
}

func cloneMap[K comparable, V any](m map[K]V) map[K]V {
	if m == nil {
		return nil
	}
	out := make(map[K]V, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// PVString returns the runtime value of string site k, or def.
func PVString(k uint32, def string) string {
	if t := values.Load(); t != nil && t.strs != nil {
		if v, ok := t.strs[k]; ok {
			return v
		}
	}
	return def
}

// PVInt returns the runtime value of integer site k, or def.
func PVInt(k uint32, def int64) int64 {
	if t := values.Load(); t != nil && t.ints != nil {
		if v, ok := t.ints[k]; ok {
			return v
		}
	}
	return def
}

// PVUint returns the runtime value of unsigned integer site k, or def.
func PVUint(k uint32, def uint64) uint64 {
	if t := values.Load(); t != nil && t.uints != nil {
		if v, ok := t.uints[k]; ok {
			return v
		}
	}
	return def
}

// PVFloat returns the runtime value of float site k, or def.
func PVFloat(k uint32, def float64) float64 {
	if t := values.Load(); t != nil && t.floats != nil {
		if v, ok := t.floats[k]; ok {
			return v
		}
	}
	return def
}

// PVBool returns the runtime value of bool site k, or def.
func PVBool(k uint32, def bool) bool {
	if t := values.Load(); t != nil && t.bools != nil {
		if v, ok := t.bools[k]; ok {
			return v
		}
	}
	return def
}
