package api

import (
	"bufio"
	"context"
	"encoding/base64"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/auth"
	"aviary/supervisor/internal/gateway"
	"aviary/supervisor/internal/sandbox"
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
	// if they sign in. Admins match the administrators of the installation,
	// and DefaultSpace the editors and members of the default space. Spaces
	// tells the roles of the other spaces by their names, or is nil if the
	// installation has only the default space. Without People, anyone may do
	// everything.
	People       *auth.People
	Admins       []auth.Rule
	DefaultSpace auth.Roles
	Spaces       Spaces
	// NameClaim names the claim of a token that holds its caller's name, as
	// a rule names one. The name goes with the turns that the caller sends.
	NameClaim string
	// UserTokenHosts are the hosts of the endpoints that may get the tokens
	// of the turns' senders, which the egress gateway puts into their
	// requests.
	UserTokenHosts []sandbox.Host
	// CLI is the client of one of the issuers with which command-line tools
	// sign people in, or nil if the installation names none.
	CLI *v1.AuthClient
}

// Spaces tells the roles of spaces, and when their declarations change. It
// is implemented by *spaces.Reconciler.
type Spaces interface {
	HasSynced() bool
	Roles(space string) auth.Roles
	// Watch calls changed with the name of each space whose declaration
	// comes, changes or goes.
	Watch(changed func(name string))
}

// caller is who sends a request: an agent from its session's sandbox, a
// person or a service with a token, or, where callers do not sign in,
// anyone.
type caller struct {
	session       *store.Session
	delegatedTurn uuid.UUID
	person        *auth.Caller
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
	// errNoOneToActFor refuses an agent whose turn has no sender, for whom it
	// would call, where callers sign in.
	errNoOneToActFor = refusal(http.StatusForbidden, "forbidden", "the agent works for no one: its turn has no sender")
	// errSenderTokenGone refuses an agent for whose turn's sender the
	// Supervisors keep no token that is still valid.
	errSenderTokenGone = refusal(http.StatusForbidden, "forbidden",
		"the token of the person for whom the agent works has expired: their next message brings a new one")
)

func probe(r *http.Request) bool {
	return r.URL.Path == "/healthz" || r.URL.Path == "/readyz"
}

// logged logs every request but the checks of the Supervisor's health, with
// who sent it, once it is answered.
func (a *api) logged(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if probe(r) {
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
			attributes = append(attributes, "user", who.person.Subject, "issuer", who.person.Issuer)
		}
		if who.session != nil {
			attributes = append(attributes, "session", who.session.ID, "root", who.session.RootID())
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
	_ = r.FlushError()
}

func (r *recorder) FlushError() error {
	return http.NewResponseController(r.ResponseWriter).Flush()
}

// Hijack lets a request open a WebSocket.
func (r *recorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	r.status, r.wrote = http.StatusSwitchingProtocols, true
	return http.NewResponseController(r.ResponseWriter).Hijack()
}

// identify finds out who sends each request. A sandbox's request is an
// agent's, which may call agents over A2A and nothing else, and where
// callers sign in does so as the sender of the turn that runs in its
// session. Any other request but GET /v1/auth needs a token of one of the
// issuers there, and its handler checks what the caller may do.
func (a *api) identify(next http.Handler) http.Handler {
	return handler(func(w http.ResponseWriter, r *http.Request) error {
		who := callerOf(r.Context())
		if probe(r) {
			next.ServeHTTP(w, r)
			return nil
		}
		if r.Header.Get(gateway.SandboxHeader) != "" {
			session, running, err := a.sandboxSession(r)
			if err != nil {
				return err
			}
			who.session = &session
			who.delegatedTurn = running.ID
			if !strings.HasPrefix(r.URL.Path, "/a2a/") {
				return errOnlyA2A
			}
			if a.callers.People != nil {
				person, err := a.onBehalfOf(r.Context(), running)
				if err != nil {
					return err
				}
				who.person, who.admin = &person, person.Matches(a.callers.Admins)
			}
			next.ServeHTTP(w, r)
			return nil
		}
		if r.URL.Path == "/v1/auth" {
			// How to sign in is told to anyone.
			next.ServeHTTP(w, r)
			return nil
		}
		if a.callers.People == nil {
			who.admin = true
			next.ServeHTTP(w, r)
			return nil
		}
		token := bearer(r)
		if token == "" {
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
		next.ServeHTTP(w, r)
		return nil
	})
}

// bearerProtocol begins the subprotocol in which a request that opens a
// WebSocket offers its caller's token, in base64url without padding, as
// Kubernetes' clients do: a page in a browser cannot give a WebSocket an
// Authorization header.
const bearerProtocol = "base64url.bearer.authorization.k8s.io."

// bearer returns the token of the request's caller, or nothing if it has
// none: the bearer token of its Authorization header, or else, if it opens a
// WebSocket, the one among the subprotocols that it offers.
func bearer(r *http.Request) string {
	if token, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); found {
		return token
	}
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		return ""
	}
	for _, offered := range r.Header.Values("Sec-WebSocket-Protocol") {
		for name := range strings.SplitSeq(offered, ",") {
			if encoded, found := strings.CutPrefix(strings.TrimSpace(name), bearerProtocol); found {
				token, _ := base64.RawURLEncoding.DecodeString(encoded)
				return string(token)
			}
		}
	}
	return ""
}

