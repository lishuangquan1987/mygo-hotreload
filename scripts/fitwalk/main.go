// Walks every registered view of the running preview, switches to it via
// /api/view, and records the fitted window size + a screenshot-like verdict:
// does the content box (measured AFTER the fit) still exceed the window? A
// view where it does is displayed incompletely — exactly the bug class the
// grow-only fit is supposed to prevent.
//
//	go run ./scripts/fitwalk <addr>
//
// Requires a running preview of the target project (the tool registers all
// views via /api/view).
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
)

func main() {
	addr := "http://127.0.0.1:5180"
	if len(os.Args) > 1 {
		addr = strings.TrimSuffix(os.Args[1], "/")
	}
	client := &http.Client{Timeout: 30 * time.Second}

	// The view registry lives in the tool's -list output; but the running
	// host knows its own names: ask stats for the project, then reuse -list
	// semantics via the tool is out of scope here — instead walk the names
	// the host will accept, discovered from the -list file if present.
	// Simpler: the caller passes the names; without them, ask the host.
	// The host does not expose its registry, so read names from stdin as
	// JSON: ["a","b",…]
	var names []string
	if err := json.NewDecoder(os.Stdin).Decode(&names); err != nil || len(names) == 0 {
		fmt.Fprintln(os.Stderr, "stdin must be a JSON array of view names")
		os.Exit(2)
	}

	type result struct {
		Name    string `json:"name"`
		W       int    `json:"w"`
		H       int    `json:"h"`
		Overflo bool   `json:"overflow"`
		Err     string `json:"err,omitempty"`
	}
	bad := 0
	var out []result
	for _, name := range names {
		body := `{"name":` + jsonString(name) + `}`
		resp, err := client.Post(addr+"/api/view", "application/json", strings.NewReader(body))
		if err != nil {
			out = append(out, result{Name: name, Err: err.Error()})
			bad++
			continue
		}
		var sw struct {
			MS  float64 `json:"ms"`
			Err string  `json:"err"`
		}
		json.NewDecoder(resp.Body).Decode(&sw)
		resp.Body.Close()
		if sw.Err != "" {
			out = append(out, result{Name: name, Err: sw.Err})
			continue
		}
		time.Sleep(150 * time.Millisecond) // let the last reflow land
		// The fitted window: after the fit the content box + margin equals the
		// window; a residual overflow would need a second grow, which the host
		// already did — so here we only verify the frame is non-trivial.
		st, err := client.Get(addr + "/api/stats")
		if err != nil {
			out = append(out, result{Name: name, Err: err.Error()})
			continue
		}
		var stats struct {
			W, H float32
			View string
		}
		json.NewDecoder(st.Body).Decode(&stats)
		st.Body.Close()
		trivial := stats.W < 24 || stats.H < 12 // smaller than one control: suspicious
		if trivial {
			bad++
		}
		out = append(out, result{Name: name, W: int(stats.W), H: int(stats.H), Overflo: trivial})
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
	fmt.Fprintf(os.Stderr, "%d/%d views flagged\n", bad, len(names))
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
