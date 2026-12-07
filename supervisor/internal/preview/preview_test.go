package preview_test

import (
	"encoding/json"
	"testing"

	"aviary/supervisor/internal/preview"
)

func TestCut(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		value   string
		longest int
		want    string
		cut     bool
	}{
		{`{"text":"0123456789"}`, 4, `{"text":"0123... [6 more bytes cut]"}`, true},
		{`{"text":"0123"}`, 4, `{"text":"0123"}`, false},
		{`{"text":"0123456789"}`, 0, `{"text":"0123456789"}`, false},
		// At a character's boundary.
		{`{"text":"가나다"}`, 4, `{"text":"가... [6 more bytes cut]"}`, true},
		// Only what was said and done is cut, at any depth below its field:
		// types, IDs, statuses and the bytes of files stay whole.
		{`{"type":"tool_call","id":"0123456789","status":"completed","input":{"command":"0123456789"},` +
			`"output":["0123456789"],"content":[{"type":"text","text":"0123456789"}],"meta":{"x":{"y":"0123456789"}}}`, 4,
			`{"type":"tool_call","id":"0123456789","status":"completed","input":{"command":"0123... [6 more bytes cut]"},` +
				`"output":["0123... [6 more bytes cut]"],"content":[{"type":"text","text":"0123... [6 more bytes cut]"}],` +
				`"meta":{"x":{"y":"0123... [6 more bytes cut]"}}}`, true},
		{`{"role":"ROLE_USER","messageId":"0123456789","parts":[{"text":"0123456789"},{"raw":"MDEyMzQ1Njc4OQ==","mediaType":"image/png"},` +
			`{"data":{"note":"0123456789"}}]}`, 4,
			`{"role":"ROLE_USER","messageId":"0123456789","parts":[{"text":"0123... [6 more bytes cut]"},{"raw":"MDEyMzQ1Njc4OQ==","mediaType":"image/png"},` +
				`{"data":{"note":"0123... [6 more bytes cut]"}}]}`, true},
		// Everything else stays as it was, in the same order.
		{`{"b":{"text":"0123456789"},"a":[1.50,12345678901234567890,true,null,{"c":"<x>"}]}`, 4,
			`{"b":{"text":"0123... [6 more bytes cut]"},"a":[1.50,12345678901234567890,true,null,{"c":"<x>"}]}`, true},
		{`"0123456789"`, 4, `"0123456789"`, false},
		{`[]`, 4, `[]`, false},
		{`{}`, 4, `{}`, false},
		// Escaped characters count as the bytes that they stand for.
		{`{"text":"a\nbéc"}`, 3, `{"text":"a\nb... [3 more bytes cut]"}`, true},
		// A text that ends as a cut one does is a text like any other.
		{`{"text":"0123456789... [90 more bytes cut]"}`, 4, `{"text":"0123... [29 more bytes cut]"}`, true},
	} {
		got, cut, err := preview.Cut(json.RawMessage(test.value), test.longest)
		if err != nil || string(got) != test.want || cut != test.cut {
			t.Errorf("Cut(%s, %d) = %s, %v, %v; want %s, %v", test.value, test.longest, got, cut, err, test.want, test.cut)
		}
	}
	if _, _, err := preview.Cut(json.RawMessage(`{"a":`), 4); err == nil {
		t.Error("Cut of an invalid value did not fail")
	}
}