// onBehalfOf returns the person or service for whom an agent works: the
// sender of the turn that runs in its session, by the sender's latest token
// while it lasts. The agent has the sender's roles, and the turns that it
// sends have the same sender.
func (a *api) onBehalfOf(ctx context.Context, turn store.Turn) (auth.Caller, error) {
	sender := turn.Sender
	switch {
	case sender.IsZero():
		return auth.Caller{}, errNoOneToActFor
	case a.secrets.Keys == nil:
		return auth.Caller{}, errSenderTokenGone
	}
	sealed, found, err := a.events.Token(ctx, sender)
	switch {
	case err != nil:
		return auth.Caller{}, err
	case !found:
		return auth.Caller{}, errSenderTokenGone
	}
	token, err := a.secrets.Keys.Open(sealed, sender.TokenPlace())
	if err != nil {
		return auth.Caller{}, err
	}
	person, err := a.callers.People.Caller(ctx, token)
	if err != nil || person.Issuer != sender.Issuer || person.Subject != sender.Subject {
		slog.InfoContext(ctx, "the token of the sender of an agent's turn refused", "turn", turn.ID, "error", err)
		return auth.Caller{}, errSenderTokenGone
	}
	return person, nil
}

// howToSignIn answers how callers sign in, to anyone: the issuers whose
// tokens the API takes, and the client with which command-line tools sign
// people in.
func (a *api) howToSignIn(w http.ResponseWriter, _ *http.Request) error {
	told := v1.Auth{Issuers: []string{}, CLI: a.callers.CLI}
	if a.callers.People != nil {
		for _, issuer := range a.callers.People.Issuers() {
			told.Issuers = append(told.Issuers, issuer.URL)
		}
	}
	respond(w, http.StatusOK, told)
	return nil
}

// me answers who calls, and the caller's roles in the spaces.
func (a *api) me(w http.ResponseWriter, r *http.Request) error {
	who := callerOf(r.Context())
	me := v1.Me{Kind: who.kind(), Admin: who.admin}
	if who.person != nil {
		me.Issuer, me.Subject, me.Name = who.person.Issuer, who.person.Subject, a.nameOf(r.Context())
		spaces, err := a.store.Spaces(r.Context())
		if err != nil {
			return err
		}
		for _, space := range spaces {
			if role := a.roleIn(r.Context(), space); role != noRole {
				if me.Roles == nil {
					me.Roles = map[string]string{}
				}
				me.Roles[space.Name] = role.String()
			}
		}
	}
	respond(w, http.StatusOK, me)
	return nil
}
