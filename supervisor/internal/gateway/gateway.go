// Package gateway answers Agent Substrate's egress gateway, through which
// every connection of a sandbox leaves.
//
// The API keys and header values of model providers and MCP servers never
// reach a sandbox: it sends a placeholder instead of each. The gateway asks
// the Supervisor, its credential provider for the class [Class], for a
// provider's key or header value and replaces the placeholder with it. The
// gateway asks by the value's URI alone, so the URI also names the scheme,
// host and port of the requests that the sandbox's egress policy puts the
// value into, and the value is given only while its provider is at them.
//
// The gateway also asks, as an external processor, whom a sandbox's
// connections and requests are for, and writes the answer into its access
// log lines. A request to an MCP server names the server in [ServerHeader],
// since servers can share a host and a path, and the answer puts the server's
// headers into the request while the server is on in a turn that runs.
package gateway

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strconv"
	"strings"

	extprocv3 "github.com/envoyproxy/go-control-plane/envoy/service/ext_proc/v3"
	"github.com/google/uuid"
	credprovider "go.ate.dev/substrate/api/credprovider/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"aviary/supervisor/internal/capacity"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/secret"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/vault"
)

// Class names the Supervisor as a credential provider of the egress gateway.
// It is the host of the values' URIs.
const Class = "aviary.io"

// Placeholder is what a sandbox sends in place of a key or a header value.
const Placeholder = "aviary"

// ServerHeader is the header with which a sandbox's request to an MCP server
// names the server, by its ID. The gateway removes it from the request.
const ServerHeader = "x-aviary-mcp"

// Path segments of the values' URIs.
const (
	providers  = "providers"
	keyPart    = "key"
	headerPart = "headers"
)

// ProviderKey returns the URI of the API key of a model provider, for the
// requests to host.
func ProviderKey(provider uuid.UUID, host sandbox.Host) string {
	return uri(provider, host, keyPart)
}

// ProviderHeader returns the URI of a header of a model provider, for the
// requests to host.
func ProviderHeader(provider uuid.UUID, host sandbox.Host, name string) string {
	return uri(provider, host, headerPart, strings.ToLower(name))
}

// uri returns the URI of a value of a provider for the requests to host. An
// egress policy cannot have a URI with escaped characters, so the names of
// headers have only characters that a URI holds as they are.
func uri(provider uuid.UUID, host sandbox.Host, parts ...string) string {
	return "ate-secret://" + Class + "/default/" + providers + "/" + provider.String() + "/" + endpoint(host) + "/" + strings.Join(parts, "/")
}

// endpoint names the scheme, host and port of requests, as in
// "https:api.example.com:443".
func endpoint(host sandbox.Host) string {
	scheme := "http"
	if host.TLS {
		scheme = "https"
	}
	return scheme + ":" + host.Name + ":" + strconv.Itoa(host.Port)
}

// asked is what a URI names: a value of the provider with the ID.
type asked struct {
	id uuid.UUID
	// endpoint is the scheme, host and port of the requests that the value
	// goes into.
	endpoint string
	// header is the header's name, lowercase, or empty for an API key.
	header string
}

func parse(address string) (asked, error) {
	at, err := url.Parse(address)
	if err != nil || at.Scheme != "ate-secret" || at.Host != Class {
		return asked{}, fmt.Errorf("%q is not the URI of a value of %s", address, Class)
	}
	parts := strings.Split(strings.TrimPrefix(at.Path, "/"), "/")
	if len(parts) < 5 || parts[0] != "default" || parts[1] != providers || parts[3] == "" {
		return asked{}, fmt.Errorf("%q is not the URI of a value of %s", address, Class)
	}
	id, err := uuid.Parse(parts[2])
	if err != nil {
		return asked{}, fmt.Errorf("%q names no ID", address)
	}
	switch {
	case len(parts) == 5 && parts[4] == keyPart:
		return asked{id: id, endpoint: parts[3]}, nil
	case len(parts) == 6 && parts[4] == headerPart && parts[5] != "":
		return asked{id: id, endpoint: parts[3], header: parts[5]}, nil
	}
	return asked{}, fmt.Errorf("%q is not the URI of a value of %s", address, Class)
}

// Service answers the egress gateway for the sandboxes of an atespace. It
// gives a value only to the sandbox of a session with a running turn, only a
// value of the model provider of the turn's agent or of an MCP server on in
// the session, and only while that provider's or server's URL is at the
// endpoint of the request.
type Service struct {
	credprovider.UnimplementedCredentialProviderServer
	extprocv3.UnimplementedExternalProcessorServer
	store *store.Store
	// atespace holds the sandboxes.
	atespace string
	// localhost, if not empty, is the host that sandboxes reach in place of
	// a local host.
	localhost string
	Sources
}

// Sources are where the values that the gateway puts into requests come
// from, besides those in plain text.
type Sources struct {
	// Keys open the sealed values, or are nil if the installation has no
	// encryption key.
	Keys *secret.Keys
	// Tokens supplies session owners' tokens while sign-in is enabled.
	Tokens Tokens
	// Stores reads the values in the spaces' secret stores.
	Stores *vault.Stores
}

