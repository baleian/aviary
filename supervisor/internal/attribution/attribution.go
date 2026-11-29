// Package attribution tells Agent Substrate's egress gateway whom a sandbox's
// connections and requests are for: the turn, the session, its agent and
// project, and the user who sent the turn's message. The gateway asks as an
// external processor when a sandbox opens a connection and again for each
// request that it reads, and writes the answer into its access log lines.
//
// A request that the gateway reads may name an MCP server in
// [credentials.ServerHeader]. The answer puts the server's headers into it,
// or refuses it.
package attribution

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/netip"
	"net/url"
	"strings"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	extprocv3 "github.com/envoyproxy/go-control-plane/envoy/service/ext_proc/v3"
	typev3 "github.com/envoyproxy/go-control-plane/envoy/type/v3"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	"aviary/supervisor/internal/credentials"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/store"
)

// Namespace is the namespace of the dynamic metadata in the answers to the
// gateway.
const Namespace = "aviary"

// The request attributes that the gateway sends: the SPIFFE ID with which it
// authenticated the sandbox, the name of the leg's filter chain, and the
// address and port that the sandbox dialed.
const (
	actorAttribute     = "filter_state['dev.ate.actor.identity']"
	chainAttribute     = "xds.filter_chain_name"
	authorityAttribute = "filter_state['dev.ate.connect.authority']"
)

// The filter chains of the legs that read requests: HTTPS that the gateway
// terminates, and plain HTTP.
const (
	mitmChain      = "egress_tls_mitm"
	cleartextChain = "egress_cleartext"
)

// decided is the namespace of the gateway's metadata whose field "host" is
// the host name on which the gateway decided a request, and dials it.
const decided = "dev.ate.egress"

// McpHeaders gives the headers of an MCP server for a request of a session's
// sandbox to a host. Its errors are gRPC statuses: PermissionDenied and
// NotFound refuse the request, and Unavailable means that it may succeed
// later.
type McpHeaders interface {
	McpHeaders(ctx context.Context, sessionID, serverID uuid.UUID, to sandbox.Host) ([]credentials.Header, error)
}

// Service answers the egress gateway for the sandboxes of an atespace.
type Service struct {
	extprocv3.UnimplementedExternalProcessorServer
	store    store.Store
	atespace string
	headers  McpHeaders
}

// New returns the service for the sandboxes of the atespace, which takes the
// headers of MCP servers from headers.
func New(st store.Store, atespace string, headers McpHeaders) *Service {
	return &Service{store: st, atespace: atespace, headers: headers}
}

// Process answers each request's headers with the request's origin as
// dynamic metadata. The origin is the turn that runs in the sandbox's session
// or, between turns, the last turn that ran. A request that names an MCP
// server gets the server's headers, and others continue unchanged. An error
// refuses the request.
func (s *Service) Process(stream extprocv3.ExternalProcessor_ProcessServer) error {
	for {
		request, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if request.GetRequestHeaders() == nil {
			return status.Error(codes.InvalidArgument, "only the headers of a request are processed")
		}
		sessionID, known := s.session(actor(request))
		if !known {
			return status.Error(codes.PermissionDenied, "the actor is not the sandbox of a session")
		}
		metadata, err := s.origin(stream.Context(), sessionID)
		if err != nil {
			return err
		}
		answer := &extprocv3.ProcessingResponse{
			Response:        &extprocv3.ProcessingResponse_RequestHeaders{RequestHeaders: &extprocv3.HeadersResponse{}},
			DynamicMetadata: metadata,
		}
		if named := header(request, credentials.ServerHeader); named != "" {
			if err := s.mcp(stream.Context(), request, sessionID, named, answer); err != nil {
				return err
			}
		}
		if err := stream.Send(answer); err != nil {
			return err
		}
	}
}

// mcp answers a request that names an MCP server: it replaces the name with
// the server's headers, or refuses the request with the reason. A request on
// a leg that does not read requests is left as it is.
func (s *Service) mcp(ctx context.Context, request *extprocv3.ProcessingRequest, sessionID uuid.UUID, named string, answer *extprocv3.ProcessingResponse) error {
	to, read, err := destination(request)
	if !read {
		return err
	}
	serverID, err := uuid.Parse(named)
	if err != nil {
		refuse(ctx, answer, typev3.StatusCode_Forbidden, sessionID, named, credentials.ServerHeader+" does not name an MCP server")
		return nil
	}
	headers, err := s.headers.McpHeaders(ctx, sessionID, serverID, to)
	switch status.Code(err) {
	case codes.OK:
	case codes.PermissionDenied, codes.NotFound:
		refuse(ctx, answer, typev3.StatusCode_Forbidden, sessionID, named, status.Convert(err).Message())
		return nil
	case codes.Unavailable:
		refuse(ctx, answer, typev3.StatusCode_ServiceUnavailable, sessionID, named, status.Convert(err).Message())
		return nil
	default:
		return err
	}
	set := make([]*corev3.HeaderValueOption, 0, len(headers))
	for _, header := range headers {
		set = append(set, &corev3.HeaderValueOption{
			Header:       &corev3.HeaderValue{Key: header.Name, RawValue: []byte(header.Value)},
			AppendAction: corev3.HeaderValueOption_OVERWRITE_IF_EXISTS_OR_ADD,
		})
	}
	answer.Response = &extprocv3.ProcessingResponse_RequestHeaders{RequestHeaders: &extprocv3.HeadersResponse{
		Response: &extprocv3.CommonResponse{HeaderMutation: &extprocv3.HeaderMutation{SetHeaders: set, RemoveHeaders: []string{credentials.ServerHeader}}},
	}}
	return nil
}

