package gateway

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/netip"
	"strings"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	extprocv3 "github.com/envoyproxy/go-control-plane/envoy/service/ext_proc/v3"
	typev3 "github.com/envoyproxy/go-control-plane/envoy/type/v3"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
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

// SandboxHeader is set on every request from a sandbox that the gateway reads,
// whatever its host, and replaces any value that the sandbox sent. The API
// tells the requests of agents from those of other callers by it.
const SandboxHeader = "x-aviary-sandbox"

// Process answers each request's headers with the request's origin as
// dynamic metadata: the sandbox's session, the session's agent and the
// agent's space, and the turn that runs in the session with its sender. A
// request that names an MCP server gets the server's headers if the server is
// on in a turn that runs, and every request that the gateway reads gets
// SandboxHeader. An error refuses the request.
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
		id, sessionID, known := s.sandboxOf(attribute(request, actorAttribute))
		if !known {
			return errNotTheSandbox
		}
		metadata, err := s.origin(stream.Context(), id, sessionID)
		if err != nil {
			return err
		}
		answer := &extprocv3.ProcessingResponse{
			Response:        &extprocv3.ProcessingResponse_RequestHeaders{RequestHeaders: &extprocv3.HeadersResponse{}},
			DynamicMetadata: metadata,
		}
		if named := header(request, ServerHeader); named != "" {
			if err := s.mcp(stream.Context(), request, id, sessionID, named, answer); err != nil {
				return err
			}
		}
		if chain := attribute(request, chainAttribute); chain == mitmChain || chain == cleartextChain {
			mark(answer)
		}
		if err := stream.Send(answer); err != nil {
			return err
		}
	}
}

// mcp answers a request that names an MCP server: it replaces the name with
// the server's headers, which are none while the server is not on in a turn
// that runs, or refuses the request with the reason. A request on a leg that
// does not read requests is left as it is.
func (s *Service) mcp(ctx context.Context, request *extprocv3.ProcessingRequest, id string, sessionID uuid.UUID, named string, answer *extprocv3.ProcessingResponse) error {
	to, read, err := destination(request)
	if !read {
		return err
	}
	serverID, err := uuid.Parse(named)
	if err != nil {
		refuse(ctx, answer, typev3.StatusCode_Forbidden, sessionID, named, ServerHeader+" does not name an MCP server")
		return nil
	}
	headers, err := s.mcpHeaders(ctx, id, sessionID, serverID, to)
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
			Header:       &corev3.HeaderValue{Key: header.Name, RawValue: []byte(header.Plain)},
			AppendAction: corev3.HeaderValueOption_OVERWRITE_IF_EXISTS_OR_ADD,
		})
	}
	answer.Response = &extprocv3.ProcessingResponse_RequestHeaders{RequestHeaders: &extprocv3.HeadersResponse{
		Response: &extprocv3.CommonResponse{HeaderMutation: &extprocv3.HeaderMutation{SetHeaders: set, RemoveHeaders: []string{ServerHeader}}},
	}}
	return nil
}

// mark sets SandboxHeader on the request, unless the answer refuses it.
func mark(answer *extprocv3.ProcessingResponse) {
	headers, continues := answer.Response.(*extprocv3.ProcessingResponse_RequestHeaders)
	if !continues {
		return
	}
	if headers.RequestHeaders.Response == nil {
		headers.RequestHeaders.Response = &extprocv3.CommonResponse{}
	}
	common := headers.RequestHeaders.Response
	if common.HeaderMutation == nil {
		common.HeaderMutation = &extprocv3.HeaderMutation{}
	}
	common.HeaderMutation.SetHeaders = append(common.HeaderMutation.SetHeaders, &corev3.HeaderValueOption{
		Header:       &corev3.HeaderValue{Key: SandboxHeader, RawValue: []byte("1")},
		AppendAction: corev3.HeaderValueOption_OVERWRITE_IF_EXISTS_OR_ADD,
	})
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
// sandbox, which has the ID. It names no turn, and no person, while none runs
// or while a person's command uses the sandbox, since the requests may then
// be the command's.
func (s *Service) origin(ctx context.Context, id string, sessionID uuid.UUID) (*structpb.Struct, error) {
	release, err := s.store.SandboxRequest(ctx, sessionID)
	if err != nil {
		return nil, failed(ctx, "admit gateway lookup", err)
	}
	origin, held, err := s.store.SandboxOrigin(ctx, sessionID)
	release()
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, errNotTheSandbox
	case err != nil:
		return nil, failed(ctx, "look up whose a session's sandbox is", err)
	case origin.Sandbox != id:
		return nil, errNotTheSandbox
	}
	fields := map[string]any{"session": sessionID.String(), "agent": origin.AgentID.String(), "space": origin.Space}
	if origin.TurnID != uuid.Nil && !held {
		fields["turn"] = origin.TurnID.String()
		if !origin.Sender.IsZero() {
			fields["user"], fields["issuer"] = origin.Sender.Subject, origin.Sender.Issuer
		}
	}
	values, err := structpb.NewStruct(fields)
	if err != nil {
		return nil, err
	}
	return &structpb.Struct{Fields: map[string]*structpb.Value{Namespace: structpb.NewStructValue(values)}}, nil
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
