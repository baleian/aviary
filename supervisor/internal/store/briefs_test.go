package store

import (
	"encoding/json"
	"strings"
	"testing"
)

// However an event is made up, its brief is small and takes little to make.
func TestBriefLimits(t *testing.T) {
	image := `{"type":"image","mimeType":"image/png","data":"AAAA"},`
	list := func(block string, count int) string { return strings.TrimSuffix(strings.Repeat(block, count), ",") }
	large := strings.Repeat("<", 1<<20)
	for _, test := range []struct {
		name, data string
		// The brief, or nothing if none is stored.
		want string
	}{
		{"many images", `{"id":"1","content":[` + list(image, 200_000) + `]}`, `{"id":"1"}`},
		{"many texts", `{"id":"1","content":[` + list(`{"type":"text","text":""},`, 200_000) + `,` + list(image, 1) + `]}`, `{"id":"1"}`},
		{"an image with a long name", `{"id":"1","content":[{"type":"image","data":"AAAA","uri":"` + large + `"}]}`, `{"id":"1"}`},
		{"text that HTML would escape", `{"id":"1","title":"` + large[:9000] + `","output":"` + large + `"}`, `{"id":"1","title":"` + large[:9000] + `"}`},
		{"a long field that lists show", `{"id":"1","title":"` + large + `","output":"` + large + `"}`, ""},
	} {
		var kept []byte
		allocated := testing.AllocsPerRun(1, func() { kept = briefOf("tool.update", json.RawMessage(test.data)) })
		if test.want == "" {
			if kept != nil {
				t.Errorf("%s: stores %d bytes beside the event", test.name, len(kept))
			}
			continue
		}
		var got brief
		if err := json.Unmarshal(kept, &got); err != nil || string(got.Data) != test.want || len(got.Omitted) != 1 {
			t.Errorf("%s: the brief is %.200s, want %.200s: %v", test.name, kept, test.want, err)
		}
		if len(kept) > len(test.want)+100 || allocated > 50_000 {
			t.Errorf("%s: the brief is %d bytes after %v allocations", test.name, len(kept), allocated)
		}
	}
}
