// Package credentials puts the secrets of model providers and MCP servers
// into sandboxes' requests, so that sandboxes never hold them. A sandbox
// sends a placeholder instead of each secret.
//
// Agent Substrate's egress gateway asks the Supervisor, its credential
// provider for the class [Class], for a provider's secret and replaces the
// placeholder with it. The gateway asks for a secret by its URI alone, so a
// secret's URI also names the scheme, host and port of the requests that the
// sandbox's egress policy puts it into. The secret is given only while its
// provider is at them.
//
// A request to an MCP server names the server in [ServerHeader], since
// servers can share a host and a path, and the Supervisor gives the gateway
// the server's headers for it with [Service.McpHeaders].
package credentials

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	credprovider "go.ate.dev/substrate/api/credprovider/v1"
	"golang.org/x/net/http/httpguts"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/secret"
	"aviary/supervisor/store"
)

// Class names the Supervisor as a credential provider of the egress gateway.
// It is the host of the secrets' URIs.
const Class = "aviary.io"

// Placeholder is what a sandbox sends in place of a secret.
const Placeholder = "aviary"

// ServerHeader is the header with which a sandbox's request to an MCP server
// names the server, by its ID. The gateway removes it from the request.
const ServerHeader = "x-aviary-mcp"

// Path segments of the secrets' URIs.
const (
	providers  = "providers"
	keyPart    = "key"
	headerPart = "headers"
)

// ProviderKey returns the URI of the API key of a model provider, for the
// requests to host.
func ProviderKey(provider uuid.UUID, host sandbox.Host) string {
	return uri(providers, provider, host, keyPart)
}

// ProviderHeader returns the URI of a header of a model provider, for the
// requests to host.
func ProviderHeader(provider uuid.UUID, host sandbox.Host, name string) string {
	return uri(providers, provider, host, headerPart, strings.ToLower(name))
}

