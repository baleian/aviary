// Package sandbox runs each session's sandbox as an Agent Substrate actor.
// The actor runs the runner and the agent's harness on a worker of the
// installation's pool, and keeps the session's home in a durable directory,
// which the actor's snapshot includes while the sandbox sleeps.
package sandbox

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	ateapi "go.ate.dev/substrate/api/ateapi/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

const (
	// RunnerPort is the runner's port in the sandbox, which the Substrate
	// router connects to.
	RunnerPort = 80
	// home is the name of the volume mounted at /home.
	home = "home"
	// runnerDir is where the runner's image is mounted.
	runnerDir = "/opt/aviary"
	// trustFile, in trustDir, holds the certificates that the sandbox
	// trusts: the public roots and the egress gateway's, which the gateway
	// presents for the hosts whose requests get secrets.
	trustDir  = "/etc/aviary/trust"
	trustFile = trustDir + "/ca.pem"
	// prefix starts every sandbox name, and the session ID follows it.
	prefix = "session-"
	// pageSize is the page size of list calls.
	pageSize = 500
	// busyWait is how long Delete waits for another operation on a sandbox
	// to finish.
	busyWait = 30 * time.Second
	// copying is how often Tag looks whether its copy is complete.
	copying = 200 * time.Millisecond
)

var (
	// ErrNotFound is returned for a sandbox, or a runner's turn, that does
	// not exist.
	ErrNotFound = errors.New("not found")
	// ErrActorExists means that a fork's target was already occupied.
	ErrActorExists = errors.New("sandbox already exists")
	// ErrNoWorker is returned when no worker in the pool has room for a
	// sandbox being woken up.
	ErrNoWorker = errors.New("no worker has room for the sandbox")
	// ErrCrashed is returned when waking a sandbox that has crashed. It runs
	// again once it is reverted to its last snapshot.
	ErrCrashed = errors.New("the sandbox has crashed")
	// ErrOperating means a conflicting sandbox operation can be retried.
	ErrOperating = errors.New("another operation on the sandbox is in progress")
	// ErrNotEmpty means that an atespace still holds sandboxes.
	ErrNotEmpty = errors.New("the atespace still holds sandboxes")
)

// State is the observed state of a sandbox.
type State string

const (
	// Running means that the runner is reachable.
	Running State = "Running"
	// Asleep means that the sandbox is suspended, or being suspended. A
	// suspended sandbox's snapshot holds the session, and it takes no worker.
	Asleep State = "Asleep"
	// Starting means that the sandbox is being woken up.
	Starting State = "Starting"
	// Crashed means that the sandbox failed or is being reverted. It is
	// reverted to its last snapshot before it runs again.
	Crashed State = "Crashed"
	// Lost means that the sandbox is being deleted.
	Lost State = "Lost"
)

// Sandbox is a sandbox as read from Substrate.
type Sandbox struct {
	// Name is the sandbox's ID, as ID makes it.
	Name string
	// UID tells the sandbox apart from earlier ones with the same name.
	UID string
	// Version increases with each mutation of this UID, including a revert.
	Version int64
	Session string
	// SourceTag is the immutable tag used to create a fork.
	SourceTag string
	State     State
	// Message says why a Crashed or Lost sandbox is not running.
	Message string
	Created time.Time
	// LastAssignedGeneration counts snapshot assignments. Revert does not
	// roll it back, so it cannot identify the snapshot that was restored.
	LastAssignedGeneration int32
	Snapshots              []Snapshot
	// The node can retain a local snapshot after the worker lets go.
	Node, Worker string
	WorkerEpoch  int64
}

// Snapshot is a generation still visible on the actor. An upload in
// progress can coexist with an earlier durable snapshot.
type Snapshot struct {
	UUID       string
	Generation int32
	Fidelity   Fidelity
	Durable    bool
	FromTag    bool
}

// Fidelity describes what was captured. The zero value means unknown.
type Fidelity string

const (
	Volumes Fidelity = "volumes"
	RootFS  Fidelity = "rootfs"
	Memory  Fidelity = "memory"
)

// Harness is a harness as the installation configures it.
type Harness struct {
	// Image contains the harness. Substrate takes an image only by its
	// digest, as in registry.example.com/harness@sha256:....
	Image string `json:"image"`
	// Resources sets the sandbox's size on its worker by its CPU and memory
	// limits. Requests are ignored.
	Resources corev1.ResourceRequirements `json:"resources"`
}

// Request describes the sandbox to create for a session.
type Request struct {
	Session uuid.UUID
	// Atespace holds the sandbox, or is empty for the installation's.
	Atespace string
	Harness  string
	// Egress is where the sandbox may connect.
	Egress Egress
}

