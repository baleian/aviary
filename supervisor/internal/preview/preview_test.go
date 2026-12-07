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

// A string that the runner moved out of a tool event is its head cut, or
// whole as fetch returns it, or its head if fetch does not find it.
func TestMovedStrings(t *testing.T) {
	t.Parallel()
	value := json.RawMessage(`{"type":"tool_call","output":{"stdout":{"aviary_value":"7","size":20,"head":"0123456789"},"code":0}}`)
	if references, err := preview.References(value); err != nil || len(references) != 1 || references[0] != "7" {
		t.Errorf("References = %v, %v", references, err)
	}
	if flat, err := preview.Flatten(value); err != nil ||
		string(flat) != `{"type":"tool_call","output":{"stdout":"0123456789... [10 more bytes cut]","code":0}}` {
		t.Errorf("Flatten = %s, %v", flat, err)
	}
	// Cut makes it its head, cut too if the head is longer, and counts the
	// bytes of the whole string.
	for longest, want := range map[int]string{
		4:  `{"type":"tool_call","output":{"stdout":"0123... [16 more bytes cut]","code":0}}`,
		10: `{"type":"tool_call","output":{"stdout":"0123456789... [10 more bytes cut]","code":0}}`,
		64: `{"type":"tool_call","output":{"stdout":"0123456789... [10 more bytes cut]","code":0}}`,
	} {
		if cut, didCut, err := preview.Cut(value, longest); err != nil || !didCut || string(cut) != want {
			t.Errorf("Cut(%d) = %s, %v, %v; want %s", longest, cut, didCut, err, want)
		}
	}
	whole := "01234567890123456789"
	fetch := func(found bool) func(string) (string, bool, error) {
		return func(reference string) (string, bool, error) {
			if reference != "7" {
				t.Errorf("fetch of %q", reference)
			}
			return whole, found, nil
		}
	}
	if resolved, err := preview.Resolve(value, fetch(true)); err != nil ||
		string(resolved) != `{"type":"tool_call","output":{"stdout":"01234567890123456789","code":0}}` {
		t.Errorf("Resolve = %s, %v; want the string whole", resolved, err)
	}
	if resolved, err := preview.Resolve(value, fetch(false)); err != nil ||
		string(resolved) != `{"type":"tool_call","output":{"stdout":"0123456789... [10 more bytes cut]","code":0}}` {
		t.Errorf("Resolve of a lost string = %s, %v; want its head", resolved, err)
	}
	// An object that a runner does not make stays as it is.
	for _, made := range []string{
		`{"output":{"aviary_value":"../1","size":20,"head":"0123456789"}}`,
		`{"output":{"aviary_value":"01","size":20,"head":"0123456789"}}`,
		`{"output":{"aviary_value":"1","size":2,"head":"0123456789"}}`,
	} {
		if references, err := preview.References(json.RawMessage(made)); err != nil || len(references) != 0 {
			t.Errorf("References(%s) = %v, %v; want none", made, references, err)
		}
		if flat, err := preview.Flatten(json.RawMessage(made)); err != nil || string(flat) != made {
			t.Errorf("Flatten(%s) = %s, %v; want it as it is", made, flat, err)
		}
	}
}

// A string joined from pieces is the string if no piece was moved, and the
// moved string if it is the only piece. Otherwise Resolve makes it whole,
// and Cut and Flatten make it its start, up to the end of the head of its
// first moved piece.
func TestJoinedStrings(t *testing.T) {
	t.Parallel()
	join := func(pieces ...string) json.RawMessage {
		t.Helper()
		var joined preview.Joined
		for _, piece := range pieces {
			if err := joined.Add(json.RawMessage(piece)); err != nil {
				t.Fatalf("Add(%s): %v", piece, err)
			}
		}
		return joined.Value()
	}
	moved := `{"aviary_value":"3","size":20,"head":"0123456789"}`
	for _, test := range []struct {
		pieces []string
		want   string
	}{
		{nil, ``},
		{[]string{`""`}, `""`},
		{[]string{`"a<"`, `"b"`, `"c"`}, `"a<bc"`},
		{[]string{moved}, moved},
		{[]string{`"ab"`, moved, `"c"`, `"d"`}, `{"aviary_joined":["ab",` + moved + `,"cd"]}`},
		{[]string{moved, moved}, `{"aviary_joined":[` + moved + `,` + moved + `]}`},
	} {
		if got := join(test.pieces...); string(got) != test.want {
			t.Errorf("the value of %q = %s, want %s", test.pieces, got, test.want)
		}
	}
	var joined preview.Joined
	for _, piece := range []string{`1`, `{"aviary_value":"x","size":1,"head":""}`, `{"text":"a"}`} {
		if err := joined.Add(json.RawMessage(piece)); err == nil {
			t.Errorf("Add(%s) did not fail", piece)
		}
	}
	if joined.Value() != nil {
		t.Errorf("the value of no pieces = %s, want none", joined.Value())
	}

	value := json.RawMessage(`{"type":"tool_call","output":` + string(join(`"ab"`, moved, `"cd"`)) + `}`)
	if references, err := preview.References(value); err != nil || len(references) != 1 || references[0] != "3" {
		t.Errorf("References = %v, %v", references, err)
	}
	whole := "01234567890123456789"
	fetch := func(found bool) func(string) (string, bool, error) {
		return func(string) (string, bool, error) { return whole, found, nil }
	}
	for _, test := range []struct {
		name string
		got  func() (json.RawMessage, error)
		want string
	}{
		{"Resolve", func() (json.RawMessage, error) { return preview.Resolve(value, fetch(true)) }, "ab" + whole + "cd"},
		{"Resolve of a lost piece", func() (json.RawMessage, error) { return preview.Resolve(value, fetch(false)) },
			"ab0123456789... [12 more bytes cut]"},
		{"Flatten", func() (json.RawMessage, error) { return preview.Flatten(value) }, "ab0123456789... [12 more bytes cut]"},
		{"Cut", func() (json.RawMessage, error) {
			cut, didCut, err := preview.Cut(value, 4)
			if !didCut {
				t.Error("Cut did not cut")
			}
			return cut, err
		}, "ab01... [20 more bytes cut]"},
	} {
		got, err := test.got()
		if want := `{"type":"tool_call","output":"` + test.want + `"}`; err != nil || string(got) != want {
			t.Errorf("%s = %s, %v; want %s", test.name, got, err, want)
		}
	}
}
