package hostlib

// session.go: navigation memory across a recompile.
//
// A recompile restarts the process, and a view that is assembled from
// package-level state starts at the app's home page — the designer is looking
// at one view, and after every save they would have to click back to it.
// Apps can opt out of that loss by implementing SaveState/LoadState, but most
// do not, and most of the loss is just "which page am I on".
//
// So the host keeps a log of the labels it navigated by. /api/click?text=X is
// the coordinate-free navigation channel (the page walker, tests and the
// browser's own sidebar clicks land there); every successful click appends to
// the log, capped at a small number of recent entries. After a rebuild the
// tool fetches the log and hands it to the new host, which replays it once at
// startup: same labels, same order, skipping the ones that no longer exist.
//
// The replay is best effort by design: a label that vanished because the
// designer renamed it is skipped, and if a replay click changes nothing the
// rest still apply. Wrong replays are cheaper than always starting at home.

import (
	"encoding/json"
	"log"
	"os"
)

// navLogCap bounds how many navigation steps are remembered. Gallery-scale
// sidebars need two or three; the cap keeps a pathological click loop from
// growing the log without bound.
const navLogCap = 24

// pushNavLog writes the log to the state file's neighbour, where the tool
// picks it up after it has stopped this host. The tool, not the host, replays
// it: the new host starts, the tool clicks through its HTTP API, and the log
// file is consumed exactly once — the same ownership rule as the state file.
//
// The file also carries the name of the view the designer switched to via
// /api/view (editor cursor navigation): replaying it by *name* is exact,
// while the label log is the best-effort path for views the app shows through
// its own navigation.
type navState struct {
	Labels []string `json:"labels"`
	View   string   `json:"view"`
}

func pushNavLog(path string, st navState) {
	if path == "" || (len(st.Labels) == 0 && st.View == "") {
		return
	}
	if len(st.Labels) > navLogCap {
		st.Labels = st.Labels[len(st.Labels)-navLogCap:]
	}
	b, err := json.Marshal(st)
	if err != nil {
		return
	}
	tmp := path + ".navtmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return
	}
	_ = os.Rename(tmp, path)
}

// popNavLog reads and removes a log the previous host left. Missing or empty
// is the normal first-run case.
func popNavLog(path string) navState {
	if path == "" {
		return navState{}
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return navState{}
	}
	os.Remove(path)
	var st navState
	if json.Unmarshal(b, &st) != nil {
		return navState{}
	}
	if len(st.Labels) > 0 {
		log.Printf("replaying %d navigation step(s) from the previous preview", len(st.Labels))
	}
	if st.View != "" {
		log.Printf("returning to view %q from the previous preview", st.View)
	}
	return st
}

// replayNav walks the new host back to where the old one was: click each
// remembered label in order, skipping the ones that are no longer on screen
// (renamed, filtered, or on a page the earlier steps no longer reach).
// The lock must be held by the caller.
func (hp *host) replayNav(labels []string) int {
	if len(labels) == 0 {
		return 0
	}
	applied := 0
	for _, label := range labels {
		// Replay clicks try the driver first: the label is usually reachable
		// right now, and going around clickText keeps the replay from being
		// re-recorded into the log the next rebuild will fetch.
		if err := hp.tt.ClickLabel(label); err == nil {
			applied++
			continue
		}
		if _, _, ok := hp.clickText(label); !ok {
			continue // renamed or unreachable: skip, keep the rest
		}
		applied++
	}
	hp.resetFrame()
	return applied
}

// restoreNamedView switches back to the view the designer was on when the
// previous host stopped (editor cursor navigation, /api/view). Failure is
// logged, never fatal: the home page is still a working preview.
func (hp *host) restoreNamedView(name string) {
	hp.mu.Lock()
	v, ok := hp.views[name]
	if !ok {
		hp.mu.Unlock()
		log.Printf("view %q is no longer registered; starting from the home page", name)
		return
	}
	d, errMsg := hp.switchView(v)
	if errMsg != "" {
		hp.mu.Unlock()
		log.Printf("could not return to view %q: %s", name, errMsg)
		return
	}
	hp.viewName = name
	hp.mu.Unlock()
	log.Printf("back on view %q (%.0fms)", name, float64(d.Microseconds())/1000)
}
