// Package app runs the Supervisor. It reads its settings from the
// environment, connects to the database, the event log and Agent Substrate,
// and serves the API, the egress gateway and Prometheus.
package app

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	extprocv3 "github.com/envoyproxy/go-control-plane/envoy/service/ext_proc/v3"
	"github.com/jackc/pgx/v5"
	credprovider "go.ate.dev/substrate/api/credprovider/v1"
	"google.golang.org/grpc"
	grpccredentials "google.golang.org/grpc/credentials"
	"google.golang.org/grpc/keepalive"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/api"
	"aviary/supervisor/internal/auth"
	"aviary/supervisor/internal/driver"
	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/events/resp"
	"aviary/supervisor/internal/gateway"
	"aviary/supervisor/internal/metrics"
	"aviary/supervisor/internal/objects"
	"aviary/supervisor/internal/outbound"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/secret"
	"aviary/supervisor/internal/spaces"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/vault"
)

// The settings in the environment.
const (
	databaseURL        = "AVIARY_DATABASE_URL"
	eventsURL          = "AVIARY_EVENTS_URL"
	eventsRetention    = "AVIARY_EVENTS_RETENTION_SECONDS"
	filesLocation      = "AVIARY_FILES_LOCATION"
	apiURL             = "AVIARY_API_URL"
	harnesses          = "AVIARY_HARNESSES"
	runnerImage        = "AVIARY_RUNNER_IMAGE"
	runnerBatch        = "AVIARY_RUNNER_BATCH_MILLISECONDS"
	maxQueuedTurns     = "AVIARY_MAX_QUEUED_TURNS"
	maxSenderQueued    = "AVIARY_MAX_QUEUED_TURNS_PER_SENDER"
	maxSenderSessions  = "AVIARY_MAX_ACTIVE_SESSIONS_PER_SENDER"
	storageActions     = "AVIARY_STORAGE_ACTIONS_PER_MINUTE"
	storageBytes       = "AVIARY_STORAGE_BYTES_PER_MINUTE"
	maxSenderRecords   = "AVIARY_MAX_RECORD_BYTES_PER_SENDER"
	maxSenderFiles     = "AVIARY_MAX_FILE_BYTES_PER_SENDER"
	maxQueueWait       = "AVIARY_MAX_QUEUE_WAIT_SECONDS"
	maxStartup         = "AVIARY_MAX_STARTUP_SECONDS"
	maxTurn            = "AVIARY_MAX_TURN_SECONDS"
	maxStall           = "AVIARY_MAX_STALL_SECONDS"
	maxMessageBytes    = "AVIARY_MAX_MESSAGE_BYTES"
	maxFileBytes       = "AVIARY_MAX_FILE_BYTES"
	unnamedFile        = "AVIARY_UNNAMED_FILE_SECONDS"
	maxAgentDepth      = "AVIARY_MAX_AGENT_DEPTH"
	sandboxAtespace    = "AVIARY_SANDBOX_ATESPACE"
	sandboxPool        = "AVIARY_SANDBOX_POOL"
	sandboxHosts       = "AVIARY_SANDBOX_HOSTS"
	sandboxAnyHTTPPort = "AVIARY_SANDBOX_ANY_HTTP_PORT"
	sandboxLocalhost   = "AVIARY_SANDBOX_LOCALHOST"
	sandboxIdle        = "AVIARY_SANDBOX_IDLE_SECONDS"
	sandboxRetention   = "AVIARY_SANDBOX_RETENTION_SECONDS"
	sandboxAPI         = "AVIARY_SANDBOX_API_URL"
	substrateAPI       = "AVIARY_SUBSTRATE_API"
	substrateAuthority = "AVIARY_SUBSTRATE_AUTHORITY"
	substrateToken     = "AVIARY_SUBSTRATE_TOKEN_FILE"
	substrateCA        = "AVIARY_SUBSTRATE_CA_FILE"
	substrateRouter    = "AVIARY_SUBSTRATE_ROUTER"
	routerName         = "AVIARY_SUBSTRATE_ROUTER_NAME"
	substrateIdentity  = "AVIARY_SUBSTRATE_IDENTITY_FILE"
	egressGateway      = "AVIARY_SUBSTRATE_EGRESS_GATEWAY"
	actorIssuer        = "AVIARY_SUBSTRATE_ACTOR_ISSUER"
	namespace          = "AVIARY_NAMESPACE"
	authIssuers        = "AVIARY_AUTH_ISSUERS"
	authAdmins         = "AVIARY_AUTH_ADMINS"
	authCLI            = "AVIARY_AUTH_CLI"
	defaultSpace       = "AVIARY_DEFAULT_SPACE"
	userTokenHosts     = "AVIARY_AUTH_USER_TOKEN_HOSTS"
	authNameClaim      = "AVIARY_AUTH_NAME_CLAIM"
	encryptionKeys     = "AVIARY_ENCRYPTION_KEYS"
	encryptionKey      = "AVIARY_ENCRYPTION_KEY"
	actorKeys          = "AVIARY_SUBSTRATE_ACTOR_KEYS"
	gatewayCert        = "AVIARY_GATEWAY_CERT_FILE"
	gatewayClients     = "AVIARY_GATEWAY_CLIENT_CA_FILE"
)

