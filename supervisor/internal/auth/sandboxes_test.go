package auth_test

import (
	"context"
	"testing"

	"aviary/supervisor/internal/auth"
	"aviary/supervisor/internal/auth/authtest"
)

const audience = "http://aviary-supervisor.aviary.svc.cluster.local"

// A token that the issuer signed for a sandbox, with the API as its audience,
// names the sandbox. Any other token is refused.
func TestSandbox(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	issuer := authtest.New(t)
	tokens := auth.NewSandboxes(issuer.URL, issuer.Keys, audience, issuer.Client())
	atespace, name, err := tokens.Sandbox(ctx, issuer.Token(t, "actor/aviary/session-1", audience))
	if err != nil || atespace != "aviary" || name != "session-1" {
		t.Errorf("Sandbox = %q, %q, %v, want aviary and session-1", atespace, name, err)
	}
	for what, token := range map[string]string{
		"no token":                         "",
		"a placeholder":                    "aviary",
		"a token for another audience":     issuer.Token(t, "actor/aviary/session-1", "http://elsewhere.example.com"),
		"the token of a worker":            issuer.Token(t, "worker-for-actor/aviary/session-1", audience),
		"a subject without a sandbox name": issuer.Token(t, "actor/aviary", audience),
		"a subject with a nested name":     issuer.Token(t, "actor/aviary/session-1/more", audience),
		"a token of another key":           authtest.New(t).Token(t, "actor/aviary/session-1", audience),
	} {
		if atespace, name, err := tokens.Sandbox(ctx, token); err == nil {
			t.Errorf("%s: Sandbox = %q, %q, want an error", what, atespace, name)
		}
	}
}
