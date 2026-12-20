package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	ateapi "go.ate.dev/substrate/api/ateapi/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

// TestSubstrateRestore runs only in the disposable cluster from make e2e-up.
func TestSubstrateRestore(t *testing.T) {
	model := os.Getenv("AVIARY_TEST_RESTORE")
	if model == "" {
		t.Skip("use make e2e-restore")
	}
	settings := Settings{
		Atespace:     "restore-" + uuid.NewString(),
		API:          os.Getenv("AVIARY_SUBSTRATE_API"),
		Authority:    os.Getenv("AVIARY_SUBSTRATE_AUTHORITY"),
		TokenFile:    os.Getenv("AVIARY_SUBSTRATE_TOKEN_FILE"),
		CAFile:       os.Getenv("AVIARY_SUBSTRATE_CA_FILE"),
		Router:       os.Getenv("AVIARY_SUBSTRATE_ROUTER"),
		RouterName:   os.Getenv("AVIARY_SUBSTRATE_ROUTER_NAME"),
		IdentityFile: os.Getenv("AVIARY_SUBSTRATE_IDENTITY_FILE"),
		Runner:       os.Getenv("AVIARY_RUNNER_IMAGE"),
	}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(json.Unmarshal([]byte(os.Getenv("AVIARY_SANDBOX_POOL")), &settings.Pool))
	check(json.Unmarshal([]byte(os.Getenv("AVIARY_HARNESSES")), &settings.Harnesses))
	// Two of these cannot share one of the two 8-CPU workers. This lets
	// the test force a cross-node resume without draining a worker.
	h, ok := settings.Harnesses["opencode"]
	if !ok {
		t.Fatal("the restore test needs the opencode harness")
	}
	h.Resources.Limits[corev1.ResourceCPU] = resource.MustParse("5")
	settings.Harnesses = map[string]Harness{"memory": h, "files": h}
	c, err := New(settings)
	check(err)
	defer c.Close()
	template := c.templates["memory"]
	template.Volumes = append(template.Volumes, &ateapi.Volume{Name: "model", Image: &ateapi.ImageVolumeSource{Reference: model}})
	container := template.Containers[0]
	container.VolumeMounts = append(container.VolumeMounts, &ateapi.VolumeMount{Name: "model", MountPath: "/opt/model"})
	container.Command = []string{"/bin/sh", "-c", "MOCK_LLM_API_KEY=mock-llm-key /opt/model/mock-llm & exec /opt/aviary/aviary-runner"}
	c.templates["files"].SnapshotConfig.PreferredFidelity = ateapi.SnapshotFidelity_SNAPSHOT_FIDELITY_VOLUMES
	ctx := t.Context()
	check(c.CreateAtespace(ctx, settings.Atespace))
	defer func() {
		for name := range c.made {
			if _, err := c.control.DeleteActorTemplate(ctx, &ateapi.DeleteActorTemplateRequest{ActorTemplate: c.ref(name)}); err != nil {
				t.Error(err)
			}
		}
		if err := c.DeleteAtespace(ctx, settings.Atespace); err != nil {
			t.Error(err)
		}
	}()
	t.Run("reservation", func(t *testing.T) { testReservationRestore(t, c) })
	t.Run("fork", func(t *testing.T) {
		parent := restoreActor(t, c, "memory", "")
		parent.resume()
		held := parent.status(parent.runner.Prepare(t.Context(), parent.owner, modelTurn("say hello")))
		parent.status(parent.runner.Activate(t.Context(), held.Execution))
		parent.replay(held.Execution, 0, "finished")
		end := parent.status(parent.runner.Inspect(t.Context(), held.Execution))
		parent.sleep(Memory)
		parent.checkFork(end)
	})
	t.Run("waiting", func(t *testing.T) { testWaitingRestore(t, c) })
	t.Run("files", func(t *testing.T) {
		a := restoreActor(t, c, "files", "")
		before := a.resume()
		_, _, err := a.runner.Write(t.Context(), "marker", strings.NewReader(a.id), int64(len(a.id)), Unless{})
		a.check(err)
		s := a.status(a.runner.Prepare(t.Context(), a.owner, Turn{Prompt: said("say never")}))
		a.sleep(Volumes)
		after := a.resume()
		if before.UID != after.UID {
			t.Fatal("actor replaced")
		}
		file, err := a.runner.Read(t.Context(), "marker", "")
		a.check(err)
		defer file.Body.Close()
		marker, err := io.ReadAll(file.Body)
		a.check(err)
		if string(marker) != a.id {
			t.Fatal("workspace file lost")
		}
		_, err = a.runner.Activate(t.Context(), s.Execution)
		expectRefusal(t, err, ExecutionMissing)
	})
}

