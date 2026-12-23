package gateway

import (
	"context"
	"io"
	"maps"
	"slices"
	"testing"
	"time"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	extprocv3 "github.com/envoyproxy/go-control-plane/envoy/service/ext_proc/v3"
	typev3 "github.com/envoyproxy/go-control-plane/envoy/type/v3"
	"github.com/google/uuid"
	credprovider "go.ate.dev/substrate/api/credprovider/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/secret"
	"aviary/supervisor/internal/secret/secrettest"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
)

var ctx = context.Background()

// installation is a Supervisor's service with an agent whose session has a
// turn in the queue.
type installation struct {
	*Service
	t        *testing.T
	store    *store.Store
	database string
	provider store.Provider
	// used is an MCP server of the agent, and unused one that it does not
	// use.
	used, unused store.McpServer
	agent        store.Agent
	session      uuid.UUID
	turn         uuid.UUID
	writer       uuid.UUID
	// keys seal the provider's key and the servers' authorization headers.
	keys *secret.Keys
	// tokens holds the tokens of the turns' senders.
	tokens tokens
}

// tokens holds the sealed tokens of the turns' senders, as the event log
// does.
type tokens map[store.Person][]byte

func (t tokens) Token(_ context.Context, person store.Person) ([]byte, bool, error) {
	token, found := t[person]
	return token, found, nil
}