// Settings apply to every sandbox of the installation.
type Settings struct {
	// API is the host:port of the Substrate API, and Authority the name in
	// its certificate. TokenFile holds the Supervisor's bearer token, and
	// CAFile the certificates that sign the API's certificate.
	API, Authority, TokenFile, CAFile string
	// Router is the URL of the router that reaches the sandboxes, and
	// RouterName the name in its certificate, which CAFile's certificates
	// sign. IdentityFile holds the Supervisor's client certificate and key,
	// which the router requires.
	Router, RouterName, IdentityFile string
	// Atespace holds the sandboxes and their templates.
	Atespace string
	// Pool selects the sandboxes' workers by the labels of their pool.
	Pool map[string]string
	// Harnesses are the harnesses that agents can use, by name.
	Harnesses map[string]Harness
	// Runner is the runner's image, by digest. Sandboxes mount it, so that
	// harness images need not contain the runner.
	Runner string
}

// Client manages the sandboxes of the sessions.
type Client struct {
	placesMu    sync.Mutex
	pool        workerPool
	placesErr   error
	placesUntil time.Time
	settings    Settings
	conn        *grpc.ClientConn
	control     ateapi.ControlClient
	router      *http.Client
	// templates are the harnesses' actor templates, by harness.
	templates map[string]*ateapi.ActorTemplate

	mu sync.Mutex
	// made holds the names of the templates known to exist.
	made map[string]bool
}

// New returns a Client for the Substrate API and router in settings. It does
// not connect yet.
func New(settings Settings) (*Client, error) {
	if len(validation.IsDNS1123Label(settings.Atespace)) > 0 {
		return nil, fmt.Errorf("atespace %q is not a DNS label", settings.Atespace)
	}
	c := &Client{settings: settings, templates: map[string]*ateapi.ActorTemplate{}, made: map[string]bool{}}
	for name, harness := range settings.Harnesses {
		template, err := c.template(name, harness)
		if err != nil {
			return nil, err
		}
		c.templates[name] = template
	}
	authorities, err := certificates(settings.CAFile)
	if err != nil {
		return nil, err
	}
	c.conn, err = grpc.NewClient("dns:///"+settings.API,
		grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{RootCAs: authorities, ServerName: settings.Authority, MinVersion: tls.VersionTLS12})),
		grpc.WithPerRPCCredentials(tokenFile(settings.TokenFile)),
		// The API's Service is headless, so DNS returns each replica's
		// address.
		grpc.WithDefaultServiceConfig(`{"loadBalancingConfig": [{"round_robin": {}}]}`),
	)
	if err != nil {
		return nil, err
	}
	c.control = ateapi.NewControlClient(c.conn)
	c.router = &http.Client{Transport: &http.Transport{
		ForceAttemptHTTP2: true,
		TLSClientConfig: &tls.Config{
			RootCAs: authorities, ServerName: settings.RouterName, MinVersion: tls.VersionTLS12,
			// The certificate is renewed in place, so it is read for each
			// connection.
			GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
				identity, err := tls.LoadX509KeyPair(settings.IdentityFile, settings.IdentityFile)
				return &identity, err
			},
		},
	}}
	return c, nil
}

// Close closes the connection to the API.
func (c *Client) Close() error {
	return c.conn.Close()
}

// certificates reads the file's PEM certificates into a pool.
func certificates(file string) (*x509.CertPool, error) {
	encoded, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(encoded) {
		return nil, fmt.Errorf("%s has no certificate", file)
	}
	return pool, nil
}

// tokenFile sends the token in the file as the bearer token of every call.
// The kubelet renews the token in place, so the file is read each time.
type tokenFile string

func (f tokenFile) GetRequestMetadata(context.Context, ...string) (map[string]string, error) {
	token, err := os.ReadFile(string(f))
	if err != nil {
		return nil, err
	}
	return map[string]string{"authorization": "Bearer " + strings.TrimSpace(string(token))}, nil
}

func (tokenFile) RequireTransportSecurity() bool {
	return true
}

// Name returns the name of the session's sandbox.
func Name(session uuid.UUID) string {
	return prefix + session.String()
}

// ID returns the ID of the session's sandbox in the atespace: its name, and
// the atespace before it unless the atespace is empty, for the
// installation's.
func ID(atespace string, session uuid.UUID) string {
	if atespace == "" {
		return Name(session)
	}
	return atespace + "/" + Name(session)
}

// SessionOf returns the session whose sandbox has the name.
func SessionOf(name string) (uuid.UUID, bool) {
	id, found := strings.CutPrefix(name, prefix)
	if !found {
		return uuid.Nil, false
	}
	session, err := uuid.Parse(id)
	return session, err == nil
}

// AtespaceOf returns the atespace in the ID of a sandbox, as ID makes it: ""
// for the installation's.
func AtespaceOf(id string) string {
	atespace, _, found := strings.Cut(id, "/")
	if !found {
		return ""
	}
	return atespace
}