type restoreCase struct {
	t      *testing.T
	c      *Client
	id     string
	owner  Owner
	runner *Runner
	last   Sandbox
}

func restoreActor(t *testing.T, c *Client, harness, tag string) *restoreCase {
	t.Helper()
	id := uuid.New()
	a := &restoreCase{t: t, c: c, id: Name(id), owner: Owner{SessionID: id, TurnID: uuid.New(), TurnSeq: 1, ControlSeq: 1}}
	a.runner = c.Runner(a.id)
	request := Request{Session: id, Harness: harness}
	if tag == "" {
		_, err := c.Create(t.Context(), request)
		a.check(err)
	} else {
		_, err := c.CreateFrom(t.Context(), request, tag)
		a.check(err)
	}
	t.Cleanup(func() {
		if err := c.Delete(context.Background(), a.id, ""); err != nil {
			t.Error(err)
		}
	})
	return a
}

func (a *restoreCase) check(err error) {
	a.t.Helper()
	if err != nil {
		a.t.Fatal(err)
	}
}

func (a *restoreCase) status(s ExecutionStatus, err error) ExecutionStatus {
	a.t.Helper()
	a.check(err)
	a.t.Logf("runner %s through %d, waiting %v", s.State, s.Through, s.Waiting)
	return s
}

func (a *restoreCase) observe() Sandbox {
	a.t.Helper()
	s, err := a.c.Sandbox(a.t.Context(), a.id)
	a.check(err)
	return s
}

// The driver orders the RPC results by version, even across a revert
// that keeps the same snapshot generation.
func (a *restoreCase) transition(s Sandbox, err error) Sandbox {
	a.t.Helper()
	a.check(err)
	if s.UID == "" || (a.last.UID != "" && s.UID != a.last.UID) || s.Version <= a.last.Version {
		a.t.Fatalf("unordered actor results: %+v then %+v", a.last, s)
	}
	a.t.Logf("%s uid=%s version=%d generation=%d", s.State, s.UID, s.Version, s.LastAssignedGeneration)
	a.last = s
	return s
}

func (a *restoreCase) resume() Sandbox {
	a.t.Helper()
	// A deleted actor can still count against worker capacity.
	ctx, cancel := context.WithTimeout(a.t.Context(), time.Minute)
	defer cancel()
	for {
		s, err := a.c.Resume(ctx, a.id)
		if !errors.Is(err, ErrNoWorker) {
			a.transition(s, err)
			if s.State != Running || s.Worker == "" || s.Node == "" {
				a.t.Fatalf("incomplete running observation: %+v", s)
			}
			a.t.Logf("awake node=%s worker=%s epoch=%d", s.Node, s.Worker, s.WorkerEpoch)
			return s
		}
		select {
		case <-time.After(time.Second):
		case <-ctx.Done():
			a.t.Fatal(err)
		}
	}
}

func (a *restoreCase) sleep(want Fidelity) Snapshot {
	a.t.Helper()
	s := a.transition(a.c.Suspend(a.t.Context(), a.id, true))
	a.t.Logf("sleep snapshots=%+v", s.Snapshots)
	for _, snap := range s.Snapshots {
		if snap.Generation == s.LastAssignedGeneration && snap.Generation > 0 && snap.UUID != "" && snap.Fidelity == want && snap.Durable && s.State == Asleep {
			return snap
		}
	}
	a.t.Fatalf("missing durable %s snapshot", want)
	return Snapshot{}
}

func (a *restoreCase) revert() {
	a.t.Helper()
	if s := a.transition(a.c.Revert(a.t.Context(), a.id)); s.State != Asleep {
		a.t.Fatalf("unexpected revert result: %+v", s)
	}
}