const (
	apiAddr     = ":8080"
	gatewayAddr = ":50051"
	metricsAddr = ":9092"
	// shutdownTimeout is how long in-flight HTTP and gateway requests get to finish.
	shutdownTimeout = 10 * time.Second
	// keepaliveInterval is the interval and the timeout of the gateway
	// server's keepalive pings.
	keepaliveInterval = 30 * time.Second
)

// handover is how long a stopping Supervisor keeps serving, since the
// cluster may still send it new requests. It is a variable for tests.
var handover = 5 * time.Second

// spacesEvery is how often the Supervisor looks at every space again, and
// deletes what is left of deleted spaces. It is a variable for tests.
var spacesEvery = 10 * time.Second

// secretStoreKeep is how long the Supervisor keeps what it read from a
// space's secret store: a value that changes there is used within it.
const secretStoreKeep = 30 * time.Second

type ports struct {
	api, gateway, metrics net.Listener
}

// Main runs the Supervisor with the command-line arguments until SIGINT or
// SIGTERM, and exits with status 1 if it fails.
func Main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := Run(ctx, os.Args[1:]); err != nil {
		slog.Error("supervisor stopped", "error", err)
		stop()
		os.Exit(1)
	}
}

// A single large A2A response can leave hundreds of MiB of temporary
// buffers behind. On cgroup v2 leave headroom for the next allocation
// and for memory outside the Go heap. An explicit Go setting wins.
func containerMemory() {
	if _, set := os.LookupEnv("GOMEMLIMIT"); set {
		return
	}
	data, err := os.ReadFile("/sys/fs/cgroup/memory.max")
	if err != nil {
		return
	}
	if limit, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64); err == nil && limit > 0 {
		debug.SetMemoryLimit(limit - limit/3)
	}
}

// Run serves until ctx is done. With the arguments "migrate [<version>]", it
// instead migrates the database schema up to the latest version, or to the
// given version, up or down. Serving does not migrate: an installation runs
// "migrate" before it starts the Supervisors. With the argument
// "state-metrics", it instead serves the state metrics of the installation
// until ctx is done.
func Run(ctx context.Context, args []string) error {
	database, err := env(databaseURL)
	if err != nil {
		return err
	}
	switch {
	case len(args) == 0:
		containerMemory()
		return runServer(ctx, handover, func(ctx context.Context, stop context.CancelCauseFunc) error {
			return serve(ctx, stop, database)
		})
	case len(args) == 1 && args[0] == "migrate":
		if err := reachable(ctx, database); err != nil {
			return err
		}
		return store.Migrate(ctx, database)
	case len(args) == 2 && args[0] == "migrate":
		version, err := strconv.ParseInt(args[1], 10, 64)
		if err != nil {
			return fmt.Errorf("invalid schema version %q", args[1])
		}
		if err := reachable(ctx, database); err != nil {
			return err
		}
		return store.MigrateTo(ctx, database, version)
	case len(args) == 1 && args[0] == "state-metrics":
		return runServer(ctx, 0, func(ctx context.Context, stop context.CancelCauseFunc) error {
			return serveState(ctx, stop, database)
		})
	}
	return errors.New("usage: aviary-supervisor [migrate [<version>] | state-metrics]")
}

// databasePatience is how long a migration waits for the database to accept
// connections: an installation may start its database with the Supervisors.
// It is a variable for tests.
var databasePatience = 5 * time.Minute