// template returns the harness's actor template. Substrate does not update
// templates, so the name carries a hash of the definition, and a harness
// that the installation changes gets a new template.
func (c *Client) template(name string, harness Harness) (*ateapi.ActorTemplate, error) {
	cpu, memory := harness.Resources.Limits.Cpu(), harness.Resources.Limits.Memory()
	if cpu.IsZero() || memory.IsZero() {
		return nil, fmt.Errorf("harness %s needs limits of cpu and memory", name)
	}
	if c.settings.Runner == "" {
		return nil, fmt.Errorf("harness %s needs the image of the runner", name)
	}
	env := []*ateapi.EnvVar{
		{Name: "HOME", Value: "/home"},
		{Name: "AVIARY_RUNNER_ADDRESS", Value: "0.0.0.0:" + strconv.Itoa(RunnerPort)},
	}
	// Tools that do not use the system's trust store each read one of these
	// variables.
	for _, variable := range []string{"SSL_CERT_FILE", "NODE_EXTRA_CA_CERTS", "REQUESTS_CA_BUNDLE", "CURL_CA_BUNDLE", "GIT_SSL_CAINFO", "PIP_CERT"} {
		env = append(env, &ateapi.EnvVar{Name: variable, Value: trustFile})
	}
	template := &ateapi.ActorTemplate{
		Metadata:       &ateapi.ResourceMetadata{Atespace: c.settings.Atespace},
		WorkerSelector: &ateapi.Selector{MatchLabels: c.settings.Pool},
		Containers: []*ateapi.Container{{
			Name:    "harness",
			Image:   harness.Image,
			Command: []string{runnerDir + "/aviary-runner"},
			Env:     env,
			WakeupProbe: &ateapi.WakeupProbe{
				HttpGet:        &ateapi.HttpGetAction{Path: "/healthz", Port: RunnerPort},
				TimeoutSeconds: 60,
			},
			VolumeMounts: []*ateapi.VolumeMount{
				{Name: home, MountPath: "/home"}, {Name: "runner", MountPath: runnerDir}, {Name: "trust", MountPath: trustDir},
			},
		}},
		Volumes: []*ateapi.Volume{
			{Name: home, DurableDir: &ateapi.DurableDirVolumeSource{}},
			{Name: "runner", Image: &ateapi.ImageVolumeSource{Reference: c.settings.Runner}},
			{Name: "trust", SystemInfo: &ateapi.SystemInfoVolumeSource{DataSources: []*ateapi.SystemInfoDataSource{{
				TrustBundle: &ateapi.TrustBundleDataSource{Names: []string{"system-roots.ate.dev", "egress-mitm.ate.dev"}, Path: "ca.pem"},
			}}}},
		},
		Resources: &ateapi.ResourceRequirements{Limits: &ateapi.Resources{CpuMillicores: cpu.MilliValue(), MemoryBytes: memory.Value()}},
		// Snapshots that keep the processes and their memory let a turn that
		// was running go on when the sandbox wakes. Substrate may capture
		// less, as under memory pressure.
		SnapshotConfig: &ateapi.SnapshotConfig{PreferredFidelity: ateapi.SnapshotFidelity_SNAPSHOT_FIDELITY_MEMORY},
	}
	definition, err := proto.MarshalOptions{Deterministic: true}.Marshal(template)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(definition)
	template.Metadata.Name = name + "-" + hex.EncodeToString(sum[:])[:10]
	if len(validation.IsDNS1123Label(template.Metadata.Name)) > 0 {
		return nil, fmt.Errorf("harness name %q does not make a DNS label", name)
	}
	return template, nil
}

// prepare creates the atespace and the harness's template unless they exist,
// and returns the template's name.
func (c *Client) prepare(ctx context.Context, harness string) (string, error) {
	template, found := c.templates[harness]
	if !found {
		return "", fmt.Errorf("harness %s is not configured", harness)
	}
	name := template.Metadata.Name
	c.mu.Lock()
	made := c.made[name]
	c.mu.Unlock()
	if made {
		return name, nil
	}
	// PermissionDenied is not an error: an installation that lets the
	// Supervisor own only its atespace creates the atespace itself.
	_, err := c.control.CreateAtespace(ctx, &ateapi.CreateAtespaceRequest{Atespace: &ateapi.Atespace{Metadata: &ateapi.ResourceMetadata{Name: c.settings.Atespace}}})
	if err != nil && status.Code(err) != codes.AlreadyExists && status.Code(err) != codes.PermissionDenied {
		return "", fmt.Errorf("create atespace %s: %w", c.settings.Atespace, err)
	}
	_, err = c.control.CreateActorTemplate(ctx, &ateapi.CreateActorTemplateRequest{ActorTemplate: template})
	if err != nil && status.Code(err) != codes.AlreadyExists {
		return "", fmt.Errorf("create actor template %s: %w", name, err)
	}
	c.mu.Lock()
	c.made[name] = true
	c.mu.Unlock()
	return name, nil
}

