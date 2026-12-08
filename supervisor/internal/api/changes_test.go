package api

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A stream opens once the store listens for changes. When the store listens
// again, it may have missed changes meanwhile, and every watch ends.
func TestStreamsOpenOnceTheStoreListens(t *testing.T) {
	t.Parallel()
	w := newWatching()
	early, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := w.untilListening(early); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("untilListening before the store listens: %v, want the deadline", err)
	}
	w.listening()
	if err := w.untilListening(context.Background()); err != nil {
		t.Errorf("untilListening once the store listens: %v", err)
	}
	if _, lost := w.take(); lost {
		t.Error("the store's first listening lost changes")
	}
	w.listening()
	if _, lost := w.take(); !lost {
		t.Error("the store's listening again lost no changes")
	}
}
