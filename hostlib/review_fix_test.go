package hostlib

import (
	"strings"
	"testing"
)

func TestFrameEventsReachEverySubscriber(t *testing.T) {
	hp := &host{}
	a, unsubA := hp.subscribeFrames()
	defer unsubA()
	b, unsubB := hp.subscribeFrames()
	defer unsubB()
	hp.notifyFrame()
	for i, ch := range []chan struct{}{a, b} {
		select {
		case <-ch:
		default:
			t.Fatalf("subscriber %d was not woken", i)
		}
	}
}

func TestPageHasLiveInputAndChangeRoutes(t *testing.T) {
	page := pageHTML("")
	for _, want := range []string{"reloadOrType", "heldKeys"} {
		if !strings.Contains(page, want) {
			t.Fatalf("page is missing %q", want)
		}
	}
}