// ref returns the reference to the sandbox with the ID.
func (c *Client) ref(id string) *ateapi.ObjectRef {
	atespace, name, found := strings.Cut(id, "/")
	if !found {
		return &ateapi.ObjectRef{Atespace: c.settings.Atespace, Name: id}
	}
	return &ateapi.ObjectRef{Atespace: atespace, Name: name}
}

// idOf returns the ID of the named sandbox in the atespace.
func (c *Client) idOf(atespace, name string) string {
	if atespace == c.settings.Atespace {
		return name
	}
	return atespace + "/" + name
}

// CreateAtespace creates the atespace of a space unless it exists.
func (c *Client) CreateAtespace(ctx context.Context, atespace string) error {
	_, err := c.control.CreateAtespace(ctx, &ateapi.CreateAtespaceRequest{Atespace: &ateapi.Atespace{Metadata: &ateapi.ResourceMetadata{Name: atespace}}})
	if err != nil && status.Code(err) != codes.AlreadyExists {
		return fmt.Errorf("create atespace %s: %w", atespace, err)
	}
	return nil
}

// DeleteAtespace deletes the atespace of a space. It is not an error if there
// is no such atespace. It returns ErrNotEmpty while the atespace holds
// sandboxes.
func (c *Client) DeleteAtespace(ctx context.Context, atespace string) error {
	_, err := c.control.DeleteAtespace(ctx, &ateapi.DeleteAtespaceRequest{Atespace: &ateapi.ObjectRef{Name: atespace}})
	switch status.Code(err) {
	case codes.OK, codes.NotFound:
		return nil
	case codes.FailedPrecondition:
		return fmt.Errorf("atespace %s: %w", atespace, ErrNotEmpty)
	}
	return fmt.Errorf("delete atespace %s: %w", atespace, err)
}

// Create creates the session's sandbox, asleep, with the request's egress, in
// the request's atespace from the harness's template in the installation's.
// Only a newly created sandbox returns a UID, even if setting egress
// fails. An existing sandbox keeps its egress and returns an empty UID.
func (c *Client) Create(ctx context.Context, request Request) (string, error) {
	template, err := c.prepare(ctx, request.Harness)
	if err != nil {
		return "", err
	}
	return c.createActor(ctx, request, template, nil)
}

func (c *Client) createActor(ctx context.Context, request Request, template string, source *ateapi.ObjectRef) (string, error) {
	id := ID(request.Atespace, request.Session)
	at := c.ref(id)
	actor, err := c.control.CreateActor(ctx, &ateapi.CreateActorRequest{Actor: &ateapi.Actor{
		Metadata:      &ateapi.ResourceMetadata{Atespace: at.GetAtespace(), Name: at.GetName()},
		ActorTemplate: &ateapi.ObjectRef{Atespace: c.settings.Atespace, Name: template},
		SourceTag:     source,
	}})
	if status.Code(err) == codes.AlreadyExists {
		if source != nil {
			return "", fmt.Errorf("create actor %s: %w", id, ErrActorExists)
		}
		return "", c.setEgress(ctx, id, request.Egress, false)
	}
	if err != nil {
		return "", fmt.Errorf("create actor %s: %w", id, err)
	}
	uid := actor.GetMetadata().GetUid()
	if uid == "" {
		return "", errors.New("created actor has no UID")
	}
	return uid, c.setEgress(ctx, id, request.Egress, false)
}

// SetEgress sets where the sandbox may connect. The sandbox and the egress
// gateway apply the change after a short delay, except to TLS connections
// that the gateway passes through and that are already open.
func (c *Client) SetEgress(ctx context.Context, name string, egress Egress) error {
	return c.setEgress(ctx, name, egress, true)
}

// setEgress gives the sandbox the egress. The sandbox's current egress is
// replaced only if replace is set.
func (c *Client) setEgress(ctx context.Context, name string, egress Egress, replace bool) error {
	rules, err := egress.rules()
	if err != nil {
		return err
	}
	policy := &ateapi.EgressPolicy{Metadata: &ateapi.ResourceMetadata{Atespace: c.ref(name).GetAtespace(), Name: "default"}, Rules: rules}
	_, err = c.control.CreateActorEgressPolicy(ctx, &ateapi.CreateActorEgressPolicyRequest{Actor: c.ref(name), EgressPolicy: policy})
	if status.Code(err) != codes.AlreadyExists {
		return found(name, err)
	}
	if !replace {
		return nil
	}
	current, err := c.control.GetActorEgressPolicy(ctx, &ateapi.GetActorEgressPolicyRequest{Actor: c.ref(name), Name: "default"})
	if err != nil {
		return found(name, err)
	}
	if proto.Equal(&ateapi.EgressPolicy{Rules: current.GetRules()}, &ateapi.EgressPolicy{Rules: rules}) {
		return nil
	}
	policy.Metadata.Uid, policy.Metadata.Version = current.GetMetadata().GetUid(), current.GetMetadata().GetVersion()
	_, err = c.control.UpdateActorEgressPolicy(ctx, &ateapi.UpdateActorEgressPolicyRequest{Actor: c.ref(name), EgressPolicy: policy})
	return found(name, err)
}

