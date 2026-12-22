package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// walkPages clicks through the labels given in -pages and saves one PNG per
// page. It is how "does every page of the gallery render?" gets answered
// without a human clicking 100 sidebar entries: the host finds each label in
// the rendered tree, clicks it, and the resulting frame lands on disk.
func walkPages(cfg *config) error {
	if cfg.pages == "" {
		return fmt.Errorf("-shots needs -pages")
	}
	if err := os.MkdirAll(cfg.shots, 0o755); err != nil {
		return err
	}
	pages := splitList(cfg.pages)
	base := strings.TrimSuffix(cfg.baseURL(), "/")
	fmt.Printf("  walking %d pages into %s\n", len(pages), cfg.shots)

	var missing []string
	prev := ""
	for i, page := range pages {
		body, _ := json.Marshal(map[string]string{"text": page})
		resp, err := httpClient.Post(base+"/api/click", "application/json", strings.NewReader(string(body)))
		if err != nil {
			return err
		}
		var hit struct {
			OK bool `json:"ok"`
		}
		err = json.NewDecoder(resp.Body).Decode(&hit)
		resp.Body.Close()
		if err != nil || !hit.OK {
			missing = append(missing, page)
			fmt.Printf("    %-28s label not found\n", page)
			continue
		}
		// Let the page settle: the click schedules a frame, and some pages
		// lazily build their demo cards on the first paint.
		time.Sleep(150 * time.Millisecond)

		frame, err := httpClient.Get(base + "/frame.png")
		if err != nil {
			return err
		}
		data, err := io.ReadAll(frame.Body)
		frame.Body.Close()
		if err != nil {
			return err
		}
		name := fmt.Sprintf("%03d-%s.png", i+1, slug(page))
		if err := os.WriteFile(filepath.Join(cfg.shots, name), data, 0o644); err != nil {
			return err
		}
		// A page that did not change is a navigation failure even though the
		// click landed: compare against the previous frame.
		same := prev != "" && string(data) == prev
		prev = string(data)
		status := "ok"
		if same {
			status = "unchanged"
		}
		fmt.Printf("    %-28s %7d B  %-9s %s\n", page, len(data), status, name)
	}
	if len(missing) > 0 {
		return fmt.Errorf("%d page labels not found in the UI: %s", len(missing), strings.Join(missing, ", "))
	}
	fmt.Printf("  walked %d pages\n", len(pages))
	return nil
}

// splitList splits "a, b ,c" into non-empty trimmed items.
func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// slug makes a page name safe for a filename.
func slug(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '.' || r == '-' || r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}