// reachable waits until the database at address accepts connections, or
// until databasePatience has passed.
func reachable(ctx context.Context, address string) error {
	ctx, cancel := context.WithTimeout(ctx, databasePatience)
	defer cancel()
	for {
		connection, err := pgx.Connect(ctx, address)
		if err == nil {
			return connection.Close(ctx)
		}
		slog.InfoContext(ctx, "waiting for the database", "error", err)
		select {
		case <-ctx.Done():
			return fmt.Errorf("connect to database: %w", err)
		case <-time.After(2 * time.Second):
		}
	}
}

// serveState serves the state metrics, which need the database and the names
// of the harnesses.
func serveState(ctx context.Context, stop context.CancelCauseFunc, database string) error {
	configured, err := harnessSettings()
	if err != nil {
		return err
	}
	st, err := store.Open(ctx, database)
	if err != nil {
		return err
	}
	defer st.Close()
	on, err := net.Listen("tcp", metricsAddr)
	if err != nil {
		return err
	}
	return serveStateOn(ctx, stop, on, st, slices.Sorted(maps.Keys(configured)))
}

// serveStateOn serves the state metrics on the listener until ctx is done.
func serveStateOn(ctx context.Context, stop context.CancelCauseFunc, on net.Listener, st *store.Store, harnesses []string) error {
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", metrics.NewState(st, harnesses).Handler())
	server := newHTTPServer(mux)
	failed := make(chan error, 1)
	var serving sync.WaitGroup
	serving.Go(func() { failed <- server.Serve(on) })
	defer serving.Wait()
	slog.Info("listening", "metrics", on.Addr().String())

	var err error
	select {
	case err = <-failed:
		stop(err)
	case <-ctx.Done():
	}
	slog.Info("stopping")
	stopping, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	return errors.Join(err, server.shutdown(stopping))
}