// found wraps the error of a call about the named sandbox, and reports
// NotFound as ErrNotFound.
func found(name string, err error) error {
	if status.Code(err) == codes.NotFound {
		return fmt.Errorf("sandbox %s: %w", name, ErrNotFound)
	}
	if err != nil {
		return fmt.Errorf("sandbox %s: %w", name, err)
	}
	return nil
}

// Sandbox returns the sandbox with the ID, or ErrNotFound.
func (c *Client) Sandbox(ctx context.Context, id string) (Sandbox, error) {
	actor, err := c.control.GetActor(ctx, &ateapi.GetActorRequest{Actor: c.ref(id)})
	if err != nil {
		return Sandbox{}, found(id, err)
	}
	return c.seen(actor), nil
}

// WalkSandboxes visits the installation's sandboxes and those of its spaces.
// It omits snapshot histories. Only a successful walk establishes which
// sandboxes were absent.
func (c *Client) WalkSandboxes(ctx context.Context, atespaces []string, visit func(Sandbox)) error {
	for _, atespace := range append([]string{c.settings.Atespace}, atespaces...) {
		page := ""
		for {
			listed, err := c.control.ListActors(ctx, &ateapi.ListActorsRequest{
				Atespace: atespace, Options: &ateapi.ListOptions{PageSize: pageSize, PageToken: page},
			})
			if page == "" && status.Code(err) == codes.NotFound {
				// The atespace is made with the first sandbox, or is gone.
				break
			}
			if err != nil {
				return err
			}
			for _, actor := range listed.GetActors() {
				if strings.HasPrefix(actor.GetMetadata().GetName(), prefix) {
					visit(c.summary(actor))
				}
			}
			if page = listed.GetNextPageToken(); page == "" {
				break
			}
		}
	}
	return nil
}

func (c *Client) summary(actor *ateapi.Actor) Sandbox {
	metadata := actor.GetMetadata()
	status := actor.GetStatus()
	assignment := status.GetWorkerAssignment()
	sandbox := Sandbox{
		Name: c.idOf(metadata.GetAtespace(), metadata.GetName()), UID: metadata.GetUid(), Version: metadata.GetVersion(),
		Session: strings.TrimPrefix(metadata.GetName(), prefix), Created: metadata.GetCreateTime().AsTime(),
		LastAssignedGeneration: status.GetLastAssignedGeneration(),
		Node:                   status.GetAssignedNode(),
		Worker:                 assignment.GetWorker().GetName(),
		WorkerEpoch:            assignment.GetWorkerEpoch(),
	}
	switch state := status.GetState(); {
	case metadata.GetDeleteTime() != nil || state == ateapi.ActorState_ACTOR_STATE_DELETING:
		sandbox.State, sandbox.Message = Lost, "it is being deleted"
	case state == ateapi.ActorState_ACTOR_STATE_RUNNING:
		sandbox.State = Running
	case state == ateapi.ActorState_ACTOR_STATE_SUSPENDED || state == ateapi.ActorState_ACTOR_STATE_SUSPENDING:
		sandbox.State = Asleep
	case state == ateapi.ActorState_ACTOR_STATE_CRASHED || state == ateapi.ActorState_ACTOR_STATE_REVERTING:
		sandbox.State, sandbox.Message = Crashed, status.GetCrash().GetMessage()
	default:
		sandbox.State = Starting
	}
	return sandbox
}

func (c *Client) seen(actor *ateapi.Actor) Sandbox {
	sandbox := c.summary(actor)
	if tag := actor.GetSourceTag(); tag != nil {
		sandbox.SourceTag = c.idOf(tag.GetAtespace(), tag.GetName())
	}
	status := actor.GetStatus()
	if n := len(status.GetSnapshots()); n > 0 {
		sandbox.Snapshots = make([]Snapshot, n)
	}
	for i, snapshot := range status.GetSnapshots() {
		var fidelity Fidelity
		switch snapshot.GetFidelity() {
		case ateapi.SnapshotFidelity_SNAPSHOT_FIDELITY_VOLUMES:
			fidelity = Volumes
		case ateapi.SnapshotFidelity_SNAPSHOT_FIDELITY_ROOTFS:
			fidelity = RootFS
		case ateapi.SnapshotFidelity_SNAPSHOT_FIDELITY_MEMORY:
			fidelity = Memory
		}
		sandbox.Snapshots[i] = Snapshot{
			UUID: snapshot.GetUuid(), Generation: snapshot.GetGeneration(), Fidelity: fidelity,
			Durable: snapshot.GetDurableSnapshot().GetState() == ateapi.SnapshotStorageState_SNAPSHOT_STORAGE_STATE_COMPLETED,
			FromTag: snapshot.GetOwner() == ateapi.SnapshotOwner_SNAPSHOT_OWNER_TAG,
		}
	}
	return sandbox
}

