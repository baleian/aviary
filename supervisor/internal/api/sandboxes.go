package api

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
)

// A sandbox reaches the API only through Substrate's egress gateway, which
// sets gateway.SandboxHeader on its requests whatever address they are for.
// At the address that sandboxes are given, the gateway also replaces the
// bearer token that a sandbox sends with a token that Substrate signs for the
// sandbox. A request from a sandbox is an agent's: it may call agents over
// A2A, as its session, and nothing else.

var (
	errNoSandboxToken = refusal(http.StatusUnauthorized, "unauthenticated",
		"a request from a sandbox needs the token that the egress gateway puts in place of the bearer token that it sends to the address in AVIARY_A2A_URL")
	errNoActiveWork = refusal(http.StatusForbidden, "forbidden", "the calling sandbox has no active work")
	errOnlyA2A      = refusal(http.StatusForbidden, "forbidden", "agents may call only agents, over A2A")
)

func (a *api) sandboxSession(r *http.Request) (store.Session, store.Delegation, error) {
	if a.callers.Sandboxes == nil {
		return store.Session{}, store.Delegation{}, errNoSandboxToken
	}
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	atespace, name, err := a.callers.Sandboxes.Sandbox(r.Context(), token)
	if err != nil {
		slog.WarnContext(r.Context(), "request from a sandbox refused", "path", r.URL.Path, "error", err)
		return store.Session{}, store.Delegation{}, errNoSandboxToken
	}
	id, isSession := sandbox.SessionOf(name)
	if !isSession {
		slog.WarnContext(r.Context(), "request from a sandbox refused", "path", r.URL.Path, "sandbox", atespace+"/"+name)
		return store.Session{}, store.Delegation{}, errNoSandboxToken
	}
	if atespace == a.callers.Atespace {
		atespace = ""
	}
	release, err := a.store.SandboxRequest(r.Context(), id)
	if err != nil {
		return store.Session{}, store.Delegation{}, err
	}
	defer release()
	session, err := a.store.Session(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) || (err == nil && session.Sandbox != sandbox.ID(atespace, id)) {
		slog.WarnContext(r.Context(), "request from a sandbox refused", "path", r.URL.Path, "sandbox", atespace+"/"+name)
		return store.Session{}, store.Delegation{}, errNoSandboxToken
	}
	if err != nil {
		return store.Session{}, store.Delegation{}, err
	}
	origin, err := a.store.SandboxCaller(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		return store.Session{}, store.Delegation{}, errNoActiveWork
	}
	return session, origin, err
}
