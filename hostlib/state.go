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
func restoreState(o Options) {
	if o.StateFile == "" {
		return
	}
	loader, ok := o.App.(StateLoader)
	if !ok {
		return
	}
	b, err := os.ReadFile(o.StateFile)
	if err != nil {
		return
	}
	os.Remove(o.StateFile)
	if err := loader.LoadState(b); err != nil {
		log.Printf("state restore: %v", err)
	}
}