// The chart's startup probe bounds the wait for the first connection.
// Configuration, authentication and schema errors still fail immediately.
func openAtStartup[T any](ctx context.Context, name string, open func() (T, error)) (T, error) {
	for {
		client, err := open()
		var network *net.OpError
		if !errors.As(err, &network) {
			return client, err
		}
		slog.WarnContext(ctx, "waiting for "+name, "error", network)
		select {
		case <-ctx.Done():
			return client, ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
}

func serve(ctx context.Context, stop context.CancelCauseFunc, database string) error {
	st, err := openAtStartup(ctx, "the database", func() (*store.Store, error) { return store.Open(ctx, database) })
	if err != nil {
		return err
	}
	defer st.Close()
	ev, err := openAtStartup(ctx, "the event log", eventStreams)
	if err != nil {
		return err
	}
	defer ev.Close()
	address, err := apiAddress()
	if err != nil {
		return err
	}
	config, err := driverConfig()
	if err != nil {
		return err
	}
	// The object storage at the location, such as s3://bucket/prefix/, with
	// the standard AWS variables for its endpoint and credentials.
	location, err := env(filesLocation)
	if err != nil {
		return err
	}
	if config.Objects, err = objects.Open(ctx, location); err != nil {
		return err
	}
	settings, err := sandboxSettings(config.Harnesses)
	if err != nil {
		return err
	}
	client, err := sandbox.New(settings)
	if err != nil {
		return err
	}
	defer client.Close()
	secured, err := gatewayTLS()
	if err != nil {
		return err
	}
	tokens, err := sandboxTokens(config.SandboxAPI)
	if err != nil {
		return err
	}
	declared, err := declaredSpaces()
	if err != nil {
		return err
	}
	people, admins, space, err := signIn()
	if err != nil {
		return err
	}
	cli, err := cliClient(people)
	if err != nil {
		return err
	}
	keys, err := encryption()
	if err != nil {
		return err
	}
	// The hosts of the endpoints that may get the users' tokens.
	var tokenHosts []sandbox.Host
	if encoded := os.Getenv(userTokenHosts); encoded != "" {
		if tokenHosts, err = hostsOf(userTokenHosts, encoded); err != nil {
			return err
		}
	}

	var on ports
	if on.api, err = net.Listen("tcp", apiAddr); err != nil {
		return err
	}
	if on.gateway, err = net.Listen("tcp", gatewayAddr); err != nil {
		on.api.Close()
		return err
	}
	if on.metrics, err = net.Listen("tcp", metricsAddr); err != nil {
		on.api.Close()
		on.gateway.Close()
		return err
	}
	// The claim of the callers' names.
	nameClaim := os.Getenv(authNameClaim)
	if nameClaim == "" {
		nameClaim = "preferred_username"
	}
	callers := api.Callers{
		Sandboxes: tokens, Atespace: settings.Atespace, People: people, Admins: admins, DefaultSpace: space.Roles,
		NameClaim: nameClaim, UserTokenHosts: tokenHosts, CLI: cli,
	}
	return serveOn(ctx, stop, on, st, ev, client, config, address, secured, callers, declared, keys, space, outbound.Client(config.Localhost))
}

// encryption reads the keys that seal the secrets that the API takes: the
// directory of the keys, and the name of the one that seals new secrets.
// Without them, the API takes no secrets, and there are no keys.
func encryption() (*secret.Keys, error) {
	dir, current := os.Getenv(encryptionKeys), os.Getenv(encryptionKey)
	switch {
	case dir == "" && current == "":
		return nil, nil
	case dir == "" || current == "":
		return nil, fmt.Errorf("%s and %s are set together", encryptionKeys, encryptionKey)
	}
	return secret.Load(dir, current)
}

// signIn reads how callers sign in: the identity providers whose tokens the
// API takes, as a JSON array such as [{"url": "https://idp.example.com",
// "audiences": ["aviary"]}], and the rules that match the installation's
// administrators, such as [{"claim": "groups", "values": ["aviary-admins"]}].
// It also reads what the chart's values declare for the default space, as a
// Space declares it for another, such as {"editors": [...], "members": [...],
// "secretProvider": {...}}. Without identity providers, callers do not sign
// in.
func signIn() (*auth.People, []auth.Rule, spaces.Spec, error) {
	var issuers []auth.Issuer
	var admins []auth.Rule
	var space spaces.Spec
	for name, into := range map[string]any{authIssuers: &issuers, authAdmins: &admins, defaultSpace: &space} {
		if value := os.Getenv(name); value != "" {
			decoder := json.NewDecoder(strings.NewReader(value))
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(into); err != nil {
				return nil, nil, spaces.Spec{}, fmt.Errorf("%s is not valid: %w", name, err)
			}
		}
	}
	if len(issuers) == 0 {
		return nil, nil, space, nil
	}
	people, err := auth.NewPeople(issuers)
	if err != nil {
		return nil, nil, spaces.Spec{}, fmt.Errorf("%s: %w", authIssuers, err)
	}
	return people, admins, space, nil
}

// cliClient reads the client of one of the issuers of people with which
// command-line tools sign people in, as a JSON object such as {"issuer":
// "https://idp.example.com", "clientId": "aviary-cli", "scopes": ["openid"]},
// or returns nil if it names no client.
func cliClient(people *auth.People) (*v1.AuthClient, error) {
	value := os.Getenv(authCLI)
	if value == "" {
		return nil, nil
	}
	var client struct {
		Issuer   string   `json:"issuer"`
		ClientID string   `json:"clientId"`
		Scopes   []string `json:"scopes"`
	}
	decoder := json.NewDecoder(strings.NewReader(value))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&client); err != nil {
		return nil, fmt.Errorf("%s is not valid: %w", authCLI, err)
	}
	issued := func(issuer auth.Issuer) bool { return issuer.URL == client.Issuer }
	switch {
	case client.Issuer == "" && client.ClientID == "":
		return nil, nil
	case client.Issuer == "" || client.ClientID == "":
		return nil, fmt.Errorf("%s names an issuer and a client ID together", authCLI)
	case people == nil || !slices.ContainsFunc(people.Issuers(), issued):
		return nil, fmt.Errorf("%s names the issuer %s, which %s does not", authCLI, client.Issuer, authIssuers)
	}
	return &v1.AuthClient{Issuer: client.Issuer, ClientID: client.ClientID, Scopes: client.Scopes}, nil
}

// kubeSecrets reads the Secrets of a namespace through the cluster's API,
// for the tokens of the spaces' secret stores.
type kubeSecrets struct {
	client    dynamic.Interface
	namespace string
}

func (k kubeSecrets) Secret(ctx context.Context, name, key string) (string, error) {
	read, err := k.client.Resource(schema.GroupVersionResource{Version: "v1", Resource: "secrets"}).Namespace(k.namespace).
		Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return "", fmt.Errorf("read the Secret %s: %w", name, err)
	}
	encoded, found, _ := unstructured.NestedString(read.Object, "data", key)
	if !found {
		return "", fmt.Errorf("the Secret %s has no key %s", name, key)
	}
	value, err := base64.StdEncoding.DecodeString(encoded)
	return string(value), err
}