// Like Driver.Fork, give the child a snapshot of its own before its first turn.
func (a *restoreCase) checkFork(parent ExecutionStatus) {
	t, c, ctx := a.t, a.c, a.t.Context()
	source := a.observe()
	tag, err := c.Tag(ctx, a.id, "copy")
	a.check(err)
	t.Cleanup(func() {
		if err := c.DeleteTag(context.Background(), tag); err != nil {
			t.Error(err)
		}
	})
	child := restoreActor(t, c, "memory", tag)
	fork := child.resume()
	t.Logf("fork snapshots=%+v", fork.Snapshots)
	if fork.UID == source.UID || !slices.ContainsFunc(fork.Snapshots, func(s Snapshot) bool { return s.FromTag && s.Fidelity == Memory }) {
		t.Fatal("expected a new actor restored from a memory tag")
	}
	_, err = child.runner.Prepare(ctx, child.owner, modelTurn("say hello"))
	expectRefusal(t, err, SessionMismatch)
	if !reflect.DeepEqual(child.status(child.runner.Inspect(ctx, parent.Execution)), parent) {
		t.Fatal("missing copied execution")
	}
	child.check(child.runner.BindFork(ctx, a.owner.SessionID, child.owner.SessionID))
	own := child.sleep(Memory)
	child.check(c.DeleteTag(ctx, tag))
	if own.FromTag || !slices.Contains(child.resume().Snapshots, own) {
		t.Fatal("missing child's own snapshot")
	}
	_, err = child.runner.Activate(ctx, parent.Execution)
	expectRefusal(t, err, SessionMismatch)
	held := child.status(child.runner.Prepare(ctx, child.owner, modelTurn("say hello")))
	child.status(child.runner.Activate(ctx, held.Execution))
	child.replay(held.Execution, 0, "finished")
}

// Revert can restore a reservation even after the turn has ended.
func testReservationRestore(t *testing.T, c *Client) {
	ctx := t.Context()
	a := restoreActor(t, c, "memory", "")
	initial := a.resume()
	held := a.status(a.runner.Prepare(ctx, a.owner, modelTurn("say hello")))
	snap := a.sleep(Memory)
	a.checkFork(held)
	before := a.resume()
	if before.LastAssignedGeneration <= initial.LastAssignedGeneration || !slices.Contains(before.Snapshots, snap) {
		t.Fatal("missing change during prepare")
	}
	// Deliberately activate once in this isolated experiment.
	active := a.status(a.runner.Activate(ctx, held.Execution))
	if active.State != Active {
		t.Fatal(active.State)
	}
	events := a.replay(held.Execution, 0, "finished")
	end := a.status(a.runner.Inspect(ctx, held.Execution))
	if end.State != Finished || end.Through != int64(len(events)) {
		t.Fatal("execution did not finish")
	}
	a.revert()
	after := a.resume()
	if before.UID != after.UID || before.LastAssignedGeneration != after.LastAssignedGeneration || !slices.Contains(after.Snapshots, snap) {
		t.Fatal("revert changed uid or generation")
	}
	back := a.status(a.runner.Inspect(ctx, held.Execution))
	if back.State != Prepared || back.Through != 0 {
		t.Fatal("expected a rewind to the reservation")
	}
	if a.status(a.runner.Stop(ctx, held.Execution)).State != Aborted {
		t.Fatal("reservation not revoked")
	}
	a.check(c.Delete(ctx, a.id, after.UID))
	_, err := c.Create(ctx, Request{Session: a.owner.SessionID, Harness: "memory"})
	a.check(err)
	a.last = Sandbox{}
	if a.resume().UID == initial.UID {
		t.Fatal("replacement kept the actor uid")
	}
	_, err = a.runner.Inspect(ctx, held.Execution)
	expectRefusal(t, err, ExecutionMissing)
}

func modelTurn(text string) Turn {
	return Turn{Prompt: said(text), Environment: map[string]string{
		"AVIARY_LLM_BASE_URL": "http://127.0.0.1:8080/v1",
		"AVIARY_LLM_MODEL":    "mock",
		"AVIARY_LLM_API_KEY":  "mock-llm-key",
		"AVIARY_LLM_HEADERS":  "{}",
	}}
}

