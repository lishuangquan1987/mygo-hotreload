package main

// One SSE stream carries every result: build state, errors, swap timings,
// theme rebuilds. The old page polled /api/stats once a second and reloaded
// itself to discover anything had changed — that is the polling model gopls
// replaced with push, and it is why a failed build used to look like a freeze.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

func (s *server) setState(st, errText string) {
	s.mu.Lock()
	s.state = st
	s.errText = errText
	s.mu.Unlock()
	s.broadcast(s.snapshot())
}

func (s *server) snapshot() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return map[string]any{
		"t":       "state",
		"state":   s.state,
		"err":     s.errText,
		"gen":     s.gen,
		"applied": s.applied,
		"buildMs": ms(s.buildMs),
		"swapMs":  ms(s.swapMs),
		"themeMs": ms(s.themeMs),
		"auto":    s.auto,
		"title":   s.cfg.view,
		"view":    s.curView,
		"views":   s.views,
	}
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

func (s *server) broadcast(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	s.mu.Lock()
	subs := make([]chan []byte, 0, len(s.subs))
	for c := range s.subs {
		subs = append(subs, c)
	}
	s.mu.Unlock()
	for _, c := range subs {
		select {
		case c <- b:
		default: // a client that cannot keep up misses an event, not a frame
		}
	}
}

func (s *server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch := make(chan []byte, 32)
	s.mu.Lock()
	s.subs[ch] = struct{}{}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.subs, ch)
		s.mu.Unlock()
	}()

	write := func(b []byte) bool {
		if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	hello, _ := json.Marshal(s.snapshot())
	if !write(hello) {
		return
	}

	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	for {
		select {
		case b := <-ch:
			if !write(b) {
				return
			}
		case <-ping.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case <-r.Context().Done():
			return
		}
	}
}