// Tokens reads sealed credentials for endpoints using store.AuthUserToken.
type Tokens interface {
	Token(ctx context.Context, person store.Person) ([]byte, bool, error)
}

// New returns the service for the sandboxes of the atespace. localhost, if
// not empty, is the host that sandboxes reach in place of a local host.
func New(st *store.Store, atespace, localhost string, sources Sources) *Service {
	return &Service{store: st, atespace: atespace, localhost: localhost, Sources: sources}
}

// userToken opens the session owner's token for an authorized request.
func (s *Service) userToken(ctx context.Context, origin store.Origin) (string, error) {
	if origin.Owner.IsZero() || s.Tokens == nil || s.Keys == nil {
		return "", status.Error(codes.PermissionDenied, "the turn has no sender whose token the request may carry")
	}
	sealed, found, err := s.Tokens.Token(ctx, origin.Owner)
	switch {
	case err != nil:
		return "", failed(ctx, "read the token of a turn's sender", err)
	case !found:
		return "", status.Error(codes.PermissionDenied, "the token of the turn's sender has expired: the sender's next message brings a new one")
	}
	token, err := s.Keys.Open(sealed, origin.Owner.TokenPlace())
	if err != nil {
		return "", failed(ctx, "open the token of a turn's sender", err)
	}
	return token, nil
}

// open returns the value in plain text: as it is, opened for the place where
// it was sealed, or read from the secret store of the space.
func (s *Service) open(ctx context.Context, value store.Credential, place, space string) (string, error) {
	switch {
	case value.Ref != "":
		return s.Stores.Value(ctx, space, value.Ref)
	case len(value.Sealed) == 0:
		return value.Plain, nil
	case s.Keys == nil:
		return "", errors.New("a value is sealed, and the installation has no encryption key")
	}
	return s.Keys.Open(value.Sealed, place)
}

// at reports whether sandboxes reach the URL at the endpoint.
func (s *Service) at(address, named string) bool {
	reached, err := sandbox.Reached(address, s.localhost)
	if err != nil {
		return false
	}
	host, err := sandbox.HostOf(reached)
	return err == nil && endpoint(host) == named
}

// actorDomain is the trust domain of actors' SPIFFE IDs.
const actorDomain = "substrate-actor.local"

// sandboxOf returns the sandbox that has the actor's SPIFFE ID,
// spiffe://substrate-actor.local/<kind>/<atespace>/session-<ID>, as its ID
// and its session. The kind is worker-for-actor for the certificate of the
// actor's tunnel, and actor otherwise. The ID has the actor's atespace: the
// actor is the session's sandbox only if the session records that ID.
func (s *Service) sandboxOf(actor string) (string, uuid.UUID, bool) {
	at, err := url.Parse(actor)
	if err != nil || at.Scheme != "spiffe" || at.Host != actorDomain {
		return "", uuid.Nil, false
	}
	for _, kind := range []string{"worker-for-actor", "actor"} {
		rest, found := strings.CutPrefix(at.Path, "/"+kind+"/")
		if !found {
			continue
		}
		atespace, name, named := strings.Cut(rest, "/")
		session, isSession := sandbox.SessionOf(name)
		if !named || !isSession {
			return "", uuid.Nil, false
		}
		if atespace == s.atespace {
			atespace = ""
		}
		return sandbox.ID(atespace, session), session, true
	}
	return "", uuid.Nil, false
}

// errNotTheSandbox refuses an actor that is not the sandbox of its session.
var errNotTheSandbox = status.Error(codes.PermissionDenied, "the actor is not the sandbox of a session")

// FetchSecret returns the value that the URI names, for the actor's sandbox.
// It logs every value that it gives, with the turn that the request comes
// from.
func (s *Service) FetchSecret(ctx context.Context, request *credprovider.FetchSecretRequest) (*credprovider.FetchSecretResponse, error) {
	id, sessionID, known := s.sandboxOf(request.GetActorSpiffeId())
	if !known {
		return nil, errNotTheSandbox
	}
	what, err := parse(request.GetUri())
	if err != nil {
		return nil, status.Error(codes.NotFound, err.Error())
	}
	origin, provider, err := s.providerFor(ctx, id, sessionID, what)
	if err != nil {
		return nil, err
	}
	if what.header == "" && provider.Auth == store.AuthUserToken {
		token, err := s.userToken(ctx, origin)
		if err != nil {
			return nil, err
		}
		logger(origin).InfoContext(ctx, "user's token put into a request of a sandbox", "provider", provider.ID)
		return &credprovider.FetchSecretResponse{OpaqueBytes: []byte(token)}, nil
	}
	given, place, header := provider.APIKey, provider.KeyPlace(), "authorization"
	if what.header != "" {
		i := slices.IndexFunc(provider.Headers, func(header store.Header) bool { return strings.EqualFold(header.Name, what.header) })
		if i < 0 {
			return nil, status.Error(codes.NotFound, "the model provider has no such header")
		}
		header = provider.Headers[i].Name
		given, place = provider.Headers[i].Credential, provider.HeaderPlace(header)
	} else if given.IsZero() {
		return nil, status.Error(codes.NotFound, "the model provider has no API key")
	}
	value, err := s.open(ctx, given, place, origin.Space)
	if err != nil {
		return nil, failed(ctx, "open a value of a model provider", err)
	}
	logger(origin).InfoContext(ctx, "value put into a request of a sandbox", "provider", provider.ID, "header", header)
	return &credprovider.FetchSecretResponse{OpaqueBytes: []byte(value)}, nil
}