// declared is where the Supervisor reads the Space resources that declare
// the spaces: in a namespace, through a client of the cluster's API.
type declared struct {
	client    dynamic.Interface
	namespace string
}

// declaredSpaces returns where the Supervisor reads the Space resources: in
// its namespace, with its service account. A Supervisor that is told no
// namespace has only the default space.
func declaredSpaces() (*declared, error) {
	in := os.Getenv(namespace)
	if in == "" {
		return nil, nil
	}
	config, err := rest.InClusterConfig()
	if err != nil {
		return nil, fmt.Errorf("the cluster's API, to read Space resources: %w", err)
	}
	client, err := dynamic.NewForConfig(config)
	if err != nil {
		return nil, err
	}
	return &declared{client: client, namespace: in}, nil
}

// sandboxes are the sandboxes of the sessions, and the atespaces of the
// spaces.
type sandboxes interface {
	driver.Sandboxes
	spaces.Atespaces
}

// serveOn serves on the listeners until ctx is done. address is where
// clients reach the API, if the installation says. The gateway server uses
// TLS with secured, or no TLS if it is nil. callers says how the API knows
// who calls it, and its atespace holds the sandboxes of the default space.
// The Supervisor follows the Space resources where declared says, or has
// only the default space if it is nil. keys seal and open secrets, or are
// nil if the installation has no encryption key, and the default space has
// the secret store of its spec, if it declares one.
func serveOn(ctx context.Context, stop context.CancelCauseFunc, on ports, st *store.Store, ev *events.Streams, sandboxes sandboxes, config driver.Config,
	address string, secured *tls.Config, callers api.Callers, declared *declared, keys *secret.Keys, defaultSpace spaces.Spec,
	reach *http.Client) error {
	atespace := callers.Atespace
	m := metrics.New(slices.Sorted(maps.Keys(config.Harnesses)))
	m.DatabaseWait(st.DatabaseWait)
	dr := driver.New(config, sandboxes, st, ev, m)
	var reconciler *spaces.Reconciler
	var readable vault.Secrets
	if declared != nil {
		readable = kubeSecrets{client: declared.client, namespace: declared.namespace}
	}
	reader := vault.NewReader(readable, secretStoreKeep)
	if declared != nil {
		reconciler = spaces.New(st, sandboxes, dr, declared.client, declared.namespace, atespace, spacesEvery, reader)
		callers.Spaces = reconciler
	}
	stores := vault.NewStores(reader, func(space string) (vault.Store, bool) {
		switch {
		case space == spaces.DefaultName:
			return defaultSpace.Store()
		case reconciler != nil:
			return reconciler.Store(space)
		}
		return vault.Store{}, false
	})
	// Clients of agents are answered until the handover is over.
	serving, drain := context.WithCancel(context.Background())
	defer drain()
	handler, waitChanges := api.New(ctx, serving, st, ev, dr, address, callers, api.Secrets{Keys: keys, Stores: stores}, reach, m)
	apiServer := newHTTPServer(handler)
	// The egress gateway asks on a port of its own. A peer that disappears
	// does not close its connections, so the server sends keepalive pings
	// and permits the gateway's.
	options := []grpc.ServerOption{
		// Stop also waits for connections still in the handshake.
		grpc.ConnectionTimeout(shutdownTimeout),
		grpc.KeepaliveParams(keepalive.ServerParameters{Time: keepaliveInterval, Timeout: keepaliveInterval}),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{
			MinTime:             keepaliveInterval / 2,
			PermitWithoutStream: true,
		}),
	}
	if secured != nil {
		options = append(options, grpc.Creds(grpccredentials.NewTLS(secured)))
	}
	gatewayServer := grpc.NewServer(options...)
	sources := gateway.Sources{Keys: keys, Stores: stores}
	if callers.People != nil {
		sources.Tokens = ev
	}
	answers := gateway.New(st, atespace, config.Localhost, sources)
	credprovider.RegisterCredentialProviderServer(gatewayServer, answers)
	extprocv3.RegisterExternalProcessorServer(gatewayServer, answers)
	// Metrics have a port of their own, so that they are not exposed with the
	// API.
	metricsMux := http.NewServeMux()
	metricsMux.Handle("GET /metrics", m.Handler())
	metricsServer := &http.Server{Handler: metricsMux, ReadHeaderTimeout: 10 * time.Second}
	var workers sync.WaitGroup
	failed := make(chan error, 3)
	workers.Go(func() { failed <- apiServer.Serve(on.api) })
	workers.Go(func() { failed <- gatewayServer.Serve(on.gateway) })
	workers.Go(func() { failed <- metricsServer.Serve(on.metrics) })
	workers.Go(func() { dr.Run(ctx) })
	if reconciler != nil {
		workers.Go(func() { reconciler.Run(ctx) })
	}
	slog.Info("listening", "api", on.api.Addr().String(), "gateway", on.gateway.Addr().String(),
		"metrics", on.metrics.Addr().String())

	var err error
	select {
	case err = <-failed:
		stop(err)
	case <-ctx.Done():
	}
	slog.Info("stopping")
	// Keep serving during a planned handover, but have clients that keep their
	// connections open others, to the Supervisors that stay. A failed listener
	// instead starts the drain immediately.
	apiServer.SetKeepAlivesEnabled(false)
	if err == nil {
		select {
		case <-time.After(handover):
		case err = <-failed:
		}
	}
	drain()
	stopping, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	var gatewayErr error
	workers.Go(func() { gatewayErr = stopGateway(stopping, gatewayServer) })
	apiErr := apiServer.shutdown(stopping)
	metricsServer.Close()
	// The caller closes the sandbox client, event log and database on return.
	workers.Wait()
	waitChanges()
	return errors.Join(err, apiErr, gatewayErr)
}

