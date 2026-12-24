package store

import (
	"encoding/json"
	"math/rand/v2"
	"strings"
	"testing"
)

// A picture that a call returned and shows is stored once, in each way that
// harnesses give it, and what is read is what came, byte for byte. A release
// that does not know of folds reads the content whole.
func TestFolds(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	text := func(length int) string {
		const letters = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
		s := make([]byte, length)
		for i := range s {
			s[i] = letters[random.IntN(len(letters))]
		}
		return string(s)
	}
	one, other := text(40_000), text(50_000)
	image := func(data string) string { return `{"type":"image","mimeType":"image/png","data":"` + data + `"}` }
	numbers := strings.Repeat("12.5,", 4000) + "0"
	for _, test := range []struct {
		name, output, content string
		// How many bytes are not stored.
		saved int
	}{
		{"Claude Code", `[{"type":"image","source":{"type":"base64","data":"` + one + `"}}]`, `[` + image(one) + `]`, len(one)},
		{"Codex", `{"status":"completed","result":"` + one + `"}`, `[` + image(one) + `]`, len(one)},
		{"OpenCode", `{"output":"","attachments":[{"mime":"image/png","url":"data:image/png;base64,` + one + `"}]}`, `[` + image(one) + `]`, len(one)},
		{"two pictures", `["` + one + `","` + other + `"]`, `[` + image(one) + "," + image(other) + `]`, len(one) + len(other)},
		{"two in another order", `["` + one + `", "` + other + `"]`, ` [` + image(other) + "," + image(one) + `] `, len(one) + len(other)},
		{"two that differ", `"` + other + `"`, `[` + image(one) + `]`, 0},
		{"small pictures", `"` + one[:8000] + `"`, `[` + image(one[:8000]) + "," + image(other) + `]`, 0},
		{"a text", `"` + one + `\n"`, `[{"type":"text","text":"` + one + `\n"}]`, len(one) + 2},
		{"the end of a text", `"é\"` + one + `"`, `[{"type":"text","text":"\u0000\"` + one + `"}]`, len(one)},
		{"a part of a text", `"é\"` + one + `\"."`, `[{"type":"text","text":"\"` + one + `\" <"}]`, 0},
		{"numbers", `[` + numbers + `,"x"]`, `[` + numbers + `,"x"]`, 0},
		{"numbers after a name", `{"x":[` + numbers + `],"y":0}`, `[{"x":[` + numbers + `],"y":0}]`, 0},
		{"no content", `"` + one + `"`, `null`, 0},
	} {
		for _, data := range []string{
			`{"id":"1","output":` + test.output + `,"content":` + test.content + `}`,
			`{"content":` + test.content + ` , "id":"1","output":` + test.output + `}`,
		} {
			body := `{"session_id":"s","work":{"start":1}, "data":` + data + `}`
			kept, folds := folded([]byte(body))
			if saved := len(body) - len(kept); saved != test.saved {
				t.Errorf("%s: %d bytes are not stored, want %d", test.name, saved, test.saved)
			}
			var before struct {
				Data struct{ Content json.RawMessage }
			}
			if err := json.Unmarshal(kept, &before); err != nil || string(before.Data.Content) != strings.TrimSpace(test.content) {
				t.Errorf("%s: without the folds, the content is %.100s: %v", test.name, before.Data.Content, err)
			}
			if read := unfolded(kept, folds); string(read) != body {
				t.Errorf("%s: read %d bytes of %d", test.name, len(read), len(body))
			}
		}
	}
	kinds := []string{one, other, text(9000), text(100), "data:x;base64," + one, "data:" + one, "", `\\`, `\"` + one, " " + one}
	for range 300 {
		list := func() string {
			var all []string
			for range random.IntN(8) {
				all = append(all, `"`+kinds[random.IntN(len(kinds))]+`"`)
			}
			return "[" + strings.Join(all, ",") + "]"
		}
		body := `{"data":{"output":` + list() + `,"content":` + list() + `}}`
		kept, folds := folded([]byte(body))
		if !json.Valid(kept) || string(unfolded(kept, folds)) != body {
			t.Fatalf("a body of %d bytes is not read as it came after %d folds", len(body), len(folds))
		}
	}
}

// However an event is made up, looking for what it has twice takes little.
func TestFoldLimits(t *testing.T) {
	same := `"` + strings.Repeat("A", 10_000) + `"`
	short := strings.Repeat(`{"type":"image","data":"AAAA"},`, 200_000) + "0"
	alike := strings.Repeat("A", 4<<20)
	for name, test := range map[string]struct {
		output, content string
		folds           int
	}{
		"a string many times": {strings.Repeat(same+",", 1000) + same, same, 1001},
		"many short strings":  {short, short, 0},
		"two nearly alike":    {`"` + alike + `"`, `"` + alike[1:] + `B"`, 0},
	} {
		body := []byte(`{"data":{"output":[` + test.output + `],"content":[` + test.content + `]}}`)
		var kept []byte
		var folds []fold
		allocated := testing.AllocsPerRun(1, func() { kept, folds = folded(body) })
		if len(folds) != test.folds || allocated > 100 {
			t.Errorf("%s: %d folds after %v allocations", name, len(folds), allocated)
		}
		if read := unfolded(kept, folds); string(read) != string(body) {
			t.Errorf("%s: read %d bytes of %d", name, len(read), len(body))
		}
	}
}
