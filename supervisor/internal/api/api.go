// Package api serves the Supervisor's HTTP API: the registry of model
// providers, MCP servers and agents under /v1, and each agent as an agent of
// the Agent2Agent (A2A) protocol under /a2a. A sandbox's request is an
// agent's, which may call agents over A2A and nothing else. Where callers
// sign in, the API takes the tokens of the installation's identity
// providers; otherwise anyone may do everything, and an installation puts in
// front of the API what decides who may call it.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/capacity"
	"aviary/supervisor/internal/driver"
	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/metrics"
	"aviary/supervisor/internal/secret"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/vault"
)

const maxBodyBytes = 1 << 20

// keepalive is how long an event stream may stay silent before a comment is
// sent. The comment keeps proxies from closing the connection as idle, and
// detects clients that went away.
const keepalive = 15 * time.Second

// Default and maximum page sizes of the session lists.
const (
	defaultListed = 20
	maxListed     = 100
)

type api struct {
	admission
	responses *taskResponses
	store     *store.Store
	events    *events.Streams
	driver    *driver.Driver
	// address is where clients reach the API, or empty if the installation
	// does not say.
	address string
	callers Callers
	secrets Secrets
	// kept remembers which tokens of callers were kept with them.
	kept keptTokens
	// reach sends the Supervisor's own requests to the model providers and
	// the MCP servers, to check them.
	reach   *http.Client
	closing <-chan struct{}
	// watching tells the streams of the clients what changes.
	watching *watching
}

// Secrets are what the API keeps the secrets that requests give with.
type Secrets struct {
	// Keys seal the values of secrets, or are nil if the installation has no
	// encryption key.
	Keys *secret.Keys
	// Stores reads the values in the spaces' secret stores, which secrets
	// name by their keys.
	Stores *vault.Stores
}

// apiError is an error that refuses a request with the status and the body.
type apiError struct {
	body   v1.Error
	status int
}

func (e *apiError) Error() string { return e.body.Message }

// statusClientLeft is what the log of requests has for one whose client went
// away, as other servers log it. No client reads it.
const statusClientLeft = 499

func refusal(status int, code, message string) *apiError {
	return &apiError{body: v1.Error{Code: code, Message: message}, status: status}
}

var (
	errNotFound    = refusal(http.StatusNotFound, "not_found", "no such resource")
	errStorageFull = refusal(http.StatusTooManyRequests, "storage_full", "storage limit reached, free space before retrying")
	errStorageRate = refusal(http.StatusTooManyRequests, "storage_rate", "storage creation rate reached, retry later")
	errSessionBusy = refusal(http.StatusConflict, "session_busy", "the session has an unfinished turn")
	errSessionOver = refusal(http.StatusConflict, "session_ended", "the session has ended")
	errSessionOpen = refusal(http.StatusConflict, "session_not_ended", "the session has not ended: end it first")
	errAgentGone   = refusal(http.StatusConflict, "agent_deleted", "the agent is deleted")
	errInUse       = refusal(http.StatusConflict, "provider_in_use", "an agent uses the provider")
	errInternal    = refusal(http.StatusInternalServerError, "internal", "internal error")
	errNoBody      = refusal(http.StatusBadRequest, "invalid_request", "request body is required")
	errNotJSON     = refusal(http.StatusUnsupportedMediaType, "unsupported_media_type", "the request body must be application/json")
	errChanged     = refusal(http.StatusPreconditionFailed, "changed", "it changed since you read it: read it again")
	errClientLeft  = refusal(statusClientLeft, "client_left", "the client went away before the answer")
)

