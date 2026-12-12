package hostlib

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Entry is one running preview as the shared registry publishes it: enough for
// any other preview's page to list it, show it, and switch to it.
type Entry struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Project string `json:"project"`
	Path    string `json:"path"`
	URL     string `json:"url"`
	PID     int    `json:"pid"`
	Started string `json:"started,omitempty"`
	// Current marks the preview answering this request.
	Current bool `json:"current,omitempty"`
}

// registryWrite publishes this preview. Every running preview writes one file
// keyed by its project path, so a second run of the same project replaces the
// stale entry instead of piling up.
func registryWrite(dir string, e Entry) string {
	if dir == "" {
		return ""
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ""
	}
	e.ID = entryID(e.Path)
	b, err := json.MarshalIndent(e, "", "  ")
	if err != nil {
		return ""
	}
	path := filepath.Join(dir, e.ID+".json")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return ""
	}
	if err := os.Rename(tmp, path); err == nil {
		return path
	}
	// Another process may hold the target for a moment; overwrite in place.
	if os.WriteFile(path, b, 0o644) == nil {
		return path
	}
	return ""
}

// entryID keys a registry entry by its project path.
func entryID(path string) string {
	sum := sha1.Sum([]byte(strings.ToLower(filepath.Clean(path))))
	return hex.EncodeToString(sum[:8])
}

// registryList reads the registry and keeps the entries that still answer.
// Dead entries (a killed preview) are dropped so the switcher never offers a
// link to nothing.
func registryList(dir string, self int) []Entry {
	if dir == "" {
		return nil
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var entries []Entry
	for _, f := range files {
		if f.IsDir() || !strings.HasSuffix(f.Name(), ".json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, f.Name()))
		if err != nil {
			continue
		}
		var e Entry
		if json.Unmarshal(b, &e) != nil || e.URL == "" {
			continue
		}
		e.Current = e.PID == self
		entries = append(entries, e)
	}
	// Probe in parallel: a dead preview must not stall the list.
	var wg sync.WaitGroup
	alive := make([]bool, len(entries))
	client := &http.Client{Timeout: 300 * time.Millisecond}
	for i, e := range entries {
		wg.Add(1)
		go func(i int, url string) {
			defer wg.Done()
			if e.Current {
				alive[i] = true
				return
			}
			resp, err := client.Get(strings.TrimSuffix(url, "/") + "/api/ping")
			if err != nil {
				return
			}
			resp.Body.Close()
			alive[i] = resp.StatusCode == http.StatusOK
		}(i, e.URL)
	}
	wg.Wait()

	out := entries[:0]
	for i, e := range entries {
		if alive[i] || e.Current {
			out = append(out, e)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Current != out[j].Current {
			return !out[i].Current
		}
		return out[i].Project < out[j].Project
	})
	return out
}
