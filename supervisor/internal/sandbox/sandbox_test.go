package sandbox

import (
	"context"
	"errors"
	"net"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	ateapi "go.ate.dev/substrate/api/ateapi/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

// control is an in-memory Substrate API with the calls that the client uses.
type control struct {
	ateapi.UnimplementedControlServer

	mu        sync.Mutex
	atespaces map[string]bool
	templates map[string]*ateapi.ActorTemplate
	actors    map[string]*ateapi.Actor
	tags      map[string]*ateapi.Tag
	policies  map[string]*ateapi.EgressPolicy
	// updates counts the updates of egress policies.
	updates int
	// resume is the error of the next resume, if not nil.
	resume error
	// busy is the number of deletions that find another operation on their
	// actor in progress.
	busy   int
	getErr error
	// workers are the workers and the actors that each hosts.
	workers map[string][]*ateapi.ObjectRef
	// draining are the workers that are going away.
	draining map[string]bool
	// denied refuses to make atespaces, as for a caller that owns only the
	// atespace that the installation made.
	denied bool
}

func (c *control) CreateAtespace(_ context.Context, request *ateapi.CreateAtespaceRequest) (*ateapi.Atespace, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	name := request.GetAtespace().GetMetadata().GetName()
	if c.denied {
		return nil, status.Error(codes.PermissionDenied, "not an owner of every atespace")
	}
	if c.atespaces[name] {
		return nil, status.Error(codes.AlreadyExists, "atespace exists")
	}
	c.atespaces[name] = true
	return request.GetAtespace(), nil
}

func (c *control) CreateActorTemplate(_ context.Context, request *ateapi.CreateActorTemplateRequest) (*ateapi.ActorTemplate, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	template := proto.Clone(request.GetActorTemplate()).(*ateapi.ActorTemplate)
	name := template.GetMetadata().GetName()
	if c.templates[name] != nil {
		return nil, status.Error(codes.AlreadyExists, "template exists")
	}
	template.Metadata.Uid = uuid.NewString()
	c.templates[name] = template
	return template, nil
}

func (c *control) ListActorTemplates(context.Context, *ateapi.ListActorTemplatesRequest) (*ateapi.ListActorTemplatesResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	listed := &ateapi.ListActorTemplatesResponse{}
	for _, template := range c.templates {
		listed.ActorTemplates = append(listed.ActorTemplates, template)
	}
	return listed, nil
}

// CreateTag tags the snapshot of a suspended actor, whose copy is complete at
// once.
func (c *control) CreateTag(_ context.Context, request *ateapi.CreateTagRequest) (*ateapi.Tag, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	tag := proto.Clone(request.GetTag()).(*ateapi.Tag)
	actor := c.actors[tag.GetSourceActor().GetName()]
	switch {
	case c.tags[tag.GetMetadata().GetName()] != nil:
		return nil, status.Error(codes.AlreadyExists, "tag exists")
	case actor == nil:
		return nil, status.Error(codes.NotFound, "no actor")
	case actor.GetStatus().GetState() != ateapi.ActorState_ACTOR_STATE_SUSPENDED:
		return nil, status.Error(codes.FailedPrecondition, "the actor is not suspended")
	}
	tag.Status = &ateapi.TagStatus{
		ActorTemplateUid: c.templates[actor.GetActorTemplate().GetName()].GetMetadata().GetUid(),
		Snapshot:         &ateapi.Snapshot{DurableSnapshot: &ateapi.SnapshotStorage{State: ateapi.SnapshotStorageState_SNAPSHOT_STORAGE_STATE_COMPLETED}},
	}
	c.tags[tag.GetMetadata().GetName()] = tag
	return tag, nil
}

func (c *control) GetTag(_ context.Context, request *ateapi.GetTagRequest) (*ateapi.Tag, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if tag := c.tags[request.GetTag().GetName()]; tag != nil {
		return tag, nil
	}
	return nil, status.Error(codes.NotFound, "no tag")
}

func (c *control) DeleteTag(_ context.Context, request *ateapi.DeleteTagRequest) (*ateapi.Tag, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	tag := c.tags[request.GetTag().GetName()]
	if tag == nil {
		return nil, status.Error(codes.NotFound, "no tag")
	}
	delete(c.tags, request.GetTag().GetName())
	return tag, nil
}

func (c *control) CreateActor(_ context.Context, request *ateapi.CreateActorRequest) (*ateapi.Actor, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	actor := proto.Clone(request.GetActor()).(*ateapi.Actor)
	if c.actors[actor.GetMetadata().GetName()] != nil {
		return nil, status.Error(codes.AlreadyExists, "actor exists")
	}
	actor.Metadata.Uid = uuid.NewString()
	actor.Metadata.Version = 1
	actor.Status = &ateapi.ActorStatus{State: ateapi.ActorState_ACTOR_STATE_SUSPENDED}
	c.actors[actor.GetMetadata().GetName()] = actor
	return actor, nil
}

func (c *control) GetActor(_ context.Context, request *ateapi.GetActorRequest) (*ateapi.Actor, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.getErr != nil {
		return nil, c.getErr
	}
	if actor := c.actors[request.GetActor().GetName()]; actor != nil {
		return actor, nil
	}
	return nil, status.Error(codes.NotFound, "no actor")
}

// ListActors lists one actor a page.
func (c *control) ListActors(_ context.Context, request *ateapi.ListActorsRequest) (*ateapi.ListActorsResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.atespaces[request.GetAtespace()] {
		return nil, status.Error(codes.NotFound, "no atespace")
	}
	var names []string
	for name := range c.actors {
		if name > request.GetOptions().GetPageToken() {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return &ateapi.ListActorsResponse{}, nil
	}
	first := names[0]
	for _, name := range names {
		first = min(first, name)
	}
	next := ""
	if len(names) > 1 {
		next = first
	}
	return &ateapi.ListActorsResponse{Actors: []*ateapi.Actor{c.actors[first]}, NextPageToken: next}, nil
}

func (c *control) ResumeActor(_ context.Context, request *ateapi.ResumeActorRequest) (*ateapi.ResumeActorResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.resume; err != nil {
		c.resume = nil
		return nil, err
	}
	actor := c.actors[request.GetActor().GetName()]
	if actor == nil {
		return nil, status.Error(codes.NotFound, "no actor")
	}
	actor.Status.State = ateapi.ActorState_ACTOR_STATE_RUNNING
	actor.Metadata.Version++
	return &ateapi.ResumeActorResponse{Actor: actor}, nil
}

func (c *control) DeleteActor(_ context.Context, request *ateapi.DeleteActorRequest) (*ateapi.Actor, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	actor := c.actors[request.GetActor().GetName()]
	switch {
	case c.busy > 0:
		c.busy--
		return nil, status.Error(codes.Aborted, "another operation is in progress for this actor")
	case actor == nil:
		return nil, status.Error(codes.NotFound, "no actor")
	case request.GetOptions().GetUid() != "" && request.GetOptions().GetUid() != actor.GetMetadata().GetUid():
		return nil, status.Error(codes.Aborted, "another actor")
	}
	delete(c.actors, request.GetActor().GetName())
	return actor, nil
}

func (c *control) CreateActorEgressPolicy(_ context.Context, request *ateapi.CreateActorEgressPolicyRequest) (*ateapi.EgressPolicy, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	name := request.GetActor().GetName()
	switch {
	case c.actors[name] == nil:
		return nil, status.Error(codes.NotFound, "no actor")
	case c.policies[name] != nil:
		return nil, status.Error(codes.AlreadyExists, "policy exists")
	}
	policy := proto.Clone(request.GetEgressPolicy()).(*ateapi.EgressPolicy)
	policy.Metadata.Uid, policy.Metadata.Version = uuid.NewString(), 1
	c.policies[name] = policy
	return policy, nil
}

func (c *control) GetActorEgressPolicy(_ context.Context, request *ateapi.GetActorEgressPolicyRequest) (*ateapi.EgressPolicy, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if policy := c.policies[request.GetActor().GetName()]; policy != nil {
		return policy, nil
	}
	return nil, status.Error(codes.NotFound, "no policy")
}

func (c *control) UpdateActorEgressPolicy(_ context.Context, request *ateapi.UpdateActorEgressPolicyRequest) (*ateapi.EgressPolicy, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	current := c.policies[request.GetActor().GetName()]
	given := request.GetEgressPolicy()
	if current == nil || given.GetMetadata().GetUid() != current.GetMetadata().GetUid() || given.GetMetadata().GetVersion() != current.GetMetadata().GetVersion() {
		return nil, status.Error(codes.Aborted, "the policy has changed")
	}
	policy := proto.Clone(given).(*ateapi.EgressPolicy)
	policy.Metadata.Version++
	c.policies[request.GetActor().GetName()] = policy
	c.updates++
	return policy, nil
}

func (c *control) ListWorkers(context.Context, *ateapi.ListWorkersRequest) (*ateapi.ListWorkersResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	listed := &ateapi.ListWorkersResponse{}
	for name := range c.workers {
		state := ateapi.WorkerState_WORKER_STATE_ACTIVE
		if c.draining[name] {
			state = ateapi.WorkerState_WORKER_STATE_DRAINING
		}
		listed.Workers = append(listed.Workers, &ateapi.Worker{Metadata: &ateapi.ResourceMetadata{Name: name}, Status: &ateapi.WorkerStatus{State: state}})
	}
	return listed, nil
}

func (c *control) ListWorkerActorAssignments(_ context.Context, request *ateapi.ListWorkerActorAssignmentsRequest) (*ateapi.ListWorkerActorAssignmentsResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	listed := &ateapi.ListWorkerActorAssignmentsResponse{}
	for _, actor := range c.workers[request.GetWorker().GetName()] {
		listed.ActorAssignments = append(listed.ActorAssignments, &ateapi.ActorAssignment{Actor: actor, Metadata: &ateapi.ResourceMetadata{Name: "uid-" + actor.GetName()}})
	}
	return listed, nil
}

// served returns a client of the sandboxes of the atespace "aviary", with the
// harness "opencode", and the API that it calls.
func served(t *testing.T) (*Client, *control) {
	t.Helper()
	api := &control{
		atespaces: map[string]bool{}, templates: map[string]*ateapi.ActorTemplate{}, actors: map[string]*ateapi.Actor{},
		tags: map[string]*ateapi.Tag{}, policies: map[string]*ateapi.EgressPolicy{}, workers: map[string][]*ateapi.ObjectRef{}, draining: map[string]bool{},
	}
	server := grpc.NewServer()
	ateapi.RegisterControlServer(server, api)
	listener := bufconn.Listen(1 << 20)
	go server.Serve(listener)
	t.Cleanup(server.Stop)
	conn, err := grpc.NewClient("passthrough:///control", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	c := &Client{
		settings: Settings{
			Atespace: "aviary", Pool: map[string]string{"pool": "sandboxes"}, Router: "https://router.example.com/",
			Runner: "registry.example.com/runner@sha256:89ab",
		},
		conn: conn, control: ateapi.NewControlClient(conn), templates: map[string]*ateapi.ActorTemplate{}, made: map[string]bool{},
	}
	template, err := c.template("opencode", Harness{
		Image:     "registry.example.com/opencode@sha256:0123",
		Resources: corev1.ResourceRequirements{Limits: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2"), corev1.ResourceMemory: resource.MustParse("4Gi")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	c.templates["opencode"] = template
	return c, api
}

// A sandbox is made asleep from the template of its harness, with the egress
// of its session, which a later SetEgress replaces. Created again, it stays
// as it is.
func TestCreate(t *testing.T) {
	c, api := served(t)
	ctx := context.Background()
	session := uuid.New()
	name := Name(session)
	egress := Egress{Hosts: []Host{{TLS: true, Name: "api.example.com", Port: 443}}}
	if uid, err := c.Create(ctx, Request{Session: session, Harness: "opencode", Egress: egress}); err != nil || uid == "" || uid != api.actors[name].Metadata.Uid {
		t.Fatal(uid, err)
	}
	// Created again without egress, as by a dispatch that finds no sandbox
	// while the turn's follower has made one.
	if uid, err := c.Create(ctx, Request{Session: session, Harness: "opencode"}); err != nil || uid != "" {
		t.Fatalf("create again: %q, %v", uid, err)
	}
	if len(api.templates) != 1 || len(api.actors) != 1 || !api.atespaces["aviary"] || api.updates != 0 {
		t.Errorf("made %d templates, %d actors, atespaces %v, %d policy updates", len(api.templates), len(api.actors), api.atespaces, api.updates)
	}
	first, _ := egress.rules()
	if rules := api.policies[name].GetRules(); len(rules) != 1 || !proto.Equal(rules[0], first[0]) {
		t.Errorf("policy of a sandbox that was created again: %v, want that of its creation", rules)
	}
	template := c.templates["opencode"]
	if !strings.HasPrefix(template.GetMetadata().GetName(), "opencode-") || api.actors[name].GetActorTemplate().GetName() != template.GetMetadata().GetName() ||
		template.GetSnapshotConfig().GetPreferredFidelity() != ateapi.SnapshotFidelity_SNAPSHOT_FIDELITY_MEMORY ||
		template.GetResources().GetLimits().GetCpuMillicores() != 2000 || template.GetWorkerSelector().GetMatchLabels()["pool"] != "sandboxes" {
		t.Errorf("template %v of actor %v", template, api.actors[name])
	}
	// The sandbox runs the runner from the runner's image.
	container := template.GetContainers()[0]
	mounted := map[string]string{}
	for _, mount := range container.GetVolumeMounts() {
		mounted[mount.GetName()] = mount.GetMountPath()
	}
	var runner string
	for _, volume := range template.GetVolumes() {
		if volume.GetName() == "runner" {
			runner = volume.GetImage().GetReference()
		}
	}
	if !slices.Equal(container.GetCommand(), []string{"/opt/aviary/aviary-runner"}) || mounted["runner"] != "/opt/aviary" ||
		runner != "registry.example.com/runner@sha256:89ab" {
		t.Errorf("container %v of the template, with the runner %q", container, runner)
	}
	seen, err := c.Sandbox(ctx, name)
	if err != nil || seen.State != Asleep || seen.Session != session.String() || seen.UID == "" {
		t.Errorf("Sandbox = %+v, %v; want the session's, asleep", seen, err)
	}

	changed := Egress{Hosts: []Host{{TLS: true, Name: "other.example.com", Port: 443}}}
	if err := c.SetEgress(ctx, name, changed); err != nil {
		t.Fatal(err)
	}
	want, _ := changed.rules()
	if rules := api.policies[name].GetRules(); api.updates != 1 || len(rules) != 1 || !proto.Equal(rules[0], want[0]) {
		t.Errorf("policy after SetEgress: %v, %d updates", rules, api.updates)
	}
	if err := c.SetEgress(ctx, Name(uuid.New()), changed); !errors.Is(err, ErrNotFound) {
		t.Errorf("SetEgress of no sandbox = %v, want ErrNotFound", err)
	}
	if _, err := c.Create(ctx, Request{Session: uuid.New(), Harness: "codex"}); err == nil {
		t.Error("Create with a harness that is not configured succeeded")
	}
}

// An installation that makes the atespace itself may let the Supervisors own
// only that atespace.
func TestCreateInTheAtespaceOfTheInstallation(t *testing.T) {
	c, api := served(t)
	api.denied = true
	if _, err := c.Create(context.Background(), Request{Session: uuid.New(), Harness: "opencode"}); err != nil {
		t.Fatal(err)
	}
	if len(api.templates) != 1 || len(api.actors) != 1 {
		t.Errorf("made %d templates and %d actors, want 1 of each", len(api.templates), len(api.actors))
	}
}

// A changed harness gets a template of another name, since Substrate does not
// update templates.
func TestTemplateName(t *testing.T) {
	c, _ := served(t)
	harness := Harness{
		Image:     "registry.example.com/opencode@sha256:0123",
		Resources: corev1.ResourceRequirements{Limits: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2"), corev1.ResourceMemory: resource.MustParse("4Gi")}},
	}
	first, err := c.template("opencode", harness)
	if err != nil {
		t.Fatal(err)
	}
	harness.Image = "registry.example.com/opencode@sha256:4567"
	second, err := c.template("opencode", harness)
	if err != nil || first.GetMetadata().GetName() == second.GetMetadata().GetName() {
		t.Errorf("templates of two images: %s and %s, %v", first.GetMetadata().GetName(), second.GetMetadata().GetName(), err)
	}
	c.settings.Runner = "registry.example.com/runner@sha256:cdef"
	third, err := c.template("opencode", harness)
	if err != nil || third.GetMetadata().GetName() == second.GetMetadata().GetName() {
		t.Errorf("templates of two runners: %s and %s, %v", second.GetMetadata().GetName(), third.GetMetadata().GetName(), err)
	}
	harness.Resources.Limits = corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("4Gi")}
	if _, err := c.template("opencode", harness); err == nil {
		t.Error("a harness without a CPU limit has a template")
	}
	harness.Resources.Limits = corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2"), corev1.ResourceMemory: resource.MustParse("4Gi")}
	c.settings.Runner = ""
	if _, err := c.template("opencode", harness); err == nil {
		t.Error("a harness has a template without the image of the runner")
	}
}

func TestSandboxStates(t *testing.T) {
	for state, want := range map[ateapi.ActorState]State{
		ateapi.ActorState_ACTOR_STATE_RUNNING:    Running,
		ateapi.ActorState_ACTOR_STATE_RESUMING:   Starting,
		ateapi.ActorState_ACTOR_STATE_SUSPENDING: Asleep,
		ateapi.ActorState_ACTOR_STATE_SUSPENDED:  Asleep,
		ateapi.ActorState_ACTOR_STATE_CRASHED:    Crashed,
		ateapi.ActorState_ACTOR_STATE_REVERTING:  Crashed,
		ateapi.ActorState_ACTOR_STATE_DELETING:   Lost,
	} {
		actor := &ateapi.Actor{Metadata: &ateapi.ResourceMetadata{Name: "session-a"}, Status: &ateapi.ActorStatus{State: state}}
		if got := (&Client{}).seen(actor).State; got != want {
			t.Errorf("an actor %v is %s, want %s", state, got, want)
		}
	}
}

// Resume tells a pool without room, and a crashed sandbox, from other
// failures.
func TestResume(t *testing.T) {
	c, api := served(t)
	ctx := context.Background()
	session := uuid.New()
	name := Name(session)
	if _, err := c.Create(ctx, Request{Session: session, Harness: "opencode"}); err != nil {
		t.Fatal(err)
	}
	api.resume = status.Error(codes.ResourceExhausted, "no worker has room")
	if _, err := c.Resume(ctx, name); !errors.Is(err, ErrNoWorker) {
		t.Errorf("Resume without room = %v, want ErrNoWorker", err)
	}
	api.resume = status.Error(codes.Aborted, "another operation is in progress for this actor")
	if _, err := c.Resume(ctx, name); !errors.Is(err, ErrOperating) {
		t.Errorf("Resume during another operation = %v, want ErrOperating", err)
	}
	api.actors[name].Status = &ateapi.ActorStatus{State: ateapi.ActorState_ACTOR_STATE_CRASHED, Crash: &ateapi.ActorCrash{Message: "out of memory"}}
	api.resume = status.Error(codes.FailedPrecondition, "the actor has crashed")
	if _, err := c.Resume(ctx, name); !errors.Is(err, ErrCrashed) || !strings.Contains(err.Error(), "out of memory") {
		t.Errorf("Resume of a crashed sandbox = %v, want ErrCrashed with its message", err)
	}
	api.actors[name].Status = &ateapi.ActorStatus{State: ateapi.ActorState_ACTOR_STATE_SUSPENDED}
	if resumed, err := c.Resume(ctx, name); err != nil || resumed.State != Running || resumed.Version != 2 || resumed.UID != api.actors[name].Metadata.Uid {
		t.Fatalf("resumed = %+v, %v", resumed, err)
	}
	if seen, err := c.Sandbox(ctx, name); err != nil || seen.State != Running {
		t.Errorf("Sandbox after Resume = %+v, %v; want it running", seen, err)
	}
	if _, err := c.Resume(ctx, Name(uuid.New())); !errors.Is(err, ErrNotFound) {
		t.Errorf("Resume of no sandbox = %v, want ErrNotFound", err)
	}
}

// A tag keeps a sleeping sandbox's snapshot, from which sandboxes are created
// under the template that it was taken under, also once the harness has
// changed.
func TestTagAndCreateFrom(t *testing.T) {
	c, api := served(t)
	ctx := context.Background()
	source := Name(uuid.New())
	if _, err := c.Create(ctx, Request{Session: uuid.MustParse(strings.TrimPrefix(source, prefix)), Harness: "opencode"}); err != nil {
		t.Fatal(err)
	}
	taken := api.actors[source].GetActorTemplate().GetName()
	api.actors[source].Status.State = ateapi.ActorState_ACTOR_STATE_RUNNING
	if _, err := c.Tag(ctx, source, "fork-1"); !errors.Is(err, ErrOperating) {
		t.Errorf("Tag of a running sandbox = %v, want ErrOperating", err)
	}
	api.actors[source].Status.State = ateapi.ActorState_ACTOR_STATE_SUSPENDED
	tag, err := c.Tag(ctx, source, "fork-1")
	if err != nil || tag != "fork-1" || api.tags["fork-1"].GetSourceActor().GetName() != source {
		t.Fatalf("Tag = %q, %v; tags %v", tag, err, api.tags)
	}
	egress := Egress{Hosts: []Host{{TLS: true, Name: "api.example.com", Port: 443}}}
	same := uuid.New()
	if _, err := c.CreateFrom(ctx, Request{Session: same, Harness: "opencode", Egress: egress}, tag); err != nil {
		t.Fatal(err)
	}
	if uid, err := c.CreateFrom(ctx, Request{Session: same}, tag); !errors.Is(err, ErrActorExists) || uid != "" {
		t.Fatal("an existing actor was treated as a new fork")
	}
	if seen, err := c.Sandbox(ctx, Name(same)); err != nil || seen.SourceTag != tag {
		t.Fatalf("source tag %q, want %q: %v", seen.SourceTag, tag, err)
	}
	if actor := api.actors[Name(same)]; actor.GetSourceTag().GetName() != "fork-1" || actor.GetActorTemplate().GetName() != taken ||
		api.policies[Name(same)] == nil {
		t.Errorf("sandbox from the tag: %v with the policy %v, want it from the tag under %s", actor, api.policies[Name(same)], taken)
	}

	changed, err := c.template("opencode", Harness{
		Image:     "registry.example.com/opencode@sha256:4567",
		Resources: corev1.ResourceRequirements{Limits: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2"), corev1.ResourceMemory: resource.MustParse("4Gi")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	c.templates["opencode"] = changed
	later := uuid.New()
	if _, err := c.CreateFrom(ctx, Request{Session: later, Harness: "opencode"}, tag); err != nil {
		t.Fatal(err)
	}
	if actor := api.actors[Name(later)]; actor.GetSourceTag().GetName() != "fork-1" || actor.GetActorTemplate().GetName() != taken {
		t.Errorf("sandbox from the tag after the harness changed: %v, want it under %s", actor, taken)
	}

	if err := c.DeleteTag(ctx, tag); err != nil || api.tags["fork-1"] != nil {
		t.Errorf("DeleteTag = %v, tags %v", err, api.tags)
	}
	if err := c.DeleteTag(ctx, tag); err != nil {
		t.Errorf("DeleteTag of no tag = %v, want no error", err)
	}
	if _, err := c.CreateFrom(ctx, Request{Session: uuid.New(), Harness: "opencode"}, tag); err == nil {
		t.Error("CreateFrom a deleted tag succeeded")
	}
}

func listedSandboxes(ctx context.Context, c *Client) ([]Sandbox, error) {
	var all []Sandbox
	err := c.WalkSandboxes(ctx, nil, func(s Sandbox) { all = append(all, s) })
	return all, err
}

// WalkSandboxes lists the sandboxes of sessions over pages, and Delete deletes
// one only if it has the UID, when the UID is given.
func TestSandboxesAndDelete(t *testing.T) {
	c, api := served(t)
	ctx := context.Background()
	if all, err := listedSandboxes(ctx, c); err != nil || len(all) != 0 {
		t.Errorf("Sandboxes before the atespace exists = %v, %v; want none", all, err)
	}
	sessions := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}
	for _, session := range sessions {
		if _, err := c.Create(ctx, Request{Session: session, Harness: "opencode"}); err != nil {
			t.Fatal(err)
		}
	}
	api.actors["another-actor"] = &ateapi.Actor{Metadata: &ateapi.ResourceMetadata{Atespace: "aviary", Name: "another-actor"}}
	all, err := listedSandboxes(ctx, c)
	if err != nil || len(all) != len(sessions) {
		t.Fatalf("Sandboxes = %v, %v; want the %d of the sessions", all, err, len(sessions))
	}

	name := Name(sessions[0])
	uid := api.actors[name].GetMetadata().GetUid()
	if err := c.Delete(ctx, name, uuid.NewString()); err != nil || api.actors[name] == nil {
		t.Errorf("Delete with another UID = %v, and the sandbox is gone", err)
	}
	if err := c.Delete(ctx, name, uid); err != nil || api.actors[name] != nil {
		t.Errorf("Delete with its UID = %v, and the sandbox stays", err)
	}
	if err := c.Delete(ctx, name, ""); err != nil {
		t.Errorf("Delete of no sandbox = %v", err)
	}
}

func TestWalkSandboxesRequiresEveryPage(t *testing.T) {
	c, api := served(t)
	for range 2 {
		if _, err := c.Create(t.Context(), Request{Session: uuid.New(), Harness: "opencode"}); err != nil {
			t.Fatal(err)
		}
	}
	// ListActors returns one actor per page. The atespace disappears
	// between the first page and its continuation.
	seen := 0
	err := c.WalkSandboxes(t.Context(), nil, func(Sandbox) {
		seen++
		api.mu.Lock()
		delete(api.atespaces, c.settings.Atespace)
		api.mu.Unlock()
	})
	if seen != 1 || status.Code(err) != codes.NotFound {
		t.Fatalf("visited %d, error %v, want one actor and a failed continuation", seen, err)
	}
}

func TestDeleteByUIDWhileBusy(t *testing.T) {
	c, api := served(t)
	ctx := t.Context()
	session := uuid.New()
	name := Name(session)
	if _, err := c.Create(ctx, Request{Session: session, Harness: "opencode"}); err != nil {
		t.Fatal(err)
	}
	uid := api.actors[name].GetMetadata().GetUid()
	api.busy = 3
	if err := c.Delete(ctx, name, uid); !errors.Is(err, ErrOperating) || api.actors[name] == nil {
		t.Fatalf("delete of busy actor = %v, want retry", err)
	}
	api.actors[name].Status.State = ateapi.ActorState_ACTOR_STATE_DELETING
	if err := c.Delete(ctx, name, uid); !errors.Is(err, ErrOperating) {
		t.Fatalf("delete still in progress = %v, want retry", err)
	}
	api.getErr = status.Error(codes.Unavailable, "cannot confirm the UID")
	if err := c.Delete(ctx, name, uid); status.Code(err) != codes.Unavailable {
		t.Fatalf("failed verification = %v", err)
	}
	// A successful delete needs no read.
	if err := c.Delete(ctx, name, uid); err != nil || api.actors[name] != nil {
		t.Fatalf("retry = %v, want actor gone", err)
	}
	api.getErr = nil
	api.busy = 1
	if err := c.Delete(ctx, name, uid); err != nil {
		t.Fatalf("actor disappeared during conflict: %v", err)
	}
}

// Delete waits for another operation on the sandbox, such as putting it to
// sleep, to finish.
func TestDeleteWhileBusy(t *testing.T) {
	c, api := served(t)
	ctx := context.Background()
	session := uuid.New()
	name := Name(session)
	if _, err := c.Create(ctx, Request{Session: session, Harness: "opencode"}); err != nil {
		t.Fatal(err)
	}
	api.busy = 1
	if err := c.Delete(ctx, name, ""); err != nil || api.actors[name] != nil {
		t.Errorf("Delete while another operation is in progress = %v, and the sandbox stays", err)
	}
}

// Draining returns the sandboxes of the installation's atespace and of the
// spaces' on workers that go away, by their IDs.
func TestDraining(t *testing.T) {
	c, api := served(t)
	api.workers["worker-a"] = []*ateapi.ObjectRef{
		{Atespace: "aviary", Name: "session-a"}, {Atespace: "team-a", Name: "session-b"},
		{Atespace: "other", Name: "session-c"}, {Atespace: "aviary", Name: "another-actor"},
	}
	api.workers["worker-b"] = []*ateapi.ObjectRef{{Atespace: "aviary", Name: "session-d"}}
	api.draining["worker-a"] = true
	want := []Assignment{{"session-a", "uid-session-a", "worker-a"}, {"team-a/session-b", "uid-session-b", "worker-a"}}
	if names, err := c.Draining(context.Background(), []string{"team-a"}); err != nil || !slices.Equal(names, want) {
		t.Errorf("Draining = %v, %v; want session-a and team-a/session-b", names, err)
	}
}

// A sandbox's runner is reached through the router, and each request names
// the sandbox to the router.
func TestRunnerThroughTheRouter(t *testing.T) {
	c, _ := served(t)
	runner := c.Runner("session-a")
	if runner.address != "https://router.example.com" || runner.target != "aviary/session-a" {
		t.Errorf("runner at %s for %s", runner.address, runner.target)
	}
}

func TestSandboxSnapshotObservations(t *testing.T) {
	c, api := served(t)
	session := uuid.New()
	if _, err := c.Create(ctx, Request{Session: session, Harness: "opencode"}); err != nil {
		t.Fatal(err)
	}
	name := Name(session)
	actor := api.actors[name]
	actor.Status = &ateapi.ActorStatus{
		State: ateapi.ActorState_ACTOR_STATE_RUNNING, LastAssignedGeneration: 9, AssignedNode: "node-a",
		WorkerAssignment: &ateapi.WorkerAssignment{Worker: &ateapi.ObjectRef{Name: "worker-a"}, WorkerEpoch: 4},
		Snapshots: []*ateapi.Snapshot{
			{Uuid: "pending", Generation: 7, Fidelity: ateapi.SnapshotFidelity_SNAPSHOT_FIDELITY_ROOTFS},
			{Uuid: "stored", Generation: 3, Fidelity: ateapi.SnapshotFidelity_SNAPSHOT_FIDELITY_MEMORY,
				DurableSnapshot: &ateapi.SnapshotStorage{State: ateapi.SnapshotStorageState_SNAPSHOT_STORAGE_STATE_COMPLETED}},
			{Uuid: "copy", Generation: 1, Owner: ateapi.SnapshotOwner_SNAPSHOT_OWNER_TAG, Fidelity: ateapi.SnapshotFidelity_SNAPSHOT_FIDELITY_VOLUMES},
			{Uuid: "unknown", Generation: 2, Fidelity: 99},
		},
	}
	s, err := c.Sandbox(ctx, name)
	if err != nil || s.UID != actor.Metadata.Uid || s.LastAssignedGeneration != 9 || s.Node != "node-a" || s.Worker != "worker-a" || s.WorkerEpoch != 4 {
		t.Fatalf("observation: %+v %v", s, err)
	}
	want := []Snapshot{
		{UUID: "pending", Generation: 7, Fidelity: RootFS},
		{UUID: "stored", Generation: 3, Fidelity: Memory, Durable: true},
		{UUID: "copy", Generation: 1, Fidelity: Volumes, FromTag: true},
		{UUID: "unknown", Generation: 2},
	}
	if !slices.Equal(s.Snapshots, want) {
		t.Errorf("snapshots: %+v", s.Snapshots)
	}
	actor.Status.WorkerAssignment = nil
	actor.Status.State = ateapi.ActorState_ACTOR_STATE_SUSPENDED
	s, err = c.Sandbox(ctx, name)
	if err != nil || s.Worker != "" || s.WorkerEpoch != 0 || s.Node != "node-a" || !slices.Equal(s.Snapshots, want) {
		t.Fatalf("suspended: %+v %v", s, err)
	}
	list, err := listedSandboxes(ctx, c)
	s.Snapshots = nil
	if err != nil || len(list) != 1 || !reflect.DeepEqual(list[0], s) {
		t.Errorf("listed: %+v %v, want the observation without snapshot history", list, err)
	}
}

type workerList struct {
	ateapi.ControlClient
	workers []*ateapi.Worker
	calls   int
	cancel  context.CancelFunc
}

func (l *workerList) ListWorkers(ctx context.Context, _ *ateapi.ListWorkersRequest, _ ...grpc.CallOption) (*ateapi.ListWorkersResponse, error) {
	l.calls++
	if l.cancel != nil {
		l.cancel()
		l.cancel = nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &ateapi.ListWorkersResponse{Workers: l.workers}, nil
}

func TestWorkerPlacesAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	list := &workerList{cancel: cancel}
	c := &Client{control: list}
	if _, err := c.WorkerPlaces(ctx, ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled worker lookup: %v", err)
	}
	if _, err := c.WorkerPlaces(t.Context(), ""); err != nil {
		t.Fatalf("another caller inherited the cancellation: %v", err)
	}
}

func TestWorkerPlaces(t *testing.T) {
	const gib = 1 << 30
	settings := Settings{Pool: map[string]string{"pool": "ours"}}
	templates := map[string]*ateapi.ActorTemplate{
		"small": {Resources: &ateapi.ResourceRequirements{Limits: &ateapi.Resources{CpuMillicores: 500, MemoryBytes: gib}}},
		"large": {Resources: &ateapi.ResourceRequirements{Limits: &ateapi.Resources{CpuMillicores: 2000, MemoryBytes: 2 * gib}}},
	}
	cap := &ateapi.WorkerResources{Actors: 20, CpuMillicores: 8100, MemoryBytes: 16 * gib}
	runtime := &ateapi.WorkerSandboxRuntime{}
	status := &ateapi.WorkerStatus{State: ateapi.WorkerState_WORKER_STATE_ACTIVE, RegisteredEpoch: 1, Capacity: cap,
		SandboxClasses: []*ateapi.WorkerSandboxClass{{SandboxClass: "gvisor", DefaultRuntime: runtime}}}
	worker := &ateapi.Worker{Labels: map[string]string{"pool": "ours"}, Status: status}
	check := func(total, large int, others ...*ateapi.Worker) {
		t.Helper()
		list := &workerList{workers: append([]*ateapi.Worker{worker}, others...)}
		c := &Client{settings: settings, templates: templates, control: list}
		for harness, want := range map[string]int{"": total, "small": total, "large": large} {
			if n, err := c.WorkerPlaces(t.Context(), harness); err != nil || n != want {
				t.Fatalf("places for %q = %d, %v, want %d", harness, n, err, want)
			}
		}
		if list.calls != 1 {
			t.Fatalf("got %d worker lookups, want one shared lookup", list.calls)
		}
	}
	check(4, 4)
	cap.MemoryBytes = 6 * gib
	check(3, 3)
	runtime.ActorOverhead = &ateapi.RuntimeOverhead{MemoryBytes: gib / 2, MemoryBytesPerGib: gib / 4}
	check(2, 2)
	cap.MemoryBytes = 2 * gib
	check(1, 0)
	smaller := proto.CloneOf(worker)
	cap.MemoryBytes = 6 * gib
	check(3, 3, smaller)
	cap.CpuMillicores = 1500
	check(3, 0)
	cap.CpuMillicores = 8100
	cap.Actors = 1
	check(1, 1)
	cap.MemoryBytes = gib
	check(0, 0)
	cap.MemoryBytes = 0
	worker.Labels["pool"] = "other"
	check(0, 0)
	worker.Labels["pool"] = "ours"
	status.RegisteredEpoch = 0
	check(0, 0)
	status.RegisteredEpoch = 2
	status.State = ateapi.WorkerState_WORKER_STATE_DRAINING
	check(0, 0)
}