// Resume wakes the sandbox up on a worker in the pool, and returns once its
// runner serves. It returns ErrNoWorker if no worker has room for it now,
// ErrCrashed if it has crashed, and ErrOperating if waking it is aborted, as
// while another operation on it is in progress.
func (c *Client) Resume(ctx context.Context, name string) (Sandbox, error) {
	response, err := c.control.ResumeActor(ctx, &ateapi.ResumeActorRequest{Actor: c.ref(name)})
	switch status.Code(err) {
	case codes.OK:
		return c.seen(response.GetActor()), nil
	case codes.ResourceExhausted:
		return Sandbox{}, fmt.Errorf("sandbox %s: %w", name, ErrNoWorker)
	case codes.Aborted:
		return Sandbox{}, fmt.Errorf("sandbox %s: %w", name, ErrOperating)
	case codes.FailedPrecondition:
		if seen, readErr := c.Sandbox(ctx, name); readErr == nil && seen.State == Crashed {
			return Sandbox{}, fmt.Errorf("sandbox %s: %w: %s", name, ErrCrashed, seen.Message)
		}
	}
	return Sandbox{}, found(name, err)
}

// Suspend puts the sandbox to sleep. A durable suspension of a running
// sandbox returns once the snapshot is in object storage, where it outlives
// the worker's node. Otherwise the snapshot is uploaded later, and lost if
// the node goes first. Suspend returns ErrOperating while another operation
// on the sandbox is in progress.
func (c *Client) Suspend(ctx context.Context, name string, durable bool) (Sandbox, error) {
	mode := ateapi.DurabilityMode_DURABILITY_MODE_ASYNCHRONOUS
	if durable {
		mode = ateapi.DurabilityMode_DURABILITY_MODE_SYNCHRONOUS
	}
	response, err := c.control.SuspendActor(ctx, &ateapi.SuspendActorRequest{Actor: c.ref(name), Options: &ateapi.SuspendOptions{Mode: mode}})
	if status.Code(err) == codes.Aborted {
		return Sandbox{}, fmt.Errorf("sandbox %s: %w", name, ErrOperating)
	}
	if err != nil {
		return Sandbox{}, found(name, err)
	}
	return c.seen(response.GetActor()), nil
}

// Revert stops whatever runs in the sandbox, and puts it to sleep at its last
// snapshot in object storage. What the sandbox did since is lost.
func (c *Client) Revert(ctx context.Context, name string) (Sandbox, error) {
	response, err := c.control.RevertActor(ctx, &ateapi.RevertActorRequest{Actor: c.ref(name)})
	if err != nil {
		return Sandbox{}, found(name, err)
	}
	return c.seen(response.GetActor()), nil
}