// New returns the API handler and a function that waits for its change
// watchers to stop. The watchers and event streams stop when ctx is done.
// address is where clients reach the API, such as
// https://aviary.example.com, or empty: the API then names the address at
// which each request reached it. callers says how the API knows who calls
// it, secrets what it keeps secrets with, reach sends the Supervisor's own
// requests to the model providers and the MCP servers, and m counts the
// connections that stay open. When ctx ends, whoever waits for a task is
// answered, and when serving ends, nothing more is sent to clients of agents.
func New(ctx, serving context.Context, st *store.Store, ev *events.Streams, dr *driver.Driver, address string, callers Callers, secrets Secrets,
	reach *http.Client, m *metrics.Metrics) (http.Handler, func()) {
	a := &api{
		admission: newAdmission(dr.MaxMessageBytes(), m), responses: newTaskResponses(serving),
		store: st, events: ev, driver: dr, address: address, callers: callers, secrets: secrets, reach: reach, closing: ctx.Done(),
		watching: newWatching()}
	var changes sync.WaitGroup
	changes.Go(func() { st.WatchChanges(ctx, a.watching.note, a.watching.listening) })
	changes.Go(func() { a.tellChanges(ctx) })
	changes.Go(func() {
		ev.WatchOutputs(ctx, func(session uuid.UUID) {
			a.watching.note(store.Change{Kind: outputKind, ID: session, Session: session})
		})
	})
	if callers.Spaces != nil {
		callers.Spaces.Watch(func(name string) { a.spaceDeclared(ctx, name) })
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		select {
		case <-a.watching.listened:
			if ctx.Err() == nil && (callers.Spaces == nil || callers.Spaces.HasSynced()) && dr.Ready() {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		default:
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	mux.Handle("GET /v1/auth", handler(a.howToSignIn))
	mux.Handle("GET /v1/me", handler(a.me))
	mux.Handle("GET /v1/harnesses", handler(a.listHarnesses))
	mux.Handle("GET /v1/spaces", handler(a.listSpaces))
	mux.Handle("POST /v1/providers", handler(a.createProvider))
	mux.Handle("POST /v1/providers/check", handler(a.checkProvider))
	mux.Handle("GET /v1/providers", handler(a.listProviders))
	mux.Handle("GET /v1/providers/{provider}", handler(a.getProvider))
	mux.Handle("PUT /v1/providers/{provider}", handler(a.replaceProvider))
	mux.Handle("DELETE /v1/providers/{provider}", handler(a.deleteProvider))
	mux.Handle("POST /v1/mcp-servers", handler(a.createMcpServer))
	mux.Handle("POST /v1/mcp-servers/check", handler(a.checkMcpServer))
	mux.Handle("GET /v1/mcp-servers", handler(a.listMcpServers))
	mux.Handle("GET /v1/mcp-servers/{server}", handler(a.getMcpServer))
	mux.Handle("PUT /v1/mcp-servers/{server}", handler(a.replaceMcpServer))
	mux.Handle("DELETE /v1/mcp-servers/{server}", handler(a.deleteMcpServer))
	mux.Handle("POST /v1/agents", handler(a.createAgent))
	mux.Handle("GET /v1/agents", handler(a.listAgents))
	mux.Handle("GET /v1/agents/{agent}", handler(a.getAgent))
	mux.Handle("PUT /v1/agents/{agent}", handler(a.replaceAgent))
	mux.Handle("DELETE /v1/agents/{agent}", handler(a.deleteAgent))
	mux.Handle("GET /v1/agents/{agent}/sessions", handler(a.listSessions))
	mux.Handle("POST /v1/agents/{agent}/files", handler(a.uploadFile))
	mux.Handle("GET /v1/files/{file}", handler(a.downloadFile))
	mux.Handle("GET /v1/spaces/{space}/events", handler(a.spaceEvents))
	mux.Handle("POST /v1/spaces/{space}/secret-store/check", handler(a.checkSecretStore))
	mux.Handle("GET /v1/spaces/{space}/sessions", handler(a.listSpaceSessions))
	mux.Handle("GET /v1/spaces/{space}/sessions/recent", handler(a.recentSessions))
	mux.Handle("GET /v1/spaces/{space}/sessions/stats", handler(a.sessionStats))
	mux.Handle("GET /v1/sessions/{session}", handler(a.getSession))
	mux.Handle("PUT /v1/sessions/{session}", handler(a.replaceSession))
	mux.Handle("GET /v1/sessions/{session}/calls", handler(a.listCalls))
	mux.Handle("GET /v1/sessions/{session}/turns", handler(a.listTurns))
	mux.Handle("GET /v1/sessions/{session}/turns/{turn}/items", handler(a.moreItems))
	mux.Handle("GET /v1/sessions/{session}/turns/{turn}/bodies/{body}", handler(a.readTurnBody))
	mux.Handle("GET /v1/sessions/{session}/turns/{turn}/follow-ups", handler(a.listFollowUps))
	mux.Handle("GET /v1/sessions/{session}/turns/{turn}/queue", handler(a.queuedTurn))
	mux.Handle("GET /v1/sessions/{session}/work", handler(a.listWork))
	mux.Handle("GET /v1/sessions/{session}/work/{work}/events", handler(a.workEvents))
	mux.Handle("GET /v1/sessions/{session}/work/{work}/bodies/{body}", handler(a.readWorkBody))
	mux.Handle("GET /v1/sessions/{session}/approvals/{approval}/bodies/{body}", handler(a.readApprovalBody))
	mux.Handle("POST /v1/sessions/{session}/work/{work}/cancel", handler(a.cancelWork))
	mux.Handle("POST /v1/sessions/{session}/approvals/{approval}", handler(a.answerApproval))
	mux.Handle("GET /v1/sessions/{session}/events", handler(a.sessionEvents))
	mux.Handle("GET /v1/sessions/{session}/exec", handler(a.exec))
	mux.Handle("GET /v1/sessions/{session}/workspace", handler(a.listWorkspace))
	mux.Handle("DELETE /v1/sessions/{session}/workspace", handler(a.deleteFromWorkspace))
	mux.Handle("GET /v1/sessions/{session}/workspace/content", handler(a.readWorkspaceFile))
	mux.Handle("PUT /v1/sessions/{session}/workspace/content", handler(a.writeWorkspaceFile))
	mux.Handle("PUT /v1/sessions/{session}/workspace/directory", handler(a.makeWorkspaceDirectory))
	mux.Handle("POST /v1/sessions/{session}/workspace/move", handler(a.moveInWorkspace))
	mux.Handle("GET /v1/sessions/{session}/workspace/search", handler(a.searchWorkspace))
	mux.Handle("GET /v1/sessions/{session}/workspace/archive", handler(a.archiveWorkspace))
	mux.Handle("PUT /v1/sessions/{session}/mcp-servers/{server}", handler(a.setSessionMcpServer))
	mux.Handle("DELETE /v1/sessions/{session}/mcp-servers", handler(a.resetSessionMcpServers))
	mux.Handle("DELETE /v1/sessions/{session}", handler(a.endSession))
	mux.Handle("DELETE /v1/sessions/{session}/record", handler(a.deleteSession))
	a.serveAgents(mux)
	return a.logged(a.identify(a.admit(a.keepTokens(a.addressed(mux))))), changes.Wait
}

func (a *api) listHarnesses(w http.ResponseWriter, _ *http.Request) error {
	listed := v1.Harnesses{Harnesses: []v1.Harness{}}
	for _, name := range a.driver.Harnesses() {
		listed.Harnesses = append(listed.Harnesses, v1.Harness{Name: name})
	}
	respond(w, http.StatusOK, listed)
	return nil
}

// handler adapts a function that returns an error, which becomes the
// response that refuses the request.
type handler func(w http.ResponseWriter, r *http.Request) error

func (h handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	err := h(w, r)
	if err == nil {
		return
	}
	var failure *apiError
	var large *http.MaxBytesError
	switch {
	case errors.As(err, &failure):
	case errors.Is(err, capacity.ErrBusy):
		callerOf(r.Context()).busy.Store(true)
		failure = errRequestBusy
	case errors.Is(err, errTaskBusy):
		failure = refusal(http.StatusTooManyRequests, "task_response_busy", "task history is busy, retry later")
	case errors.As(err, &large):
		failure = refusal(http.StatusRequestEntityTooLarge, "too_large", "the request body is too large")
	case errors.Is(err, store.ErrNotFound):
		failure = errNotFound
	case errors.Is(err, store.ErrStorageFull):
		failure = errStorageFull
	case errors.Is(err, store.ErrStorageRate):
		failure = errStorageRate
	case errors.Is(err, store.ErrSessionBusy):
		failure = errSessionBusy
	case errors.Is(err, store.ErrSessionEnded):
		failure = errSessionOver
	case errors.Is(err, store.ErrSessionOpen):
		failure = errSessionOpen
	case errors.Is(err, store.ErrAgentDeleted):
		failure = errAgentGone
	case errors.Is(err, store.ErrInUse):
		failure = errInUse
	case errors.Is(err, store.ErrChanged):
		failure = errChanged
	case r.Context().Err() != nil:
		failure = errClientLeft
	default:
		slog.ErrorContext(r.Context(), "request failed", "method", r.Method, "path", r.URL.Path, "error", err)
		failure = errInternal
	}
	respond(w, failure.status, failure.body)
}

// pathID returns the named path value as a UUID. A malformed ID is reported
// as not found.
func pathID(r *http.Request, name string) (uuid.UUID, error) {
	id, err := uuid.Parse(r.PathValue(name))
	if err != nil {
		return uuid.Nil, errNotFound
	}
	return id, nil
}

// queryNumber returns the named query parameter, which must be a number from
// 1 to most, or absent if it is not set.
func queryNumber(r *http.Request, name string, absent, most int) (int, error) {
	value := r.URL.Query().Get(name)
	if value == "" {
		return absent, nil
	}
	number, err := strconv.Atoi(value)
	if err != nil || number < 1 || number > most {
		return 0, invalid(name + " must be a number from 1 to " + strconv.Itoa(most))
	}
	return number, nil
}

// queryPosition returns the named query parameter, a position in a log, or
// absent if it is not set.
func queryPosition(r *http.Request, name string, absent int64) (int64, error) {
	value := r.URL.Query().Get(name)
	if value == "" {
		return absent, nil
	}
	position, err := strconv.ParseInt(value, 10, 64)
	if err != nil || position < 0 {
		return 0, invalid(name + " must be the number of an event")
	}
	return position, nil
}

// queryID returns the named query parameter as a UUID, or absent if it is
// not set.
func queryID(r *http.Request, name string, absent uuid.UUID) (uuid.UUID, error) {
	value := r.URL.Query().Get(name)
	if value == "" {
		return absent, nil
	}
	id, err := uuid.Parse(value)
	if err != nil {
		return uuid.Nil, invalid(name + " must be an ID")
	}
	return id, nil
}

// queryIDs returns the values of the named query parameter, which a request
// may repeat, as UUIDs, or nil if it is not set.
func queryIDs(r *http.Request, name string) ([]uuid.UUID, error) {
	var ids []uuid.UUID
	for _, value := range r.URL.Query()[name] {
		id, err := uuid.Parse(value)
		if err != nil {
			return nil, invalid(name + " must be an ID")
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// ifMatch returns when the resource that a PUT request replaces must have
// been updated last for the request to replace it: updated, its UpdatedAt as
// the request found it, if the request's If-Match header names its ETag, or
// the zero time, for any time, if the request has no If-Match or If-Match: *.
// An If-Match that names another ETag is errChanged.
func ifMatch(r *http.Request, updated time.Time) (time.Time, error) {
	values := r.Header.Values("If-Match")
	if len(values) == 0 {
		return time.Time{}, nil
	}
	current := v1.ETag(updated)
	for _, value := range values {
		for tag := range strings.SplitSeq(value, ",") {
			switch strings.TrimSpace(tag) {
			case "*":
				return time.Time{}, nil
			case current:
				return updated, nil
			}
		}
	}
	return time.Time{}, errChanged
}

// queryBool returns the named query parameter, true or false, or false if it
// is not set.
// queryChoice returns the query parameter that says true or false, or nil
// if the request has none.
func queryChoice(r *http.Request, name string) (*bool, error) {
	if !r.URL.Query().Has(name) {
		return nil, nil
	}
	chosen, err := queryBool(r, name)
	return &chosen, err
}

func queryBool(r *http.Request, name string) (bool, error) {
	switch r.URL.Query().Get(name) {
	case "", "false":
		return false, nil
	case "true":
		return true, nil
	}
	return false, invalid(name + " must be true or false")
}

func invalid(message string) error {
	return refusal(http.StatusBadRequest, "invalid_request", message)
}

// decode reads the request's body, which must be JSON and say so. A page in
// a browser cannot send such a request to another site without that site's
// leave, which the API gives to none.
func decode(w http.ResponseWriter, r *http.Request, into any) error {
	if media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || media != "application/json" {
		return errNotJSON
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	decoder.DisallowUnknownFields()
	var large *http.MaxBytesError
	switch err := decoder.Decode(into); {
	case errors.Is(err, io.EOF):
		return errNoBody
	case errors.As(err, &large):
		return err
	case err != nil:
		return invalid("request body is not valid JSON for this endpoint")
	}
	return nil
}

func respond(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	unwritten(json.NewEncoder(w).Encode(body))
}

// unwritten logs why a response was not written whole: its status is sent
// already. A client that went away is not an error.
func unwritten(err error) {
	if err != nil && !errors.As(err, new(net.Error)) {
		slog.Error("write response", "error", err)
	}
}