// Keep the lookup and any follow-up wait under the same admission.
// Opening a credential can involve an external secret store.
func (s *Service) providerFor(ctx context.Context, id string, sessionID uuid.UUID, what asked) (store.Origin, store.Provider, error) {
	release, err := s.store.SandboxRequest(ctx, sessionID)
	if err != nil {
		return store.Origin{}, store.Provider{}, failed(ctx, "admit gateway lookup", err)
	}
	defer release()
	origin, provider, err := s.store.RunningProvider(ctx, sessionID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return store.Origin{}, store.Provider{}, status.Error(codes.PermissionDenied, "no turn runs in the session")
	case err != nil:
		return store.Origin{}, store.Provider{}, failed(ctx, "look up the running turn of a session", err)
	case origin.Sandbox != id:
		return store.Origin{}, store.Provider{}, errNotTheSandbox
	case what.id != provider.ID:
		return store.Origin{}, store.Provider{}, status.Error(codes.PermissionDenied, "the model provider is not that of the turn's agent")
	case !s.at(provider.URL, what.endpoint):
		return store.Origin{}, store.Provider{}, status.Error(codes.PermissionDenied, "the value is for another endpoint than the model provider's")
	}
	if origin.TurnID == uuid.Nil {
		if err := s.store.AwaitModel(ctx, sessionID); err != nil {
			return store.Origin{}, store.Provider{}, failed(ctx, "await the model response", err)
		}
	}
	return origin, provider, nil
}

// mcpHeaders returns the headers of the MCP server for a request of the
// session's sandbox to the host, with their values in plain text. It returns
// none unless a turn runs in the session and the server is on in the session
// as SessionMcpServers has it then: the request goes out without them. The
// URL of a server that is on must be at the host. Its errors are gRPC
// statuses: PermissionDenied and NotFound refuse the request, and Unavailable
// means that it may succeed later.
func (s *Service) mcpHeaders(ctx context.Context, id string, sessionID, serverID uuid.UUID, to sandbox.Host) ([]store.Header, error) {
	release, err := s.store.SandboxRequest(ctx, sessionID)
	if err != nil {
		return nil, failed(ctx, "admit gateway lookup", err)
	}
	origin, server, err := s.store.RunningMcpServer(ctx, sessionID, serverID)
	release()
	switch {
	case errors.Is(err, store.ErrNotFound):
		slog.InfoContext(ctx, "request to an MCP server sent without its headers, since no turn with the server on runs in the session",
			"session", sessionID, "mcp_server", serverID)
		return nil, nil
	case err != nil:
		return nil, failed(ctx, "look up an MCP server of the running turn of a session", err)
	case origin.Sandbox != id:
		return nil, errNotTheSandbox
	case server.Transport != store.TransportHTTP || !s.at(server.URL, endpoint(to)):
		return nil, status.Error(codes.PermissionDenied, "the request is for another endpoint than the MCP server's")
	}
	log := logger(origin)
	opened := make([]store.Header, 0, len(server.Headers)+1)
	for _, header := range server.Headers {
		value, err := s.open(ctx, header.Credential, server.HeaderPlace(header.Name), origin.Space)
		if err != nil {
			return nil, failed(ctx, "open a value of an MCP server", err)
		}
		opened = append(opened, store.Header{Name: header.Name, Credential: store.Credential{Plain: value}})
		log.InfoContext(ctx, "value put into a request of a sandbox", "mcp_server", server.ID, "header", header.Name)
	}
	if server.Auth == store.AuthUserToken {
		token, err := s.userToken(ctx, origin)
		if err != nil {
			return nil, err
		}
		opened = append(opened, store.Header{Name: "authorization", Credential: store.Credential{Plain: "Bearer " + token}})
		log.InfoContext(ctx, "user's token put into a request of a sandbox", "mcp_server", server.ID)
	}
	return opened, nil
}

// logger returns a logger that names the turn, and its sender if it has one.
func logger(origin store.Origin) *slog.Logger {
	log := slog.With("turn", origin.TurnID, "session", origin.SessionID, "agent", origin.AgentID, "space", origin.Space)
	if !origin.Owner.IsZero() {
		log = log.With("user", origin.Owner.Subject, "issuer", origin.Owner.Issuer)
	}
	return log
}

// failed returns the error of a call that failed on the Supervisor's side.
func failed(ctx context.Context, doing string, err error) error {
	if ctx.Err() != nil {
		return status.FromContextError(ctx.Err()).Err()
	}
	if errors.Is(err, capacity.ErrBusy) {
		return status.Error(codes.ResourceExhausted, "gateway busy, retry later")
	}
	slog.ErrorContext(ctx, doing, "error", err)
	return status.Error(codes.Unavailable, "internal error")
}