func eventStreams() (*events.Streams, error) {
	address, err := env(eventsURL)
	if err != nil {
		return nil, err
	}
	kept := events.Kept
	if os.Getenv(eventsRetention) != "" {
		if kept, err = duration(eventsRetention, 1, "a positive number of seconds"); err != nil {
			return nil, err
		}
	}
	log, err := resp.Open(address)
	if err != nil {
		return nil, err
	}
	return events.New(log, kept), nil
}

// apiAddress reads the address at which clients reach the API, such as
// https://aviary.example.com. It is optional: without it, the API names the
// address at which each request reached it.
func apiAddress() (string, error) {
	address := os.Getenv(apiURL)
	if address == "" {
		return "", nil
	}
	parsed, err := url.Parse(address)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" ||
		parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("%s must be the address of the API, such as https://aviary.example.com", apiURL)
	}
	return strings.TrimSuffix(address, "/"), nil
}

func harnessSettings() (map[string]sandbox.Harness, error) {
	encoded, err := env(harnesses)
	if err != nil {
		return nil, err
	}
	var configured map[string]sandbox.Harness
	if err := json.Unmarshal([]byte(encoded), &configured); err != nil {
		return nil, fmt.Errorf("%s: %w", harnesses, err)
	}
	for name, harness := range configured {
		if harness.Image == "" {
			return nil, fmt.Errorf("%s: harness %s has no image", harnesses, name)
		}
	}
	return configured, nil
}

// sandboxSettings reads the settings of the sandboxes and of the Substrate
// that runs them.
func sandboxSettings(harnesses map[string]sandbox.Harness) (sandbox.Settings, error) {
	// An installation without harnesses needs no runner.
	settings := sandbox.Settings{Harnesses: harnesses, Runner: os.Getenv(runnerImage)}
	if len(harnesses) > 0 && settings.Runner == "" {
		return settings, fmt.Errorf("%s is not set", runnerImage)
	}
	var err error
	for name, value := range map[string]*string{
		sandboxAtespace: &settings.Atespace,
		substrateAPI:    &settings.API, substrateAuthority: &settings.Authority, substrateToken: &settings.TokenFile, substrateCA: &settings.CAFile,
		substrateRouter: &settings.Router, routerName: &settings.RouterName, substrateIdentity: &settings.IdentityFile,
	} {
		if *value, err = env(name); err != nil {
			return settings, err
		}
	}
	pool, err := env(sandboxPool)
	if err != nil {
		return settings, err
	}
	if err := json.Unmarshal([]byte(pool), &settings.Pool); err != nil {
		return settings, fmt.Errorf("%s must be a JSON object of labels: %w", sandboxPool, err)
	}
	return settings, nil
}

