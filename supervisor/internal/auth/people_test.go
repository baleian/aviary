package auth_test

import (
	"context"
	"testing"
	"time"

	"aviary/supervisor/internal/auth"
	"aviary/supervisor/internal/auth/authtest"
)

// A token of one of the issuers names its caller, whose claims match rules.
// An issuer with audiences takes only a token that names one of them.
func TestPeople(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	open, strict := authtest.New(t), authtest.New(t)
	people, err := auth.NewPeople([]auth.Issuer{
		{URL: open.URL, CABundle: open.CA()},
		{URL: strict.URL, Audiences: []string{"aviary"}, CABundle: strict.CA()},
	})
	if err != nil {
		t.Fatal(err)
	}
	caller, err := people.Caller(ctx, open.TokenWith(t, map[string]any{
		"sub": "alice", "preferred_username": "Alice", "groups": []string{"team-a", "aviary-admins"},
		"realm_access": map[string]any{"roles": []string{"lead"}},
	}))
	if err != nil || caller.Subject != "alice" || caller.Issuer != open.URL {
		t.Fatalf("Caller = %+v, %v, want alice of the first issuer", caller, err)
	}
	for claim, want := range map[string]string{"preferred_username": "Alice", "realm_access.roles": "lead", "nothing": ""} {
		if name := caller.Name(claim); name != want {
			t.Errorf("the name in %s = %q, want %q", claim, name, want)
		}
	}
	for _, rules := range [][]auth.Rule{
		{{Claim: "groups", Values: []string{"aviary-admins"}}},
		{{Claim: "realm_access.roles", Values: []string{"lead"}}},
		{{Claim: "nothing", Values: []string{"x"}}, {Claim: "sub", Values: []string{"alice"}}},
	} {
		if !caller.Matches(rules) {
			t.Errorf("the caller does not match %+v", rules)
		}
	}
	if caller.Matches([]auth.Rule{{Claim: "groups", Values: []string{"team-b"}}}) || caller.Matches(nil) {
		t.Error("the caller matches rules that its claims do not")
	}
	if _, err := people.Caller(ctx, strict.TokenWith(t, map[string]any{"sub": "bob", "aud": "aviary"})); err != nil {
		t.Errorf("a token for the audience of the issuer: %v", err)
	}
	for what, token := range map[string]string{
		"a token for another audience":  strict.TokenWith(t, map[string]any{"sub": "bob", "aud": "elsewhere"}),
		"a token for no audience":       strict.TokenWith(t, map[string]any{"sub": "bob"}),
		"a token of an unknown issuer":  authtest.New(t).TokenWith(t, map[string]any{"sub": "eve"}),
		"an expired token":              open.TokenWith(t, map[string]any{"sub": "alice", "exp": time.Now().Add(-time.Minute).Unix()}),
		"a token without a subject":     open.TokenWith(t, map[string]any{}),
		"something that is not a token": "aviary",
		"no token":                      "",
	} {
		if caller, err := people.Caller(ctx, token); err == nil {
			t.Errorf("%s: Caller = %+v, want an error", what, caller)
		}
	}
}

// An issuer must be an http or https URL, and given once.
func TestIssuersAreChecked(t *testing.T) {
	t.Parallel()
	for _, issuers := range [][]auth.Issuer{
		nil,
		{{URL: "idp.example.com"}},
		{{URL: "https://idp.example.com"}, {URL: "https://idp.example.com"}},
		{{URL: "https://idp.example.com", CABundle: "not a certificate"}},
	} {
		if _, err := auth.NewPeople(issuers); err == nil {
			t.Errorf("NewPeople(%+v) took them", issuers)
		}
	}
}
