package hostlib

import (
	"log"
	"os"
)

// StateSaver lets a view owner's state survive a recompile, which otherwise
// restarts the process. Both methods are optional: a plain view just loses its
// state as before. The format is the app's own (JSON, gob, …) — the host only
// moves bytes.
//
//	func (a *App) SaveState() ([]byte, error) { return json.Marshal(a) }
//	func (a *App) LoadState(b []byte) error   { return json.Unmarshal(b, a) }
type StateSaver interface {
	SaveState() ([]byte, error)
}

// StateLoader is the other half of StateSaver.
type StateLoader interface {
	LoadState([]byte) error
}

// restoreState hands the last dump to the app, then removes it: a state file
// belongs to the rebuild that follows it, not to the next cold start.
func restoreState(o Options) bool {
	if o.StateFile == "" {
		return false
	}
	loader, ok := o.App.(StateLoader)
	if !ok {
		// Without a loader the dump can never be consumed. Remove a stale
		// file so a later build that adds LoadState cannot resurrect a
		// snapshot from an unrelated old run.
		_ = os.Remove(o.StateFile)
		return false
	}
	b, err := os.ReadFile(o.StateFile)
	if err != nil {
		_ = os.Remove(o.StateFile)
		return false
	}
	os.Remove(o.StateFile)
	if err := loader.LoadState(b); err != nil {
		log.Printf("state restore: %v", err)
	}
	// The file was ours and consumed: even if LoadState reported an error,
	// replaying navigation clicks on top could apply a stateful action twice.
	return true
}