// uri returns the URI of a secret for the requests to host. An egress policy
// cannot have a URI with escaped characters, so the names of headers have
// only characters that a URI holds as they are.
func uri(kind string, id uuid.UUID, host sandbox.Host, parts ...string) string {
	return "ate-secret://" + Class + "/default/" + kind + "/" + id.String() + "/" + endpoint(host) + "/" + strings.Join(parts, "/")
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

// Secret reports whether the header has a secret value, which the sandbox
// does not get: a value stored sealed, or kept in a secret store.
func Secret(header store.Header) bool {
	return header.Sealed != nil || header.At != nil
}

// asked is what a secret's URI names: a secret of the provider with the ID.
type asked struct {
	id uuid.UUID
	// endpoint is the scheme, host and port of the requests that the secret
	// goes into.
	endpoint string
	// header is the header's name, lowercase, or empty for an API key.
	header string
}

func parse(address string) (asked, error) {
	at, err := url.Parse(address)
	if err != nil || at.Scheme != "ate-secret" || at.Host != Class {
		return asked{}, fmt.Errorf("%q is not the URI of a secret of %s", address, Class)
	}
	parts := strings.Split(strings.TrimPrefix(at.Path, "/"), "/")
	if len(parts) < 5 || parts[0] != "default" || parts[3] == "" {
		return asked{}, fmt.Errorf("%q is not the URI of a secret of %s", address, Class)
	}
	id, err := uuid.Parse(parts[2])
	if err != nil {
		return asked{}, fmt.Errorf("%q names no ID", address)
	}
	switch {
	case parts[1] == providers && len(parts) == 5 && parts[4] == keyPart:
		return asked{id: id, endpoint: parts[3]}, nil
	case parts[1] == providers && len(parts) == 6 && parts[4] == headerPart && parts[5] != "":
		return asked{id: id, endpoint: parts[3], header: parts[5]}, nil
	}
	return asked{}, fmt.Errorf("%q is not the URI of a secret of %s", address, Class)
}

// Resolver reads the secrets of model providers and MCP servers: those that
// Aviary stores, sealed with the keys of the installation, and those that
// projects keep in their secret stores.
type Resolver struct {
	Store  store.Store
	Keys   *secret.Keys
	Stores *secret.Stores
}

// ErrUnreadable wraps the error of a secret that cannot be read, such as an
// unreachable secret store. The message names the secret but holds none of
// its value.
var ErrUnreadable = errors.New("the secret cannot be read")

// ProviderKey returns the provider's API key, or "" if it has none. in is
// the secret store of the key, if the provider keeps it in one.
func (r *Resolver) ProviderKey(ctx context.Context, provider store.Provider, in *store.SecretStore) (string, error) {
	switch {
	case provider.APIKeyAt != nil && in != nil:
		return r.read(ctx, *in, *provider.APIKeyAt, "the model provider's API key")
	case provider.APIKeyAt != nil:
		return "", fmt.Errorf("%w: the secret store of the model provider's API key is not in the project", ErrUnreadable)
	case provider.APIKey != nil:
		key, err := r.Keys.Open(provider.APIKey, store.ProviderKeyPlace(provider.ID))
		if err != nil {
			slog.ErrorContext(ctx, "decrypt provider API key", "provider", provider.ID, "error", err)
			return "", fmt.Errorf("%w: cannot decrypt the model provider's API key", ErrUnreadable)
		}
		return key, nil
	}
	return "", nil
}

// Header returns the value of a header of one of the project's endpoints: its
// plain value, its stored secret sealed for place, or its secret from one of
// the project's secret stores. what names the header in errors.
func (r *Resolver) Header(ctx context.Context, projectID uuid.UUID, header store.Header, place, what string) (string, error) {
	switch {
	case header.At != nil:
		in, err := r.Store.SecretStore(ctx, header.At.Store)
		switch {
		case errors.Is(err, store.ErrNotFound) || (err == nil && in.ProjectID != projectID):
			return "", fmt.Errorf("%w: the secret store of %s is not in the project", ErrUnreadable, what)
		case err != nil:
			return "", err
		}
		value, err := r.read(ctx, in, *header.At, what)
		if err != nil {
			return "", err
		}
		// A secret that a store holds may end with a line break.
		if value = strings.TrimSpace(value); value == "" || !httpguts.ValidHeaderFieldValue(value) {
			return "", fmt.Errorf("%w: the secret of %s in its secret store is not the value of an HTTP header", ErrUnreadable, what)
		}
		return value, nil
	case header.Sealed != nil:
		value, err := r.Keys.Open(header.Sealed, place)
		if err != nil {
			slog.ErrorContext(ctx, "decrypt the secret of a header", "place", place, "error", err)
			return "", fmt.Errorf("%w: cannot decrypt %s", ErrUnreadable, what)
		}
		return value, nil
	}
	return header.Value, nil
}

// read returns a secret from a secret store. what names the secret.
func (r *Resolver) read(ctx context.Context, in store.SecretStore, at store.SecretReference, what string) (string, error) {
	credential, err := r.Keys.Open(in.Credential, store.SecretStoreCredentialPlace(in.ID))
	if err != nil {
		slog.ErrorContext(ctx, "decrypt secret store credential", "store", in.ID, "error", err)
		return "", fmt.Errorf("%w: cannot decrypt the credential of the secret store of %s", ErrUnreadable, what)
	}
	value, err := r.Stores.Read(ctx, in, credential, at.Path, at.Key)
	if err != nil {
		slog.WarnContext(ctx, "read a secret from its secret store", "secret", what, "store", in.ID, "error", err)
		return "", fmt.Errorf("%w: cannot read %s from its secret store: %w", ErrUnreadable, what, err)
	}
	return value, nil
}

// Service gives the egress gateway the secrets that sandboxes' requests ask
// for. It gives a secret only to the sandbox of a session with a running
// turn, only a secret of the turn's model provider or of an MCP server that
// is on in the session, and only while that provider's or server's URL is at
// the endpoint of the request.
type Service struct {
	credprovider.UnimplementedCredentialProviderServer
	resolver *Resolver
	// atespace holds the sandboxes.
	atespace string
	// localhost, if not empty, is the host that sandboxes reach in place of
	// a local host.
	localhost string
}

// New returns the service for the sandboxes of the atespace. localhost, if
// not empty, is the host that sandboxes reach in place of a local host.
func New(resolver *Resolver, atespace, localhost string) *Service {
	return &Service{resolver: resolver, atespace: atespace, localhost: localhost}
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

// session returns the session whose sandbox has the actor's SPIFFE ID,
// spiffe://substrate-actor.local/actor/<atespace>/session-<ID>.
func (s *Service) session(actor string) (uuid.UUID, bool) {
	at, err := url.Parse(actor)
	if err != nil || at.Scheme != "spiffe" || at.Host != actorDomain {
		return uuid.Nil, false
	}
	name, found := strings.CutPrefix(at.Path, "/actor/"+s.atespace+"/session-")
	if !found {
		return uuid.Nil, false
	}
	session, err := uuid.Parse(name)
	return session, err == nil
}

// FetchSecret returns the secret that the URI names, for the actor's sandbox.
// It logs every secret that it gives, with the turn and the user that the
// request comes from.
func (s *Service) FetchSecret(ctx context.Context, request *credprovider.FetchSecretRequest) (*credprovider.FetchSecretResponse, error) {
	sessionID, known := s.session(request.GetActorSpiffeId())
	if !known {
		return nil, status.Error(codes.PermissionDenied, "the actor is not the sandbox of a session")
	}
	what, err := parse(request.GetUri())
	if err != nil {
		return nil, status.Error(codes.NotFound, err.Error())
	}
	origin, log, err := s.turn(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if what.id != origin.Provider.ID {
		return nil, status.Error(codes.PermissionDenied, "the model provider is not that of the turn's agent")
	}
	if !s.at(origin.Provider.URL, what.endpoint) {
		return nil, status.Error(codes.PermissionDenied, "the secret is for another endpoint than the model provider's")
	}
	value, err := s.providerSecret(ctx, origin, what.header)
	if err != nil {
		return nil, err
	}
	header := what.header
	if header == "" {
		header = "authorization"
	}
	log.InfoContext(ctx, "secret put into a request of a sandbox", "provider", what.id, "header", header)
	return &credprovider.FetchSecretResponse{OpaqueBytes: []byte(value)}, nil
}

// turn returns the running turn of the session, and a logger that names it.
func (s *Service) turn(ctx context.Context, sessionID uuid.UUID) (store.Origin, *slog.Logger, error) {
	origin, err := s.resolver.Store.SessionTurn(ctx, sessionID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return store.Origin{}, nil, status.Error(codes.PermissionDenied, "no turn runs in the session")
	case err != nil:
		return store.Origin{}, nil, failed(ctx, "look up the running turn of a session", err)
	}
	log := slog.With("turn", origin.TurnID, "session", origin.SessionID, "agent", origin.AgentID, "project", origin.ProjectID)
	if origin.UserID != uuid.Nil {
		log = log.With("user", origin.UserID, "subject", origin.Subject)
		if origin.Username != "" {
			log = log.With("username", origin.Username)
		}
	}
	return origin, log, nil
}

// providerSecret returns the API key of the turn's provider, or the value of
// the provider's header called name.
func (s *Service) providerSecret(ctx context.Context, origin store.Origin, name string) (string, error) {
	provider := origin.Provider
	if name == "" {
		key, err := s.resolver.ProviderKey(ctx, provider, origin.SecretStore)
		if err != nil {
			return "", unreadable(ctx, err)
		}
		if key == "" {
			return "", status.Error(codes.NotFound, "the model provider has no API key")
		}
		return key, nil
	}
	i := slices.IndexFunc(provider.Headers, func(header store.Header) bool { return strings.EqualFold(header.Name, name) })
	if i < 0 {
		return "", status.Error(codes.NotFound, "the model provider has no such header")
	}
	header := provider.Headers[i]
	value, err := s.resolver.Header(ctx, provider.ProjectID, header, store.ProviderHeaderPlace(provider.ID, header.Name), "the model provider's header "+header.Name)
	if err != nil {
		return "", unreadable(ctx, err)
	}
	return value, nil
}

// Header is a header of a request, with its value.
type Header struct {
	Name, Value string
}

// McpHeaders returns the headers of the MCP server, secrets and all, for a
// request of the session's sandbox to the host. A turn must run in the
// session, the session must have the server on, and the server's URL must be
// at the host. It logs every secret that it gives, with the turn and the user
// that the request comes from.
func (s *Service) McpHeaders(ctx context.Context, sessionID, serverID uuid.UUID, to sandbox.Host) ([]Header, error) {
	origin, log, err := s.turn(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	on, err := s.resolver.Store.SessionMcpServers(ctx, []uuid.UUID{origin.SessionID})
	if err != nil {
		return nil, failed(ctx, "look up the MCP servers of a session", err)
	}
	if !slices.Contains(on[origin.SessionID], serverID) {
		return nil, status.Error(codes.PermissionDenied, "the MCP server is not on in the session")
	}
	server, err := s.resolver.Store.McpServer(ctx, serverID)
	switch {
	case errors.Is(err, store.ErrNotFound) || (err == nil && server.ProjectID != origin.ProjectID):
		return nil, status.Error(codes.NotFound, "no such MCP server")
	case err != nil:
		return nil, failed(ctx, "look up an MCP server", err)
	}
	if !s.at(server.URL, endpoint(to)) {
		return nil, status.Error(codes.PermissionDenied, "the request is for another endpoint than the MCP server's")
	}
	headers := make([]Header, 0, len(server.Headers))
	for _, header := range server.Headers {
		value, err := s.resolver.Header(ctx, server.ProjectID, header, store.McpServerHeaderPlace(server.ID, header.Name), "the MCP server's header "+header.Name)
		if err != nil {
			return nil, unreadable(ctx, err)
		}
		headers = append(headers, Header{Name: strings.ToLower(header.Name), Value: value})
	}
	for _, header := range server.Headers {
		if Secret(header) {
			log.InfoContext(ctx, "secret put into a request of a sandbox", "mcp_server", server.ID, "header", strings.ToLower(header.Name))
		}
	}
	return headers, nil
}

// unreadable returns the error of a secret that cannot be read now, which the
// gateway may ask for again.
func unreadable(ctx context.Context, err error) error {
	if errors.Is(err, ErrUnreadable) {
		return status.Error(codes.Unavailable, err.Error())
	}
	return failed(ctx, "read a secret", err)
}

// failed returns the error of a call that failed on the Supervisor's side.
func failed(ctx context.Context, doing string, err error) error {
	if ctx.Err() != nil {
		return status.FromContextError(ctx.Err()).Err()
	}
	slog.ErrorContext(ctx, doing, "error", err)
	return status.Error(codes.Unavailable, "internal error")
}
