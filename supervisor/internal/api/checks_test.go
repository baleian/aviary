package api

import "testing"

// What an endpoint said as it refused is the message of its error, as the
// APIs of models, gateways and MCP servers give it, or the first line of its
// text, but not HTML.
func TestRefusals(t *testing.T) {
	for refusal, said := range map[string]string{
		`{"error": {"message": "invalid key", "type": "invalid_request_error"}}`:                           "invalid key",
		`{"type": "error", "error": {"type": "authentication_error", "message": "x-api-key is required"}}`: "x-api-key is required",
		`{"jsonrpc": "2.0", "id": 1, "error": {"code": -32600, "message": "no session"}}`:                  "no session",
		`{"error": "missing token"}`:              "missing token",
		`{"message": "Forbidden"}`:                "Forbidden",
		`{"detail": "Not authenticated"}`:         "Not authenticated",
		`{"detail": [{"msg": "field required"}]}`: "",
		"Unauthorized\nsee the docs":              "Unauthorized",
		"<html><body>401</body></html>":           "",
		"":                                        "",
		"bell\a and tab\t":                        "bell and tab",
	} {
		if got := refusalOf([]byte(refusal)); got != said {
			t.Errorf("refusalOf(%q) = %q, want %q", refusal, got, said)
		}
	}
	long := make([]byte, 300)
	for i := range long {
		long[i] = 'a'
	}
	if got := []rune(refusalOf(long)); len(got) != maxSaid || got[len(got)-1] != '…' {
		t.Errorf("a long refusal is told as %d characters", len(got))
	}
}
