package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"aviary/supervisor/internal/gateway"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
)

// A sandbox reaches the API only through Substrate's egress gateway, which
// sets gateway.SandboxHeader on its requests whatever address they are for.
// At the address that sandboxes are given, the gateway also replaces the
// bearer token that a sandbox sends with a token that Substrate signs for the
// sandbox. A request from a sandbox is an agent's: it may call agents over
// A2A, as its session, and nothing else.

// sessionKey is the context key of the session from which an agent calls.
type sessionKey struct{}

// callingSession returns the session from which an agent sends the request,
// if a sandbox sent it.
func callingSession(ctx context.Context) (store.Session, bool) {
	session, fromSandbox := ctx.Value(sessionKey{}).(store.Session)
	return session, fromSandbox
}

var (
	errNoSandboxToken = refusal(http.StatusUnauthorized, "unauthenticated",
		"a request from a sandbox needs the token that the egress gateway puts in place of the bearer token that it sends to the address in AVIARY_A2A_URL")
	errNoRunningTurn = refusal(http.StatusForbidden, "forbidden", "no turn runs in the session of the sandbox that sent the request")
	errOnlyA2A       = refusal(http.StatusForbidden, "forbidden", "agents may call only agents, over A2A")
)

// fromSandboxes passes on the requests of sandboxes with the session from
// which they come in their context, if they are for an agent, and refuses
// their other requests. Other requests pass on as they are.
func (a *api) fromSandboxes(next http.Handler) http.Handler {
	return handler(func(w http.ResponseWriter, r *http.Request) error {
		if r.Header.Get(gateway.SandboxHeader) == "" {
			next.ServeHTTP(w, r)
			return nil
		}
		session, err := a.sandboxSession(r)
		if err != nil {
			return err
		}
		if !strings.HasPrefix(r.URL.Path, "/a2a/") && r.URL.Path != "/healthz" {
			return errOnlyA2A
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), sessionKey{}, session)))
		return nil
	})
}

// sandboxSession returns the session of the sandbox that sent the request,
// by the token that Substrate signed for the sandbox, if a turn runs in the
// session.
func (a *api) sandboxSession(r *http.Request) (store.Session, error) {
	if a.tokens == nil {
		return store.Session{}, errNoSandboxToken
	}
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	atespace, name, err := a.tokens.Sandbox(r.Context(), token)
	if err != nil {
		slog.WarnContext(r.Context(), "request from a sandbox refused", "path", r.URL.Path, "error", err)
		return store.Session{}, errNoSandboxToken
	}
	id, isSession := sandbox.SessionOf(name)
	if !isSession {
		slog.WarnContext(r.Context(), "request from a sandbox refused", "path", r.URL.Path, "sandbox", atespace+"/"+name)
		return store.Session{}, errNoSandboxToken
	}
	if atespace == a.atespace {
		atespace = ""
	}
	session, err := a.store.Session(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) || (err == nil && session.Sandbox != sandbox.ID(atespace, id)) {
		slog.WarnContext(r.Context(), "request from a sandbox refused", "path", r.URL.Path, "sandbox", atespace+"/"+name)
		return store.Session{}, errNoSandboxToken
	}
	if err != nil {
		return store.Session{}, err
	}
	if _, err := a.store.RunningTurn(r.Context(), id); errors.Is(err, store.ErrNotFound) {
		return store.Session{}, errNoRunningTurn
	} else if err != nil {
		return store.Session{}, err
	}
	return session, nil
}