// refuse makes the answer refuse the request with the HTTP status and the
// reason as its body.
func refuse(ctx context.Context, answer *extprocv3.ProcessingResponse, code typev3.StatusCode, sessionID uuid.UUID, named, reason string) {
	slog.WarnContext(ctx, "request to an MCP server refused", "session", sessionID, "mcp_server", named, "reason", reason)
	answer.Response = &extprocv3.ProcessingResponse_ImmediateResponse{ImmediateResponse: &extprocv3.ImmediateResponse{
		Status:  &typev3.HttpStatus{Code: code},
		Body:    []byte(reason + "\n"),
		Details: "aviary_mcp_refused",
	}}
}

// destination returns where the gateway sends a request that it reads: the
// host on which it decided the request, at the port that the sandbox
// dialed. read is false on the other legs.
func destination(request *extprocv3.ProcessingRequest) (to sandbox.Host, read bool, err error) {
	switch attribute(request, chainAttribute) {
	case mitmChain:
		to.TLS = true
	case cleartextChain:
	default:
		return sandbox.Host{}, false, nil
	}
	to.Name = request.GetMetadataContext().GetFilterMetadata()[decided].GetFields()["host"].GetStringValue()
	dialed, err := netip.ParseAddrPort(attribute(request, authorityAttribute))
	if to.Name == "" || err != nil {
		return sandbox.Host{}, true, status.Error(codes.InvalidArgument, "the gateway did not send the host of the request and the port that the sandbox dialed")
	}
	to.Port = int(dialed.Port())
	return to, true, nil
}

// origin returns the dynamic metadata for the requests of the session's
// sandbox.
func (s *Service) origin(ctx context.Context, sessionID uuid.UUID) (*structpb.Struct, error) {
	fields := map[string]any{"session": sessionID.String()}
	origin, err := s.store.LastTurn(ctx, sessionID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		// A sandbox connects out only once its runner has a turn, so this
		// happens only if the session's records are gone.
	case err != nil:
		if ctx.Err() != nil {
			return nil, status.FromContextError(ctx.Err()).Err()
		}
		slog.ErrorContext(ctx, "look up the last turn of a session", "session", sessionID, "error", err)
		return nil, status.Error(codes.Unavailable, "internal error")
	default:
		fields["turn"] = origin.TurnID.String()
		fields["agent"] = origin.AgentID.String()
		fields["project"] = origin.ProjectID.String()
		if origin.UserID != uuid.Nil {
			fields["user"] = origin.UserID.String()
			fields["subject"] = origin.Subject
			if origin.Username != "" {
				fields["username"] = origin.Username
			}
		}
	}
	values, err := structpb.NewStruct(fields)
	if err != nil {
		return nil, err
	}
	return &structpb.Struct{Fields: map[string]*structpb.Value{Namespace: structpb.NewStructValue(values)}}, nil
}

// actorDomain is the trust domain of actors' SPIFFE IDs.
const actorDomain = "substrate-actor.local"

// session returns the session whose sandbox has the actor's SPIFFE ID,
// spiffe://substrate-actor.local/<kind>/<atespace>/session-<ID>. The kind is
// worker-for-actor for the certificate of the actor's tunnel, and actor
// otherwise.
func (s *Service) session(actor string) (uuid.UUID, bool) {
	at, err := url.Parse(actor)
	if err != nil || at.Scheme != "spiffe" || at.Host != actorDomain {
		return uuid.Nil, false
	}
	for _, kind := range []string{"worker-for-actor", "actor"} {
		if name, found := strings.CutPrefix(at.Path, "/"+kind+"/"+s.atespace+"/session-"); found {
			session, err := uuid.Parse(name)
			return session, err == nil
		}
	}
	return uuid.Nil, false
}

// actor returns the SPIFFE ID of the request's actor, or "" if the gateway
// did not send it.
func actor(request *extprocv3.ProcessingRequest) string {
	return attribute(request, actorAttribute)
}

// attribute returns the request attribute that the gateway sent, or "".
func attribute(request *extprocv3.ProcessingRequest, name string) string {
	for _, attributes := range request.GetAttributes() {
		if value, found := attributes.GetFields()[name]; found {
			return value.GetStringValue()
		}
	}
	return ""
}

// header returns the value of the request's header, or "".
func header(request *extprocv3.ProcessingRequest, name string) string {
	for _, sent := range request.GetRequestHeaders().GetHeaders().GetHeaders() {
		if strings.EqualFold(sent.GetKey(), name) {
			if raw := sent.GetRawValue(); raw != nil {
				return string(raw)
			}
			return sent.GetValue()
		}
	}
	return ""
}
