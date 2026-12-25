package metrics

import (
	"io"
	"net/http/httptest"
	"strings"
	"testing"
)

// Every reason has a series before the first crash, so that the first counts.
func TestCrashedSandboxesByReason(t *testing.T) {
	m := New(nil)
	told := func() string {
		answer := httptest.NewRecorder()
		m.Handler().ServeHTTP(answer, httptest.NewRequest("GET", "/metrics", nil))
		body, _ := io.ReadAll(answer.Body)
		return string(body)
	}
	for _, want := range []string{"0", "1"} {
		for _, reason := range []string{"out_of_memory", "other"} {
			if line := `aviary_sandboxes_crashed_total{reason="` + reason + `"} ` + want + "\n"; !strings.Contains(told(), line) {
				t.Errorf("no %s", line)
			}
		}
		m.Crashed(true)
		m.Crashed(false)
	}
}
