package metrics

import (
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func told(m *Metrics) string {
	answer := httptest.NewRecorder()
	m.Handler().ServeHTTP(answer, httptest.NewRequest("GET", "/metrics", nil))
	body, _ := io.ReadAll(answer.Body)
	return string(body)
}

// Every reason has a series before the first crash, so that the first counts.
func TestCrashedSandboxesByReason(t *testing.T) {
	m := New(nil)
	for _, want := range []string{"0", "1"} {
		for _, reason := range []string{"out_of_memory", "other"} {
			if line := `aviary_sandboxes_crashed_total{reason="` + reason + `"} ` + want + "\n"; !strings.Contains(told(m), line) {
				t.Errorf("no %s", line)
			}
		}
		m.Crashed(true)
		m.Crashed(false)
	}
}

func TestDatabaseWait(t *testing.T) {
	m := New(nil)
	waited := time.Duration(0)
	m.DatabaseWait(func() time.Duration { return waited })
	for _, want := range []string{"0", "1.5"} {
		if !strings.Contains(told(m), "\naviary_database_wait_seconds_total "+want+"\n") {
			t.Errorf("does not tell of %s seconds", want)
		}
		waited = 1500 * time.Millisecond
	}
}