// sandboxHostsOf reads the hosts that every sandbox may reach, a JSON list
// of URLs such as ["https://*", "https://*.example.com:8443"], whose paths
// are ignored.
func sandboxHostsOf() ([]sandbox.Host, error) {
	encoded, err := env(sandboxHosts)
	if err != nil {
		return nil, err
	}
	return hostsOf(sandboxHosts, encoded)
}

// hostsOf reads the hosts of the setting with the name: a JSON list of URLs
// such as ["https://*", "https://*.example.com:8443"], whose paths are
// ignored.
func hostsOf(name, encoded string) ([]sandbox.Host, error) {
	var addresses []string
	if err := json.Unmarshal([]byte(encoded), &addresses); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	hosts := make([]sandbox.Host, 0, len(addresses))
	for _, address := range addresses {
		host, err := sandbox.HostOf(address)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		hosts = append(hosts, host)
	}
	return hosts, nil
}

// localhostOf reads the host name that sandboxes reach in place of the local
// host in the URLs of model providers and MCP servers. It is optional:
// without it, sandboxes do not reach the local host, and the API refuses
// such URLs.
func localhostOf() (string, error) {
	host := os.Getenv(sandboxLocalhost)
	if host == "" {
		return "", nil
	}
	if _, err := netip.ParseAddr(host); err == nil || host == "localhost" || len(validation.IsDNS1123Subdomain(host)) > 0 {
		return "", fmt.Errorf("%s must be a host name other than localhost, without a port", sandboxLocalhost)
	}
	return host, nil
}

// gatewayTLS returns the TLS configuration of the server that the egress
// gateway asks: its certificate, which the gateway trusts, and only the
// gateway as its client. The files are renewed, so they are read for each
// connection.
func gatewayTLS() (*tls.Config, error) {
	files := map[string]string{}
	for _, name := range []string{gatewayCert, gatewayClients, egressGateway} {
		value, err := env(name)
		if err != nil {
			return nil, err
		}
		files[name] = value
	}
	identity := files[egressGateway]
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) {
			certificate, err := tls.LoadX509KeyPair(files[gatewayCert], files[gatewayCert])
			if err != nil {
				return nil, err
			}
			encoded, err := os.ReadFile(files[gatewayClients])
			if err != nil {
				return nil, err
			}
			clients := x509.NewCertPool()
			if !clients.AppendCertsFromPEM(encoded) {
				return nil, fmt.Errorf("%s has no certificate", files[gatewayClients])
			}
			return &tls.Config{
				MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{certificate},
				ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: clients,
				VerifyPeerCertificate: func(_ [][]byte, chains [][]*x509.Certificate) error {
					for _, chain := range chains {
						for _, uri := range chain[0].URIs {
							if uri.String() == identity {
								return nil
							}
						}
					}
					return fmt.Errorf("the client is not %s", identity)
				},
			}, nil
		},
	}, nil
}

