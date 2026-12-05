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
	errNoRunningTurn = refusal(http.StatusForbidden, "forbidden", "no turn runs in the session of the sandbox that sent the request")
	errOnlyA2A       = refusal(http.StatusForbidden, "forbidden", "agents may call only agents, over A2A")
)

// sandboxSession returns the session of the sandbox that sent the request,
// by the token that Substrate signed for the sandbox, and the turn that runs
// in the session. It refuses the request if no turn runs.
func (a *api) sandboxSession(r *http.Request) (store.Session, store.Turn, error) {
	if a.callers.Sandboxes == nil {
		return store.Session{}, store.Turn{}, errNoSandboxToken
	}
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	atespace, name, err := a.callers.Sandboxes.Sandbox(r.Context(), token)
	if err != nil {
		slog.WarnContext(r.Context(), "request from a sandbox refused", "path", r.URL.Path, "error", err)
		return store.Session{}, store.Turn{}, errNoSandboxToken
	}
	id, isSession := sandbox.SessionOf(name)
	if !isSession {
		slog.WarnContext(r.Context(), "request from a sandbox refused", "path", r.URL.Path, "sandbox", atespace+"/"+name)
		return store.Session{}, store.Turn{}, errNoSandboxToken
	}
	if atespace == a.callers.Atespace {
		atespace = ""
	}
	session, err := a.store.Session(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) || (err == nil && session.Sandbox != sandbox.ID(atespace, id)) {
		slog.WarnContext(r.Context(), "request from a sandbox refused", "path", r.URL.Path, "sandbox", atespace+"/"+name)
		return store.Session{}, store.Turn{}, errNoSandboxToken
	}
	if err != nil {
		return store.Session{}, store.Turn{}, err
	}
	running, err := a.store.RunningTurn(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		return store.Session{}, store.Turn{}, errNoRunningTurn
	}
	if err != nil {
		return store.Session{}, store.Turn{}, err
	}
	turn, err := a.store.Turn(r.Context(), running)
	if errors.Is(err, store.ErrNotFound) {
		return store.Session{}, store.Turn{}, errNoRunningTurn
	}
	return session, turn, err
}
