package main

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// roundTimes records where one rebuild round spent its time, phase by phase.
//
// The compiler is only part of a save: reading the sources, finding the
// views, type-checking for instrumentation, installing the exe and starting
// the host all sit between "saved" and "visible". Every phase is named, so
// the log can separate compile time from everything else, and an
// optimisation of the non-compile part can be measured instead of guessed.
//
// A dotted name ("准备.vendor") is a sub-phase of its prefix. The prefix's
// total is the sum of its sub-phases plus its own record, if any.
type roundTimes struct {
	mu    sync.Mutex
	order []string // full names in first-seen order
	d     map[string]time.Duration
}

func newRoundTimes() *roundTimes {
	return &roundTimes{d: map[string]time.Duration{}}
}

// add records d under name. A nil receiver (no round in progress, e.g. a
// speculative prebuild clone) is a no-op; a nil-safe receiver keeps every
// call site free of checks.
func (rt *roundTimes) add(name string, d time.Duration) {
	if rt == nil || d <= 0 {
		return
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if _, seen := rt.d[name]; !seen {
		rt.order = append(rt.order, name)
	}
	rt.d[name] += d
}

// phaseGroup is one top-level phase: its own record plus its sub-phases.
type phaseGroup struct {
	name string
	own  time.Duration
	subs []string
}

func (rt *roundTimes) groups() []phaseGroup {
	if rt == nil {
		return nil
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	var out []phaseGroup
	idx := map[string]int{}
	for _, n := range rt.order {
		top, sub, _ := strings.Cut(n, ".")
		i, ok := idx[top]
		if !ok {
			i = len(out)
			idx[top] = i
			out = append(out, phaseGroup{name: top})
		}
		if sub == "" {
			out[i].own = rt.d[n]
		} else {
			out[i].subs = append(out[i].subs, sub)
		}
	}
	return out
}

func (rt *roundTimes) groupTotal(g phaseGroup) time.Duration {
	total := g.own
	for _, s := range g.subs {
		total += rt.d[g.name+"."+s]
	}
	return total
}

// total is the whole timed round: every top-level phase with its sub-phases.
func (rt *roundTimes) total() time.Duration {
	var total time.Duration
	for _, g := range rt.groups() {
		total += rt.groupTotal(g)
	}
	return total
}

// String renders the top-level phases only, compact enough for the one
// rebuild log line.
func (rt *roundTimes) String() string {
	groups := rt.groups()
	parts := make([]string, 0, len(groups))
	for _, g := range groups {
		parts = append(parts, g.name+" "+fmtRoundDur(rt.groupTotal(g)))
	}
	return strings.Join(parts, " · ")
}

// detailString renders every sub-phase, for the verbose round log.
func (rt *roundTimes) detailString() string {
	groups := rt.groups()
	parts := make([]string, 0, len(groups))
	for _, g := range groups {
		s := g.name + " " + fmtRoundDur(rt.groupTotal(g))
		if len(g.subs) > 0 {
			subs := make([]string, 0, len(g.subs))
			for _, sub := range g.subs {
				subs = append(subs, sub+" "+fmtRoundDur(rt.d[g.name+"."+sub]))
			}
			s += "(" + strings.Join(subs, "/") + ")"
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, " · ")
}

func fmtRoundDur(d time.Duration) string {
	switch {
	case d < time.Millisecond:
		return "<1ms"
	case d < time.Second:
		return strconv.Itoa(int(d.Milliseconds())) + "ms"
	case d < 10*time.Second:
		return fmt.Sprintf("%.2fs", d.Seconds())
	default:
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
}

// phase records the time since start under name when a round is being
// timed (the supervisor sets g.timing for the round it is running).
func (g *gen) phase(name string, start time.Time) {
	g.timing.add(name, time.Since(start))
}

// roundLine is the "重建完成" style line: what happened, how long the whole
// round took and where the time went.
func (g *gen) roundLine(what string, start time.Time) string {
	return fmt.Sprintf("%s  %s %v（%s）", g.tag, what, time.Since(start).Round(time.Millisecond), g.timing)
}
