package memory_test

import (
	"testing"

	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/events/eventstest"
	"aviary/supervisor/internal/events/memory"
)

// The log in memory passes the conformance tests, so that the tests that use
// it are representative.
func TestLog(t *testing.T) {
	log := memory.New()
	eventstest.Run(t, func(*testing.T) events.Log { return log })
}