func driverConfig() (driver.Config, error) {
	var config driver.Config
	var err error
	if config.Harnesses, err = harnessSettings(); err != nil {
		return config, err
	}
	if config.Hosts, err = sandboxHostsOf(); err != nil {
		return config, err
	}
	switch value := os.Getenv(sandboxAnyHTTPPort); value {
	case "", "false":
	case "true":
		config.Hosts = append(config.Hosts, sandbox.AnyHTTP)
	default:
		return config, fmt.Errorf("%s must be true or false, not %q", sandboxAnyHTTPPort, value)
	}
	if config.Localhost, err = localhostOf(); err != nil {
		return config, err
	}
	for _, setting := range []struct {
		name  string
		into  *time.Duration
		least int64
		what  string
	}{
		{sandboxIdle, &config.Idle, 0, "a number of seconds, or 0 to keep idle sandboxes awake until another sandbox needs their room"},
		{sandboxRetention, &config.Retention, 0, "a number of seconds, or 0 to keep sandboxes until their session ends"},
		{maxQueueWait, &config.MaxQueueWait, 0, "a number of seconds, or 0 for no limit"},
		{maxStartup, &config.MaxStartup, 0, "a number of seconds, or 0 for no limit"},
		{maxTurn, &config.MaxTurn, 0, "a number of seconds, or 0 for no limit"},
		{maxStall, &config.MaxStall, 0, "a number of seconds, or 0 for no limit"},
		{unnamedFile, &config.UnnamedFile, 1, "a positive number of seconds"},
	} {
		if *setting.into, err = duration(setting.name, setting.least, setting.what); err != nil {
			return config, err
		}
	}
	for _, limit := range []struct {
		name string
		into *int
	}{
		{maxQueuedTurns, &config.MaxQueuedTurns},
		{maxSenderQueued, &config.MaxQueuedTurnsPerSender},
		{maxSenderSessions, &config.MaxActiveSessionsPerSender},
	} {
		n, err := number(limit.name, 0, "a number, or 0 for no limit")
		if err != nil {
			return config, err
		}
		*limit.into = int(n)
	}
	for _, limit := range []struct {
		name string
		into *int64
	}{
		{storageActions, &config.Storage.ActionsPerMinute},
		{storageBytes, &config.Storage.BytesPerMinute},
		{maxSenderRecords, &config.Storage.RecordBytes},
		{maxSenderFiles, &config.Storage.FileBytes},
	} {
		if *limit.into, err = number(limit.name, 0, "a number, or 0 for no limit"); err != nil {
			return config, err
		}
	}
	if config.MaxMessageBytes, err = number(maxMessageBytes, 1, "a positive number of bytes"); err != nil {
		return config, err
	}
	if config.MaxFileBytes, err = number(maxFileBytes, 1, "a positive number of bytes"); err != nil {
		return config, err
	}
	// Runners report each piece of text as it comes, unless
	// AVIARY_RUNNER_BATCH_MILLISECONDS has them gather it.
	if os.Getenv(runnerBatch) != "" {
		batch, err := number(runnerBatch, 0, "a number of milliseconds, or 0 to report each piece of text as it comes")
		if err != nil {
			return config, err
		}
		config.Batch = time.Duration(batch) * time.Millisecond
	}
	depth, err := number(maxAgentDepth, 0, "a number of agents, or 0 to let no agent open a session")
	if err != nil {
		return config, err
	}
	config.MaxAgentDepth = int(depth)
	config.SandboxAPI, err = sandboxAPIOf()
	return config, err
}

// sandboxAPIOf reads the URL at which sandboxes reach the API, which is
// empty if they do not call it.
func sandboxAPIOf() (string, error) {
	address := os.Getenv(sandboxAPI)
	if address == "" {
		return "", nil
	}
	parsed, err := url.Parse(address)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" ||
		parsed.User != nil || strings.Trim(parsed.Path, "/") != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("%s must be the URL of the API's Service, such as http://aviary-supervisor.aviary-system.svc.cluster.local", sandboxAPI)
	}
	if _, err := sandbox.HostOf(address); err != nil {
		return "", fmt.Errorf("%s: %w", sandboxAPI, err)
	}
	return strings.TrimSuffix(address, "/"), nil
}

// sandboxTokens returns the checker of the tokens that Substrate signs for
// sandboxes with the URL of the API as their audience, or nil if sandboxes
// do not call the API. The keys come from Substrate's issuer, whose
// certificate the authorities of Substrate's API sign.
func sandboxTokens(audience string) (*auth.Sandboxes, error) {
	if audience == "" {
		return nil, nil
	}
	settings := map[string]string{}
	for _, name := range []string{actorIssuer, actorKeys, substrateCA} {
		value, err := env(name)
		if err != nil {
			return nil, err
		}
		settings[name] = value
	}
	encoded, err := os.ReadFile(settings[substrateCA])
	if err != nil {
		return nil, err
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(encoded) {
		return nil, fmt.Errorf("%s has no certificate", settings[substrateCA])
	}
	client := &http.Client{
		Timeout:   10 * time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}},
	}
	return auth.NewSandboxes(settings[actorIssuer], settings[actorKeys], audience, client), nil
}

// number reads a whole number of at least least from the environment
// variable. what describes the number that it must be.
func number(name string, least int64, what string) (int64, error) {
	value, err := env(name)
	if err != nil {
		return 0, err
	}
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil || n < least {
		return 0, fmt.Errorf("%s must be %s", name, what)
	}
	return n, nil
}

// duration reads a number of seconds, as number does.
func duration(name string, least int64, what string) (time.Duration, error) {
	seconds, err := number(name, least, what)
	if seconds > math.MaxInt64/int64(time.Second) {
		return 0, fmt.Errorf("%s exceeds the maximum duration", name)
	}
	return time.Duration(seconds) * time.Second, err
}

func env(name string) (string, error) {
	value := os.Getenv(name)
	if value == "" {
		return "", fmt.Errorf("%s is not set", name)
	}
	return value, nil
}
