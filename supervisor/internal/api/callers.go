package api

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/auth"
	"aviary/supervisor/internal/gateway"
	"aviary/supervisor/internal/store"
)

// Callers says how the API knows who calls it.
type Callers struct {
	// Sandboxes checks the tokens with which the sandboxes in Atespace, the
	// installation's, and in the spaces' atespaces call the API. It is nil if
	// sandboxes do not call the API.
	Sandboxes *auth.Sandboxes
	Atespace  string
	// People checks the tokens with which people and services call the API,
	// if they sign in. Admins match the administrators of the installation.
	// Without People, anyone may do everything.
	People *auth.People
	Admins []auth.Rule
}

// caller is who sends a request: an agent from its session's sandbox, a
// person or a service with a token, or, where callers do not sign in,
// anyone.
type caller struct {
	session *store.Session
	person  *auth.Caller
	// admin is set for a caller who may do everything.
	admin bool
}

// kind names the caller's kind, as GET /v1/me and the log tell it.
func (c *caller) kind() string {
	switch {
	case c.session != nil:
		return "agent"
	case c.person != nil:
		return "person"
	}
	return "anyone"
}

type callerKey struct{}

// callerOf returns who sends the request. It is empty until the request's
// caller is known.
func callerOf(ctx context.Context) *caller {
	if found, ok := ctx.Value(callerKey{}).(*caller); ok {
		return found
	}
	return &caller{}
}

// callingSession returns the session from which an agent sends the request,
// if a sandbox sent it.
func callingSession(ctx context.Context) (store.Session, bool) {
	if session := callerOf(ctx).session; session != nil {
		return *session, true
	}
	return store.Session{}, false
}

var (
	errNoToken = refusal(http.StatusUnauthorized, "unauthenticated",
		"the request needs a bearer token of one of the installation's identity providers")
	errForbidden = refusal(http.StatusForbidden, "forbidden", "the caller may not do this")
	// errAgentsSignedIn refuses the agents of an installation where callers
	// sign in, since an agent cannot yet act for the person whose session it
	// works in.
	errAgentsSignedIn = refusal(http.StatusForbidden, "forbidden", "agents do not call agents where callers sign in")
)

// logged logs every request but the checks of the Supervisor's health, with
// who sent it, once it is answered.
func (a *api) logged(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			next.ServeHTTP(w, r)
			return
		}
		began := time.Now()
		who := &caller{}
		recorder := &recorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(recorder, r.WithContext(context.WithValue(r.Context(), callerKey{}, who)))
		attributes := []any{
			"method", r.Method, "path", r.URL.Path, "status", recorder.status, "duration", time.Since(began),
			"caller", who.kind(),
		}
		if who.person != nil {
			attributes = append(attributes, "issuer", who.person.Issuer, "subject", who.person.Subject)
		}
		if who.session != nil {
			attributes = append(attributes, "session", who.session.ID)
		}
		slog.InfoContext(r.Context(), "request", attributes...)
	})
}

// recorder keeps the status of a response.
type recorder struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (r *recorder) WriteHeader(status int) {
	if !r.wrote {
		r.status, r.wrote = status, true
	}
	r.ResponseWriter.WriteHeader(status)
}

func (r *recorder) Write(b []byte) (int, error) {
	r.wrote = true
	return r.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController flush the event streams.
func (r *recorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

func (r *recorder) Flush() {
	if flusher, ok := r.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

// identify finds out who sends each request and refuses what the caller may
// not do. A sandbox's request is an agent's, which may call agents over A2A
// and nothing else. Where callers sign in, any other request needs a token
// of one of the issuers, and only the installation's administrators may do
// more than ask who they are.
func (a *api) identify(next http.Handler) http.Handler {
	return handler(func(w http.ResponseWriter, r *http.Request) error {
		who := callerOf(r.Context())
		if r.URL.Path == "/healthz" {
			next.ServeHTTP(w, r)
			return nil
		}
		if r.Header.Get(gateway.SandboxHeader) != "" {
			session, err := a.sandboxSession(r)
			if err != nil {
				return err
			}
			who.session = &session
			switch {
			case !strings.HasPrefix(r.URL.Path, "/a2a/"):
				return errOnlyA2A
			case a.callers.People != nil:
				return errAgentsSignedIn
			}
			next.ServeHTTP(w, r)
			return nil
		}
		if a.callers.People == nil {
			who.admin = true
			next.ServeHTTP(w, r)
			return nil
		}
		token, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !bearer || token == "" {
			w.Header().Set("WWW-Authenticate", `Bearer realm="aviary"`)
			return errNoToken
		}
		person, err := a.callers.People.Caller(r.Context(), token)
		if err != nil {
			slog.InfoContext(r.Context(), "token refused", "path", r.URL.Path, "error", err)
			w.Header().Set("WWW-Authenticate", `Bearer realm="aviary", error="invalid_token"`)
			return errNoToken
		}
		who.person, who.admin = &person, person.Matches(a.callers.Admins)
		if !who.admin && r.URL.Path != "/v1/me" {
			return errForbidden
		}
		next.ServeHTTP(w, r)
		return nil
	})
}

// me answers who calls.
func (a *api) me(w http.ResponseWriter, r *http.Request) error {
	who := callerOf(r.Context())
	me := v1.Me{Kind: who.kind(), Admin: who.admin}
	if who.person != nil {
		me.Issuer, me.Subject = who.person.Issuer, who.person.Subject
	}
	respond(w, http.StatusOK, me)
	return nil
}