// Delete deletes the sandbox and its snapshot. With a UID it succeeds once
// that incarnation is gone, leaving any replacement alone. On conflict it
// returns ErrOperating for the caller to retry. Without a UID it waits for
// other operations for up to busyWait.
func (c *Client) Delete(ctx context.Context, name, uid string) error {
	deadline := time.Now().Add(busyWait)
	for {
		_, err := c.control.DeleteActor(ctx, &ateapi.DeleteActorRequest{Actor: c.ref(name), Options: &ateapi.DeleteOptions{Uid: uid}})
		switch code := status.Code(err); {
		case code == codes.OK || code == codes.NotFound:
			return nil
		case code == codes.Aborted && uid != "":
			// Substrate takes the operation lease before checking the UID.
			// Either conflict can return Aborted.
			seen, err := c.Sandbox(ctx, name)
			switch {
			case errors.Is(err, ErrNotFound):
				return nil
			case err != nil:
				return err
			case seen.UID != "" && seen.UID != uid:
				return nil
			default:
				return fmt.Errorf("delete sandbox %s: %w", name, ErrOperating)
			}
		case code != codes.Aborted || time.Now().After(deadline):
			return found(name, err)
		}
		select {
		case <-time.After(time.Second):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// Tag copies the snapshot of the sleeping sandbox with the ID into a tag of
// the name, in the sandbox's atespace, and returns the tag's ID, as ID makes
// the IDs of sandboxes, once the copy is complete. The tag keeps its copy
// until it is deleted, also after the sandbox is. Tag returns ErrOperating if
// the sandbox is not asleep, as when it has woken up meanwhile.
func (c *Client) Tag(ctx context.Context, id, name string) (string, error) {
	source := c.ref(id)
	at := &ateapi.ObjectRef{Atespace: source.GetAtespace(), Name: name}
	tag := c.idOf(at.GetAtespace(), name)
	_, err := c.control.CreateTag(ctx, &ateapi.CreateTagRequest{Tag: &ateapi.Tag{
		Metadata:    &ateapi.ResourceMetadata{Atespace: at.GetAtespace(), Name: name},
		Scope:       ateapi.TagScope_TAG_SCOPE_ATESPACE,
		SourceActor: source,
	}})
	switch status.Code(err) {
	case codes.OK, codes.AlreadyExists:
	case codes.FailedPrecondition, codes.Aborted:
		return "", fmt.Errorf("tag sandbox %s: %w", id, ErrOperating)
	default:
		return "", found(id, err)
	}
	for {
		made, err := c.control.GetTag(ctx, &ateapi.GetTagRequest{Tag: at})
		if err != nil {
			return "", fmt.Errorf("tag %s: %w", tag, err)
		}
		if made.GetStatus().GetSnapshot().GetDurableSnapshot().GetState() == ateapi.SnapshotStorageState_SNAPSHOT_STORAGE_STATE_COMPLETED {
			return tag, nil
		}
		select {
		case <-time.After(copying):
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
}

// CreateFrom creates the request's session's sandbox, asleep, with the
// request's egress, from the snapshot that the tag with the ID keeps. It wakes
// up as the tagged sandbox was, with its processes, their memory and its
// files, under the template that the snapshot was taken under, also once the
// installation has changed the request's harness: Substrate moves a sandbox
// only between templates with the same volumes, and the runner's image is one
// of them. Until it has a snapshot of its own, which putting it to sleep
// takes, the sandbox needs the tag.
func (c *Client) CreateFrom(ctx context.Context, request Request, tag string) (string, error) {
	kept, err := c.control.GetTag(ctx, &ateapi.GetTagRequest{Tag: c.ref(tag)})
	if err != nil {
		return "", fmt.Errorf("tag %s: %w", tag, err)
	}
	taken, err := c.templateOf(ctx, kept.GetStatus().GetActorTemplateUid())
	if err != nil {
		return "", err
	}
	return c.createActor(ctx, request, taken, c.ref(tag))
}

// templateOf returns the name of the installation's template with the UID.
func (c *Client) templateOf(ctx context.Context, uid string) (string, error) {
	page := ""
	for {
		listed, err := c.control.ListActorTemplates(ctx, &ateapi.ListActorTemplatesRequest{
			Atespace: c.settings.Atespace, Options: &ateapi.ListOptions{PageSize: pageSize, PageToken: page},
		})
		if err != nil {
			return "", err
		}
		for _, template := range listed.GetActorTemplates() {
			if template.GetMetadata().GetUid() == uid {
				return template.GetMetadata().GetName(), nil
			}
		}
		if page = listed.GetNextPageToken(); page == "" {
			return "", fmt.Errorf("no actor template has the UID %s", uid)
		}
	}
}

// DeleteTag deletes the tag with the ID and its copy of the snapshot. It is
// not an error if there is no such tag.
func (c *Client) DeleteTag(ctx context.Context, tag string) error {
	_, err := c.control.DeleteTag(ctx, &ateapi.DeleteTagRequest{Tag: c.ref(tag)})
	if err != nil && status.Code(err) != codes.NotFound {
		return fmt.Errorf("delete tag %s: %w", tag, err)
	}
	return nil
}

// Assignment identifies an actor on a particular worker.
type Assignment struct {
	Name, UID, Worker string
}

type workerPool struct {
	places int
	fits   map[string]bool
}

// WorkerPlaces counts the whole pool, including occupied places. For a
// new sandbox it returns zero if no worker can run the requested harness.
// Pass an empty name for existing sandboxes, whose limits may differ.
func (c *Client) WorkerPlaces(ctx context.Context, harness string) (int, error) {
	c.placesMu.Lock()
	defer c.placesMu.Unlock()
	if time.Now().After(c.placesUntil) {
		read, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		pool, err := c.countPlaces(read)
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		c.pool, c.placesErr = pool, err
		c.placesUntil = time.Now().Add(time.Second)
	}
	if c.templates[harness] != nil && !c.pool.fits[harness] {
		return 0, c.placesErr
	}
	return c.pool.places, c.placesErr
}

func (c *Client) countPlaces(ctx context.Context) (workerPool, error) {
	pool := workerPool{fits: make(map[string]bool)}
	var page string
	for {
		listed, err := c.control.ListWorkers(ctx, &ateapi.ListWorkersRequest{Options: &ateapi.ListOptions{PageSize: pageSize, PageToken: page}})
		if err != nil {
			return workerPool{}, err
		}
		for _, worker := range listed.GetWorkers() {
			c.countWorker(worker, &pool)
		}
		if page = listed.GetNextPageToken(); page == "" {
			return pool, nil
		}
	}
}

func (c *Client) countWorker(worker *ateapi.Worker, pool *workerPool) {
	status := worker.GetStatus()
	if status.GetState() != ateapi.WorkerState_WORKER_STATE_ACTIVE {
		return
	}
	for key, value := range c.settings.Pool {
		if label, ok := worker.GetLabels()[key]; !ok || label != value {
			return
		}
	}
	classes := status.GetSandboxClasses()
	if status.GetRegisteredEpoch() == 0 || len(classes) == 0 || classes[0].GetSandboxClass() == "" {
		return
	}
	overhead := classes[0].GetDefaultRuntime().GetActorOverhead()
	capacity := status.GetCapacity()
	// Use the most restrictive harness that fits on this worker.
	var places int64
	for name, template := range c.templates {
		n := sandboxCount(capacity, overhead, template.GetResources().GetLimits())
		if n <= 0 {
			continue
		}
		pool.fits[name] = true
		if places == 0 || n < places {
			places = n
		}
	}
	pool.places += int(places)
}

func sandboxCount(capacity *ateapi.WorkerResources, overhead *ateapi.RuntimeOverhead, limits *ateapi.Resources) int64 {
	n := int64(capacity.GetActors())
	if cpu := capacity.GetCpuMillicores(); cpu > 0 {
		n = min(n, cpu/limits.GetCpuMillicores())
	}
	if memory := capacity.GetMemoryBytes(); memory > 0 {
		// Substrate charges a fixed overhead plus a rate per GiB.
		// The rate is at most one GiB. Split before multiplying.
		const gib = 1 << 30
		size, rate := limits.GetMemoryBytes(), overhead.GetMemoryBytesPerGib()
		extra := size/gib*rate + (size%gib)*rate/gib
		if size > memory-overhead.GetMemoryBytes()-extra {
			return 0
		}
		n = min(n, memory/(size+overhead.GetMemoryBytes()+extra))
	}
	return n
}

// Draining returns the sandboxes that run on workers that are going away, in
// the installation's atespace and in the atespaces of the spaces. Each is to
// be put to sleep, durably, before its worker goes.
func (c *Client) Draining(ctx context.Context, atespaces []string) ([]Assignment, error) {
	ours := append([]string{c.settings.Atespace}, atespaces...)
	var assignments []Assignment
	page := ""
	for {
		listed, err := c.control.ListWorkers(ctx, &ateapi.ListWorkersRequest{Options: &ateapi.ListOptions{PageSize: pageSize, PageToken: page}})
		if err != nil {
			return nil, err
		}
		for _, worker := range listed.GetWorkers() {
			if worker.GetStatus().GetState() != ateapi.WorkerState_WORKER_STATE_DRAINING {
				continue
			}
			hosted, err := c.hosted(ctx, worker.GetMetadata().GetName(), ours)
			if err != nil {
				return nil, err
			}
			assignments = append(assignments, hosted...)
		}
		if page = listed.GetNextPageToken(); page == "" {
			return assignments, nil
		}
	}
}

// hosted returns the sandboxes in the atespaces that the named worker hosts.
func (c *Client) hosted(ctx context.Context, worker string, atespaces []string) ([]Assignment, error) {
	var assignments []Assignment
	page := ""
	for {
		listed, err := c.control.ListWorkerActorAssignments(ctx, &ateapi.ListWorkerActorAssignmentsRequest{
			Worker: &ateapi.ObjectRef{Name: worker}, Options: &ateapi.ListOptions{PageSize: pageSize, PageToken: page},
		})
		if err != nil {
			return nil, err
		}
		for _, assigned := range listed.GetActorAssignments() {
			actor := assigned.GetActor()
			if slices.Contains(atespaces, actor.GetAtespace()) && strings.HasPrefix(actor.GetName(), prefix) {
				// Substrate names the assignment after the actor UID.
				assignments = append(assignments, Assignment{
					Name: c.idOf(actor.GetAtespace(), actor.GetName()),
					UID:  assigned.GetMetadata().GetName(), Worker: worker,
				})
			}
		}
		if page = listed.GetNextPageToken(); page == "" {
			return assignments, nil
		}
	}
}

// Runner returns a client of the runner of the sandbox with the ID, which
// reaches it through the router.
func (c *Client) Runner(id string) *Runner {
	at := c.ref(id)
	return &Runner{address: strings.TrimSuffix(c.settings.Router, "/"), target: at.GetAtespace() + "/" + at.GetName(), http: c.router, quiet: time.Minute}
}
