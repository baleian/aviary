// Package auth checks the tokens with which callers of the API say who they
// are.
package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/coreos/go-oidc/v3/oidc"
)

// Sandboxes checks the tokens that Substrate signs for sandboxes: the egress
// gateway puts one into each request that a sandbox sends to the API.
type Sandboxes struct {
	verifier *oidc.IDTokenVerifier
}

// NewSandboxes returns the checker of the tokens that the issuer signs for
// the audience, with the keys that it publishes at keys. client fetches the
// keys, when a token first needs them and again when a token names a key
// that is not known yet.
func NewSandboxes(issuer, keys, audience string, client *http.Client) *Sandboxes {
	set := oidc.NewRemoteKeySet(oidc.ClientContext(context.Background(), client), keys)
	return &Sandboxes{verifier: oidc.NewVerifier(issuer, set, &oidc.Config{
		ClientID:             audience,
		SupportedSigningAlgs: []string{oidc.ES256, oidc.RS256},
	})}
}

// Sandbox returns the atespace and the name of the sandbox for which the
// token was signed, if the token is valid: its subject is
// actor/<atespace>/<name>.
func (s *Sandboxes) Sandbox(ctx context.Context, token string) (atespace, name string, err error) {
	if token == "" {
		return "", "", errors.New("no token")
	}
	verified, err := s.verifier.Verify(ctx, token)
	if err != nil {
		return "", "", err
	}
	rest, isActor := strings.CutPrefix(verified.Subject, "actor/")
	atespace, name, named := strings.Cut(rest, "/")
	if !isActor || !named || atespace == "" || name == "" || strings.Contains(name, "/") {
		return "", "", fmt.Errorf("the token's subject %q is not a sandbox", verified.Subject)
	}
	return atespace, name, nil
}