func install(t *testing.T) *installation {
	t.Helper()
	database := storetest.New(t)
	st := storetest.Open(t, database)
	keys, held := secrettest.Keys(t), tokens{}
	in := &installation{
		Service: New(st, "aviary", "host.example.com", Sources{Keys: keys, Tokens: held}),
		t:       t, store: st, database: database, turn: uuid.New(), keys: keys, tokens: held,
	}
	provider := store.Provider{
		ID: uuid.New(), Name: "Example", URL: "https://api.example.com/v1",
		Headers: []store.Header{{Name: "x-team", Credential: store.Credential{Plain: "birds"}}},
	}
	provider.APIKey = secrettest.Sealed(t, keys, "sk-1", provider.KeyPlace())
	var err error
	if in.provider, err = st.CreateProvider(ctx, provider); err != nil {
		t.Fatal(err)
	}
	for name, server := range map[string]*store.McpServer{"used": &in.used, "unused": &in.unused} {
		made := store.McpServer{ID: uuid.New(), Name: name, Transport: store.TransportHTTP, URL: "https://mcp.example.com/" + name}
		made.Headers = []store.Header{
			{Name: "authorization", Credential: secrettest.Sealed(t, keys, "Bearer "+name, made.HeaderPlace("authorization"))},
			{Name: "x-org", Credential: store.Credential{Plain: "aviary"}},
		}
		if *server, err = st.CreateMcpServer(ctx, made); err != nil {
			t.Fatal(err)
		}
	}
	in.agent, err = st.CreateAgent(ctx, store.Agent{
		Name: "an agent", Harness: "opencode", Provider: in.provider.ID, Model: "a-model", McpServers: []uuid.UUID{in.used.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	session, _, _, err := st.CreateSession(ctx, in.agent.ID, in.turn, nil, 0, nil, store.Person{Issuer: "https://idp.example.com", Subject: "alice"}, "")
	if err != nil {
		t.Fatal(err)
	}
	in.session = session.ID
	if _, err := st.SetSandbox(ctx, session.ID, "session-"+session.ID.String(), "uid"); err != nil {
		t.Fatal(err)
	}
	return in
}

func (in *installation) prepare() store.TurnCheckpoint {
	in.t.Helper()
	if got := storetest.Dispatch(in.t, in.store); got.TurnID != in.turn {
		in.t.Fatalf("dispatched %s, want %s", got.TurnID, in.turn)
	}
	turn, err := in.store.FollowTurn(ctx, in.turn)
	if err != nil {
		in.t.Fatal(err)
	}
	in.writer = uuid.New()
	claimed, err := in.store.ClaimTurnWriter(ctx, turn.Checkpoint, in.writer)
	if err != nil {
		in.t.Fatal(err)
	}
	return claimed
}

func (in *installation) grant() store.Grant {
	return store.Grant{SessionID: in.session, Sandbox: "session-" + in.session.String(), SandboxUID: "uid", ExecutionID: uuid.New()}
}

func (in *installation) finish(outcome store.Outcome) {
	in.t.Helper()
	turn, err := in.store.FollowTurn(ctx, in.turn)
	if err != nil {
		in.t.Fatal(err)
	}
	if _, err := in.store.FinishTurnRecord(ctx, in.writer, turn.Checkpoint, nil, outcome); err != nil {
		in.t.Fatal(err)
	}
}

func (in *installation) run() {
	in.t.Helper()
	from := in.prepare()
	if _, err := in.store.GrantTurn(ctx, in.writer, from, in.grant(), time.Minute); err != nil {
		in.t.Fatal(err)
	}
}

func (in *installation) next() {
	in.t.Helper()
	session, err := in.store.Session(ctx, in.session)
	if err != nil {
		in.t.Fatal(err)
	}
	in.turn = uuid.New()
	if _, _, err := in.store.CreateTurn(ctx, in.turn, in.session, nil, session.Owner, "", 0); err != nil {
		in.t.Fatal(err)
	}
	in.run()
}

// actor returns the SPIFFE ID of the session's sandbox.
func (in *installation) actor() string {
	return "spiffe://substrate-actor.local/actor/aviary/session-" + in.session.String()
}

// fetch asks for the value that the URI names, as the gateway does for the
// session's sandbox.
func (in *installation) fetch(uri string) (string, error) {
	answer, err := in.FetchSecret(ctx, &credprovider.FetchSecretRequest{Uri: uri, ActorSpiffeId: in.actor()})
	return string(answer.GetOpaqueBytes()), err
}

func TestProviderAccessFollowsStartAuthorization(t *testing.T) {
	t.Parallel()
	in := install(t)
	from := in.prepare()
	key := ProviderKey(in.provider.ID, sandbox.Host{TLS: true, Name: "api.example.com", Port: 443})
	denied := func(when string) {
		t.Helper()
		if _, err := in.fetch(key); status.Code(err) != codes.PermissionDenied {
			t.Errorf("%s: provider key: %v, want PermissionDenied", when, err)
		}
	}
	denied("during preparation")
	_, err := in.store.GrantTurn(ctx, in.writer, from, in.grant(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if value, err := in.fetch(key); err != nil || value != "sk-1" {
		t.Fatalf("provider key before harness readiness: %q, %v", value, err)
	}
	if _, _, err := in.store.CancelTurn(ctx, in.turn, store.Person{}, ""); err != nil {
		t.Fatal(err)
	}
	denied("after cancellation")
}

func TestProviderLookupBeforeParentRunning(t *testing.T) {
	t.Parallel()
	in := install(t)
	in.run()
	in.finish(store.Outcome{StopReason: "end_turn"})
	// Only the follow-up window remains after a terminal exits.
	storetest.Exec(t, in.database, `insert into session_receivers
		(session_id, sandbox_uid, stream_id, harness_id, turn_id, tail_until)
		values ($1, 'uid', $2, $3, $4, now() + interval '2 seconds')`, in.session, uuid.New(), uuid.New(), in.turn)
	key := ProviderKey(in.provider.ID, sandbox.Host{TLS: true, Name: "api.example.com", Port: 443})
	if value, err := in.fetch(key); err != nil || value != "sk-1" {
		t.Fatal("follow-up model request", err)
	}
	storetest.Exec(t, in.database, "update session_receivers set tail_until=now()")
	if r, err := in.store.Receiver(ctx, in.session); err != nil || r.Retirable || r.Busy {
		t.Fatal("expected a pending model response", r, err)
	}
	if value, err := in.fetch(key); err != nil || value != "sk-1" {
		t.Fatal("refused a retry of the model request", err)
	}
	storetest.Exec(t, in.database, "update session_receivers set model_until=now()")
	if _, err := in.fetch(key); status.Code(err) != codes.PermissionDenied {
		t.Fatal("provider access outlived the model wait", err)
	}
}

func TestFetchSecret(t *testing.T) {
	t.Parallel()
	in := install(t)
	at := sandbox.Host{TLS: true, Name: "api.example.com", Port: 443}
	key, team := ProviderKey(in.provider.ID, at), ProviderHeader(in.provider.ID, at, "X-Team")

	// Nothing is given before the turn runs.
	if _, err := in.fetch(key); status.Code(err) != codes.PermissionDenied {
		t.Errorf("the key while the turn is queued: %v, want PermissionDenied", err)
	}
	in.run()
	if value, err := in.fetch(key); err != nil || value != "sk-1" {
		t.Errorf("the key = %q, %v", value, err)
	}
	if value, err := in.fetch(team); err != nil || value != "birds" {
		t.Errorf("the header = %q, %v", value, err)
	}

	other, err := in.store.CreateProvider(ctx, store.Provider{Name: "Other", URL: "https://api.example.com/v1", APIKey: store.Credential{Plain: "sk-2"}})
	if err != nil {
		t.Fatal(err)
	}
	for name, test := range map[string]struct {
		uri  string
		code codes.Code
	}{
		"another provider":        {ProviderKey(other.ID, at), codes.PermissionDenied},
		"another host":            {ProviderKey(in.provider.ID, sandbox.Host{TLS: true, Name: "evil.example.com", Port: 443}), codes.PermissionDenied},
		"another port":            {ProviderKey(in.provider.ID, sandbox.Host{TLS: true, Name: "api.example.com", Port: 8443}), codes.PermissionDenied},
		"without TLS":             {ProviderKey(in.provider.ID, sandbox.Host{Name: "api.example.com", Port: 443}), codes.PermissionDenied},
		"a header that it lacks":  {ProviderHeader(in.provider.ID, at, "x-none"), codes.NotFound},
		"what is no value's URI":  {"ate-secret://k8s.io/default/secrets/x", codes.NotFound},
		"an MCP server's headers": {"ate-secret://aviary.io/default/mcp-servers/" + in.used.ID.String() + "/https:mcp.example.com:443/headers/authorization", codes.NotFound},
	} {
		if value, err := in.fetch(test.uri); status.Code(err) != test.code || value != "" {
			t.Errorf("%s: %q, %v, want %s", name, value, err, test.code)
		}
	}
	for _, actor := range []string{
		"spiffe://substrate-actor.local/actor/other/session-" + in.session.String(),
		"spiffe://substrate-actor.local/actor/aviary/session-" + uuid.NewString(),
		"spiffe://cluster.local/ns/ate-system/sa/atenet-egress",
	} {
		_, err := in.FetchSecret(ctx, &credprovider.FetchSecretRequest{Uri: key, ActorSpiffeId: actor})
		if status.Code(err) != codes.PermissionDenied {
			t.Errorf("the key for %s: %v, want PermissionDenied", actor, err)
		}
	}

	// A provider that moved gives its key only to requests to its new URL.
	moved := in.provider
	moved.URL, moved.APIKey, moved.Headers = "https://new.example.com/v1", store.Credential{}, nil
	if moved, err = in.store.ReplaceProvider(ctx, moved); err != nil {
		t.Fatal(err)
	}
	if _, err := in.fetch(key); status.Code(err) != codes.PermissionDenied {
		t.Errorf("the key for the provider's old URL: %v, want PermissionDenied", err)
	}
	if _, err := in.fetch(ProviderKey(in.provider.ID, sandbox.Host{TLS: true, Name: "new.example.com", Port: 443})); status.Code(err) != codes.NotFound {
		t.Errorf("the key of a provider without one: %v, want NotFound", err)
	}

	// A sealed value opens only for the place where it was sealed.
	misplaced := moved
	misplaced.APIKey = secrettest.Sealed(t, in.keys, "sk-1", other.KeyPlace())
	if _, err := in.store.ReplaceProvider(ctx, misplaced); err != nil {
		t.Fatal(err)
	}
	if _, err := in.fetch(ProviderKey(in.provider.ID, sandbox.Host{TLS: true, Name: "new.example.com", Port: 443})); status.Code(err) != codes.Unavailable {
		t.Errorf("a key that was sealed for another provider: %v, want Unavailable", err)
	}

	// Nothing is given once the turn has ended.
	in.finish(store.Outcome{Failure: store.Failure{Reason: store.FailureRunner}})
	if _, err := in.fetch(key); status.Code(err) != codes.PermissionDenied {
		t.Errorf("the key after the turn ended: %v, want PermissionDenied", err)
	}
}

// asking is the stream of an external processor with one request.
type asking struct {
	grpc.ServerStream
	request *extprocv3.ProcessingRequest
	answers []*extprocv3.ProcessingResponse
}

func (a *asking) Context() context.Context { return ctx }

func (a *asking) Recv() (*extprocv3.ProcessingRequest, error) {
	if a.request == nil {
		return nil, io.EOF
	}
	request := a.request
	a.request = nil
	return request, nil
}

func (a *asking) Send(answer *extprocv3.ProcessingResponse) error {
	a.answers = append(a.answers, answer)
	return nil
}

// request is a request of a sandbox as the gateway tells it: on a leg, to a
// host that the sandbox dialed at a port, with headers.
type request struct {
	actor, chain, host string
	port               string
	headers            map[string]string
}

// process has the service answer the request, and returns its answer.
func (in *installation) process(asked request) (*extprocv3.ProcessingResponse, error) {
	in.t.Helper()
	attributes, err := structpb.NewStruct(map[string]any{
		actorAttribute: asked.actor, chainAttribute: asked.chain, authorityAttribute: "10.0.0.7:" + asked.port,
	})
	if err != nil {
		in.t.Fatal(err)
	}
	decision, err := structpb.NewStruct(map[string]any{"host": asked.host})
	if err != nil {
		in.t.Fatal(err)
	}
	var headers []*corev3.HeaderValue
	for name, value := range asked.headers {
		headers = append(headers, &corev3.HeaderValue{Key: name, RawValue: []byte(value)})
	}
	stream := &asking{request: &extprocv3.ProcessingRequest{
		Request:         &extprocv3.ProcessingRequest_RequestHeaders{RequestHeaders: &extprocv3.HttpHeaders{Headers: &corev3.HeaderMap{Headers: headers}}},
		Attributes:      map[string]*structpb.Struct{"envoy.filters.http.ext_proc": attributes},
		MetadataContext: &corev3.Metadata{FilterMetadata: map[string]*structpb.Struct{decided: decision}},
	}}
	if err := in.Process(stream); err != nil {
		return nil, err
	}
	if len(stream.answers) != 1 {
		in.t.Fatalf("got %d answers, want one", len(stream.answers))
	}
	return stream.answers[0], nil
}

// origin returns the fields of the answer's dynamic metadata.
func origin(answer *extprocv3.ProcessingResponse) map[string]string {
	fields := map[string]string{}
	for name, value := range answer.GetDynamicMetadata().GetFields()[Namespace].GetStructValue().GetFields() {
		fields[name] = value.GetStringValue()
	}
	return fields
}

// The gateway is told whose a sandbox's connection is: its session, agent and
// space, and the turn that runs with its sender. Between turns, and while a
// person's command uses the sandbox, it names no turn and no person.
func TestOriginOfAConnection(t *testing.T) {
	t.Parallel()
	in := install(t)
	connect := request{actor: in.actor(), chain: "egress_connect", host: "api.example.com", port: "443"}
	answer, err := in.process(connect)
	if err != nil {
		t.Fatal(err)
	}
	session := map[string]string{"session": in.session.String(), "agent": in.agent.ID.String(), "space": "default"}
	if got := origin(answer); !maps.Equal(got, session) {
		t.Errorf("origin before a turn left the queue = %v, want %v", got, session)
	}
	in.run()
	answer, err = in.process(connect)
	if err != nil {
		t.Fatal(err)
	}
	want := maps.Clone(session)
	want["turn"], want["user"], want["issuer"] = in.turn.String(), "alice", "https://idp.example.com"
	if got := origin(answer); !maps.Equal(got, want) {
		t.Errorf("origin = %v, want %v", got, want)
	}
	if answer.GetRequestHeaders().GetResponse() != nil {
		t.Errorf("a request that names no MCP server was changed: %v", answer)
	}
	in.finish(store.Outcome{Failure: store.Failure{Reason: store.FailureRunner}})
	if answer, err = in.process(connect); err != nil || !maps.Equal(origin(answer), session) {
		t.Errorf("origin after the turn ended = %v, %v, want %v", origin(answer), err, session)
	}
	in.next()
	want["turn"] = in.turn.String()
	if answer, err = in.process(connect); err != nil || !maps.Equal(origin(answer), want) {
		t.Errorf("next turn = %v, %v, want %v", origin(answer), err, want)
	}
	if held, err := in.store.UseSandbox(ctx, in.session, "uid", time.Hour); err != nil || !held {
		t.Fatal(err)
	}
	if answer, err = in.process(connect); err != nil || !maps.Equal(origin(answer), session) {
		t.Errorf("origin while a person's command uses the sandbox = %v, %v, want %v", origin(answer), err, session)
	}

	stranger := connect
	stranger.actor = "spiffe://substrate-actor.local/actor/other/session-" + in.session.String()
	if _, err := in.process(stranger); status.Code(err) != codes.PermissionDenied {
		t.Errorf("a connection of another atespace's actor: %v, want PermissionDenied", err)
	}
}

// Every request that the gateway reads is marked as a sandbox's, over any
// value that the sandbox sent. A leg that reads no requests is not changed.
func TestRequestsFromSandboxesAreMarked(t *testing.T) {
	t.Parallel()
	in := install(t)
	in.run()
	for _, chain := range []string{cleartextChain, mitmChain} {
		answer, err := in.process(request{
			actor: in.actor(), chain: chain, host: "aviary-supervisor.aviary.svc.cluster.local", port: "80",
			headers: map[string]string{SandboxHeader: "forged"},
		})
		if err != nil {
			t.Fatal(err)
		}
		set := answer.GetRequestHeaders().GetResponse().GetHeaderMutation().GetSetHeaders()
		if len(set) != 1 || set[0].GetHeader().GetKey() != SandboxHeader || string(set[0].GetHeader().GetRawValue()) != "1" ||
			set[0].GetAppendAction() != corev3.HeaderValueOption_OVERWRITE_IF_EXISTS_OR_ADD {
			t.Errorf("%s: headers set = %v, want only the mark, over the sandbox's", chain, set)
		}
	}
	answer, err := in.process(request{actor: in.actor(), chain: "egress_connect", host: "api.example.com", port: "443"})
	if err != nil || answer.GetRequestHeaders().GetResponse() != nil {
		t.Errorf("a connection = %v, %v, want it unchanged", answer, err)
	}
}

// A request that names an MCP server on in the session's running turn gets
// the server's headers in place of the name, as the session turns servers on
// and off. Any other request that names a server goes out without its
// headers, unless it is for another host than the server's, which is
// refused.
func TestHeadersOfAnMcpServer(t *testing.T) {
	t.Parallel()
	in := install(t)
	to := func(server uuid.UUID) request {
		return request{
			actor: in.actor(), chain: mitmChain, host: "mcp.example.com", port: "443",
			headers: map[string]string{ServerHeader: server.String(), "authorization": Placeholder},
		}
	}
	// given returns the headers that the answer sets, without the sandbox's
	// mark, and checks that it removes the server's name.
	given := func(name string, asked request) map[string]string {
		t.Helper()
		answer, err := in.process(asked)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		mutation := answer.GetRequestHeaders().GetResponse().GetHeaderMutation()
		set := map[string]string{}
		for _, header := range mutation.GetSetHeaders() {
			set[header.GetHeader().GetKey()] = string(header.GetHeader().GetRawValue())
			if header.GetAppendAction() != corev3.HeaderValueOption_OVERWRITE_IF_EXISTS_OR_ADD {
				t.Errorf("%s: the header %s is not set over what the sandbox sent", name, header.GetHeader().GetKey())
			}
		}
		if set[SandboxHeader] != "1" || !slices.Equal(mutation.GetRemoveHeaders(), []string{ServerHeader}) {
			t.Errorf("%s: mutation = %v, want the sandbox's mark and the server's name removed", name, mutation)
		}
		delete(set, SandboxHeader)
		return set
	}
	without := func(name string, asked request) {
		t.Helper()
		if set := given(name, asked); len(set) != 0 {
			t.Errorf("%s: headers set = %v, want none", name, set)
		}
	}
	refused := func(name string, asked request, code typev3.StatusCode) {
		t.Helper()
		answer, err := in.process(asked)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := answer.GetImmediateResponse(); got == nil || got.GetStatus().GetCode() != code {
			t.Errorf("%s: %v, want it refused with %s", name, answer, code)
		}
	}
	without("before the turn runs", to(in.used.ID))
	from := in.prepare()
	without("during preparation", to(in.used.ID))
	if _, err := in.store.GrantTurn(ctx, in.writer, from, in.grant(), time.Minute); err != nil {
		t.Fatal(err)
	}

	if set := given("a server of the agent", to(in.used.ID)); len(set) != 2 || set["authorization"] != "Bearer used" || set["x-org"] != "aviary" {
		t.Errorf("headers set = %v, want the server's two headers", set)
	}
	if answer, err := in.process(to(in.used.ID)); err != nil || origin(answer)["turn"] != in.turn.String() {
		t.Errorf("origin = %v, %v, want the turn", origin(answer), err)
	}
	without("a server that the agent does not use", to(in.unused.ID))
	without("a server that does not exist", to(uuid.New()))
	elsewhere := to(in.used.ID)
	elsewhere.host = "evil.example.com"
	refused("another host", elsewhere, typev3.StatusCode_Forbidden)
	plain := to(in.used.ID)
	plain.chain, plain.port = cleartextChain, "80"
	refused("without TLS", plain, typev3.StatusCode_Forbidden)
	unnamed := to(in.used.ID)
	unnamed.headers[ServerHeader] = "docs"
	refused("a name that is no ID", unnamed, typev3.StatusCode_Forbidden)

	// On a leg that reads no requests, the name changes nothing.
	passing := to(in.used.ID)
	passing.chain = "egress_connect"
	if answer, err := in.process(passing); err != nil || answer.GetImmediateResponse() != nil || answer.GetRequestHeaders().GetResponse() != nil {
		t.Errorf("on a leg that reads no requests: %v, %v, want the request unchanged", answer, err)
	}

	// The session turns a server on, and the agent's off, while the turn
	// runs.
	for server, on := range map[uuid.UUID]bool{in.unused.ID: true, in.used.ID: false} {
		if err := in.store.SetSessionMcpServer(ctx, in.session, server, on); err != nil {
			t.Fatal(err)
		}
	}
	if set := given("a server that the session turned on", to(in.unused.ID)); set["authorization"] != "Bearer unused" {
		t.Errorf("headers set = %v, want those of the server that the session turned on", set)
	}
	without("a server that the session turned off", to(in.used.ID))
	if _, _, err := in.store.CancelTurn(ctx, in.turn, store.Person{}, ""); err != nil {
		t.Fatal(err)
	}
	without("after cancellation", to(in.unused.ID))
	in.finish(store.Outcome{Failure: store.Failure{Reason: store.FailureRunner}})
	without("after the turn ended", to(in.unused.ID))
}

// An endpoint of a user's token gets the token of the turn's sender, while it
// has not expired, in place of a key of its own.
func TestUserTokens(t *testing.T) {
	t.Parallel()
	in := install(t)
	in.run()
	alice := store.Person{Issuer: "https://idp.example.com", Subject: "alice"}
	bob := store.Person{Issuer: alice.Issuer, Subject: "bob"}
	moved := in.provider
	moved.APIKey, moved.Auth = store.Credential{}, store.AuthUserToken
	if _, err := in.store.ReplaceProvider(ctx, moved); err != nil {
		t.Fatal(err)
	}
	key := ProviderKey(in.provider.ID, sandbox.Host{TLS: true, Name: "api.example.com", Port: 443})
	if _, err := in.fetch(key); status.Code(err) != codes.PermissionDenied {
		t.Errorf("a user's token that is not kept: %v, want PermissionDenied", err)
	}
	in.tokens[alice] = secrettest.Sealed(t, in.keys, "alices-token", alice.TokenPlace()).Sealed
	if value, err := in.fetch(key); err != nil || value != "alices-token" {
		t.Errorf("the user's token = %q, %v", value, err)
	}

	server := in.used
	server.Auth, server.Headers = store.AuthUserToken, server.Headers[1:]
	if _, err := in.store.ReplaceMcpServer(ctx, server); err != nil {
		t.Fatal(err)
	}
	mcp := request{
		actor: in.actor(), chain: mitmChain, host: "mcp.example.com", port: "443",
		headers: map[string]string{ServerHeader: server.ID.String(), "authorization": Placeholder},
	}
	answer, err := in.process(mcp)
	if err != nil {
		t.Fatal(err)
	}
	set := map[string]string{}
	for _, header := range answer.GetRequestHeaders().GetResponse().GetHeaderMutation().GetSetHeaders() {
		set[header.GetHeader().GetKey()] = string(header.GetHeader().GetRawValue())
	}
	if set["authorization"] != "Bearer alices-token" || set["x-org"] != "aviary" {
		t.Errorf("the headers of the MCP server = %v, want the user's token and x-org", set)
	}

	in.Tokens = nil
	if _, err := in.fetch(key); status.Code(err) != codes.PermissionDenied {
		t.Errorf("provider with sign-in disabled: %v", err)
	}
	if denied, err := in.process(mcp); err != nil || denied.GetImmediateResponse().GetStatus().GetCode() != typev3.StatusCode_Forbidden {
		t.Errorf("MCP with sign-in disabled: %v, %v", denied, err)
	}
	in.Tokens = in.tokens

	// A token opens only for the person for whom it was sealed.
	in.tokens[alice] = secrettest.Sealed(t, in.keys, "bobs-token", bob.TokenPlace()).Sealed
	if _, err := in.fetch(key); status.Code(err) != codes.Unavailable {
		t.Errorf("a token that was sealed for another person: %v, want Unavailable", err)
	}

	in.finish(store.Outcome{StopReason: "end_turn"})
	in.tokens[bob] = secrettest.Sealed(t, in.keys, "bobs-token", bob.TokenPlace()).Sealed
	in.tokens[alice] = secrettest.Sealed(t, in.keys, "refreshed", alice.TokenPlace()).Sealed
	in.next()
	if value, err := in.fetch(key); err != nil || value != "refreshed" {
		t.Errorf("owner's next turn = %q, %v", value, err)
	}
}