func (a *restoreCase) replay(e Execution, after int64, until string) []Event {
	a.t.Helper()
	var events []Event
	done := errors.New("reached requested event")
	ctx, cancel := context.WithTimeout(a.t.Context(), 90*time.Second)
	defer cancel()
	err := a.runner.Replay(ctx, e, after, func(event Event) error {
		events = append(events, event)
		if event.Name == until {
			return done
		}
		if event.Name == "failed" || event.Name == "finished" {
			return errors.New("turn ended early")
		}
		return nil
	})
	if !errors.Is(err, done) {
		a.t.Fatalf("replay until %s after %d: %d events, %v", until, after, len(events), err)
	}
	a.t.Logf("%s at %d", until, events[len(events)-1].Seq)
	return events
}

func testWaitingRestore(t *testing.T, c *Client) {
	ctx := t.Context()
	a := restoreActor(t, c, "memory", "")
	before := a.resume()
	input := modelTurn(`use aviary show {"waits":"mail","ui":"<a2ui>\nsurface(\"mail\")\nroot = Text(\"Hi\")\n</a2ui>"}`)
	input.Surfaces = true
	e := a.status(a.runner.Prepare(ctx, a.owner, input)).Execution
	a.status(a.runner.Activate(ctx, e))
	prefix := a.replay(e, 0, "surface.waiting")
	waiting := a.status(a.runner.Inspect(ctx, e))
	other := restoreActor(t, c, "memory", "")
	other.resume()
	snap := a.sleep(Memory)
	// Wait for the local snapshot to detach, then occupy the original
	// worker and free the second one for the restore.
	for deadline := time.Now().Add(2 * time.Minute); a.observe().Node != ""; time.Sleep(time.Second) {
		if time.Now().After(deadline) {
			t.Fatal("local snapshot still attached")
		}
	}
	blocker := restoreActor(t, c, "memory", "")
	if blocker.resume().Node != before.Node {
		t.Fatal("could not occupy original node")
	}
	a.check(c.Delete(ctx, other.id, ""))
	after := a.resume()
	if before.Node == after.Node || before.UID != after.UID || !slices.Contains(after.Snapshots, snap) {
		t.Fatal("expected the same actor on a new node")
	}
	next := e
	next.Owner.ControlSeq++
	adopted := a.status(a.runner.Adopt(ctx, next))
	if adopted.State != Active || !slices.Equal(adopted.Waiting, []string{"1"}) || adopted.Through < waiting.Through {
		t.Fatal("restored question missing")
	}
	if !reflect.DeepEqual(prefix, a.replay(next, 0, "surface.waiting")) {
		t.Fatal("restored history differs")
	}
	_, err := a.runner.Stop(ctx, e)
	expectRefusal(t, err, StaleControl)
	a.check(a.runner.ReplySurface(ctx, next, "1", json.RawMessage(`{"text":"Send"}`)))
	rest := a.replay(next, adopted.Through, "finished")
	answered := slices.IndexFunc(rest, func(event Event) bool { return event.Name == "surface.answered" })
	if answered < 0 {
		t.Fatal("missing answer confirmation")
	}
	end := a.status(a.runner.Inspect(ctx, next))
	a.revert()
	a.resume()
	back := a.status(a.runner.Inspect(ctx, e))
	if !reflect.DeepEqual(back, waiting) {
		t.Fatal("expected a rewind to the previous writer and question")
	}
	expectRefusal(t, back.CheckReplay(end.Through), ReplayAhead)
	expectRefusal(t, a.runner.Replay(ctx, e, end.Through, func(Event) error { return errors.New("unexpected event") }), ReplayAhead)
	a.status(a.runner.Adopt(ctx, next))
	a.status(a.runner.Stop(ctx, next))
	alternate := a.replay(next, back.Through, "finished")
	seq := rest[answered].Seq
	if !slices.ContainsFunc(alternate, func(event Event) bool { return event.Seq == seq && event.Name == "surface.cancelled" }) {
		t.Fatal("expected cancellation at the same position as the original answer")
	}
	t.Logf("event %d changed from surface.answered to surface.cancelled", seq)
}
