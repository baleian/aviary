package app

import (
	"strconv"
	"strings"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"aviary/supervisor/internal/driver"
)

// The pieces of a tool's output that the updates of its call tell make the
// call's output, also a piece that the runner moved out of its event. A turn
// has the output whole, and a list of turns has its preview.
func TestAToolsOutputInPieces(t *testing.T) {
	t.Parallel()
	s := install(t, func(config *driver.Config) { config.PreviewBytes = 16 }).supervisor()
	remote := s.remote(s.agent(), a2a.TransportProtocolHTTPJSON, activity)
	sent := tell(t, remote, saying("", "run it"))
	given := s.service.TurnWith(t, string(sent.ID))
	long := strings.Repeat("0123456789", 20)
	given.Keep("1", long)
	given.Tell("started", started)
	given.Tell("tool.call", map[string]any{"id": "t1", "title": "make", "kind": "execute", "status": "in_progress"})
	for _, piece := range []any{"line 1\n", moved("1", long, 40), "\nline 3\n"} {
		given.Tell("tool.update", map[string]any{"id": "t1", "output_delta": piece})
	}

	whole := "line 1\n" + long + "\nline 3\n"
	head := whole[:16] + "... [" + strconv.Itoa(len(whole)-16) + " more bytes cut]"
	turns := "/v1/sessions/" + sent.ContextID + "/turns"
	eventually(t, "the running turn has the output", func() bool {
		listed, one := outputsOf(t, s, turns, string(sent.ID))
		return listed == head && one == whole
	})
	given.Tell("tool.update", map[string]any{"id": "t1", "status": "completed"})
	given.Tell("finished", finished)
	eventually(t, "the turn is recorded", func() bool { return s.recorded(sent.ID) })
	if listed, one := outputsOf(t, s, turns, string(sent.ID)); listed != head || one != whole {
		t.Errorf("the ended turn's output is %v in the list and %v alone; want %q and the output whole", listed, one, head)
	}
	record, _ := task(t, remote, sent.ID).Metadata[activity].(map[string]any)
	if calls, _ := record["items"].([]any); len(calls) == 0 || calls[0].(map[string]any)["output"] != whole {
		t.Errorf("the task's items = %v, want the output whole", record["items"])
	}
}
