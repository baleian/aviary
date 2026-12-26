package app

import (
	"context"
	"errors"
	"net"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	extprocv3 "github.com/envoyproxy/go-control-plane/envoy/service/ext_proc/v3"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"aviary/supervisor/internal/sandbox"
)

// Even a worker or a deferred client close that ignores cancellation
// cannot keep Main waiting. The owner still closes in order if it resumes.
func TestRunServerShutdownLimit(t *testing.T) {
	for _, failure := range []bool{false, true} {
		name, delay := "signal", 5*time.Second
		if failure {
			name, delay = "listener", 0
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				release, closed := make(chan struct{}), make(chan struct{})
				var start time.Time
				err := runServer(ctx, 5*time.Second, func(ctx context.Context, stop context.CancelCauseFunc) error {
					defer close(closed)
					time.Sleep(time.Hour)
					start = time.Now()
					if failure {
						stop(net.ErrClosed)
					} else {
						cancel()
					}
					<-ctx.Done()
					<-release
					return nil
				})
				if !errors.Is(err, context.DeadlineExceeded) || failure && !errors.Is(err, net.ErrClosed) {
					t.Errorf("shutdown error = %v", err)
				}
				if elapsed := time.Since(start); elapsed != delay+shutdownTimeout+cleanupTimeout {
					t.Errorf("shutdown took %v", elapsed)
				}
				select {
				case <-closed:
					t.Error("client closed under a live worker")
				default:
				}
				close(release)
				<-closed
			})
		})
	}
}

// Hold an in-flight Substrate call past cancellation and the handover.
type pendingCall struct {
	started chan context.Context
	reply   chan struct{}
}

func holdCall(t *testing.T) pendingCall {
	c := pendingCall{make(chan context.Context, 1), make(chan struct{})}
	t.Cleanup(func() { close(c.reply) })
	return c
}

func (c pendingCall) hold(ctx context.Context) error {
	c.started <- ctx
	<-c.reply
	return ctx.Err()
}

func (c pendingCall) stopDuring(t *testing.T, stop func(), stopped <-chan error) error {
	t.Helper()
	select {
	case ctx := <-c.started:
		stop()
		select {
		case <-ctx.Done():
		case err := <-stopped:
			t.Fatalf("Supervisor returned without cancelling the call: %v", err)
		case <-time.After(patience):
			t.Fatal("call was not cancelled")
		}
	case <-time.After(patience):
		t.Fatal("call did not start")
	}
	select {
	case err := <-stopped:
		t.Fatalf("Supervisor returned with cleanup pending: %v", err)
	case <-time.After(handover + 100*time.Millisecond):
	}
	c.reply <- struct{}{}
	select {
	case err := <-stopped:
		return err
	case <-time.After(patience):
		t.Fatal("Supervisor did not stop after cleanup")
		return nil
	}
}

type suspending struct {
	sandboxes
	pendingCall
}

func (s suspending) Suspend(ctx context.Context, name string, durable bool) (sandbox.Sandbox, error) {
	return sandbox.Sandbox{}, s.hold(ctx)
}

func TestSupervisorReleasesSleepBeforeShutdown(t *testing.T) {
	t.Parallel()
	i := install(t)
	i.config.Idle = time.Millisecond
	call := holdCall(t)
	s, stop, stopped := i.start(i.listen(), suspending{i.service, call})
	defer stop()
	session, name := s.withWorkspace(nil)
	if err := call.stopDuring(t, stop, stopped); err != nil {
		t.Fatal(err)
	}
	ready, err := s.store.UseSandbox(t.Context(), uuid.MustParse(session), i.service.UID(name), 0)
	if err != nil || !ready {
		t.Fatalf("sleep reservation left behind: %v, %v", ready, err)
	}
}

type resuming struct {
	sandboxes
	pendingCall
}

func (s resuming) Resume(ctx context.Context, name string) (sandbox.Sandbox, error) {
	return sandbox.Sandbox{}, s.hold(ctx)
}

func TestSupervisorWaitsForDispatchResume(t *testing.T) {
	t.Parallel()
	i := install(t)
	call := holdCall(t)
	s, stop, stopped := i.start(i.listen(), resuming{i.service, call})
	defer stop()
	tell(t, s.remote(s.agent(), a2a.TransportProtocolHTTPJSON), saying("", "hello"))
	if err := call.stopDuring(t, stop, stopped); err != nil {
		t.Fatal(err)
	}
}

type creatingSpace struct {
	sandboxes
	pendingCall
}

func (s creatingSpace) CreateAtespace(ctx context.Context, name string) error {
	return s.hold(ctx)
}

func TestSupervisorListenerFailure(t *testing.T) {
	t.Parallel()
	i, client := declaring(t)
	call := holdCall(t)
	on := i.listen()
	_, stop, stopped := i.start(on, creatingSpace{i.service, call})
	defer stop()
	declare(t, client, "team")
	err := call.stopDuring(t, func() { on.metrics.Close() }, stopped)
	if !errors.Is(err, net.ErrClosed) {
		t.Fatalf("listener error lost: %v", err)
	}
	for _, listener := range []net.Listener{on.api, on.gateway} {
		if err := listener.Close(); !errors.Is(err, net.ErrClosed) {
			t.Errorf("%s still open: %v", listener.Addr(), err)
		}
	}
}

func TestHTTPShutdownWaitsForHandlers(t *testing.T) {
	for _, mode := range []string{"hijacked", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			on, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer on.Close()
			call := holdCall(t)
			server := newHTTPServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if mode == "hijacked" {
					conn, _, err := http.NewResponseController(w).Hijack()
					if err != nil {
						t.Error(err)
						return
					}
					defer conn.Close()
				}
				call.hold(r.Context())
			}))
			go server.Serve(on)
			conn, err := net.DialTimeout("tcp", on.Addr().String(), patience)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if _, err := conn.Write([]byte("GET / HTTP/1.1\r\nHost: test\r\n\r\n")); err != nil {
				t.Fatal(err)
			}
			drain, cancel := context.WithCancel(t.Context())
			defer cancel()
			var want error
			if mode == "timeout" {
				cancel()
				want = context.Canceled
			}
			stopped := make(chan error, 1)
			err = call.stopDuring(t, func() {
				go func() { stopped <- server.shutdown(drain) }()
			}, stopped)
			if !errors.Is(err, want) {
				t.Fatalf("shutdown: %v, want %v", err, want)
			}
		})
	}
}

// A Supervisor that is told to stop answers whoever waits for a task, and
// goes on serving agents until others have taken over.
func TestAgentsDuringHandover(t *testing.T) {
	usual := handover
	handover = 3 * time.Second
	defer func() { handover = usual }()
	i := install(t)
	s := i.supervisor()
	agent := s.agent()
	remote := s.remote(agent, a2a.TransportProtocolHTTPJSON)
	waiting := sending(t, remote, saying("", "wait for me"))
	i.service.Turn(t).Tell("started", started)
	asked, _ := s.approval(remote, "ask me")
	running := tell(t, remote, saying("", "stop me"))
	i.service.TurnWith(t, string(running.ID)).Tell("started", started)
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.stop()
	}()
	if got := waiting(); got.Status.State != a2a.TaskStateWorking {
		t.Errorf("a call that waited: %s", got.Status.State)
	}
	if response, err := httpClient.Get(s.api + "/healthz"); err != nil || !response.Close {
		t.Errorf("a connection goes on: %+v, %v", response, err)
	}
	if got := task(t, remote, running.ID); got.Status.State != a2a.TaskStateWorking {
		t.Errorf("a task: %s", got.Status.State)
	}
	if got := tell(t, remote, saying("", "one more")); got.Status.State != a2a.TaskStateSubmitted {
		t.Errorf("a new message: %s", got.Status.State)
	}
	result, err := remote.SendMessage(t.Context(), &a2a.SendMessageRequest{Message: answering(t, asked, "1", "once")})
	if err != nil || result.(*a2a.Task).Status.State != a2a.TaskStateWorking {
		t.Errorf("an answer: %v, %v", result, err)
	}
	if got, err := remote.CancelTask(t.Context(), &a2a.CancelTaskRequest{ID: running.ID}); err != nil || got.ID != running.ID {
		t.Errorf("a cancellation: %v, %v", got, err)
	}
	stream := receiving(t, remote.SubscribeToTask(t.Context(), &a2a.SubscribeToTaskRequest{ID: running.ID}))
	if got := expect[*a2a.Task](stream); got.ID != running.ID {
		t.Errorf("a stream: %v", got)
	}
	select {
	case <-done:
		t.Error("the handover was over before the requests")
	default:
	}
	<-done
}

type waitingGateway struct {
	extprocv3.UnimplementedExternalProcessorServer
	ready chan struct{}
}

func (g waitingGateway) Process(stream extprocv3.ExternalProcessor_ProcessServer) error {
	close(g.ready)
	_, err := stream.Recv()
	return err
}

func TestGatewayShutdownInterruptsIdleStream(t *testing.T) {
	t.Parallel()
	on, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	defer server.Stop()
	ready := make(chan struct{})
	extprocv3.RegisterExternalProcessorServer(server, waitingGateway{ready: ready})
	go server.Serve(on)
	client, err := grpc.NewClient(on.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	stream, err := extprocv3.NewExternalProcessorClient(client).Process(ctx)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal("gateway did not receive the stream")
	}
	drain, done := context.WithTimeout(ctx, 50*time.Millisecond)
	defer done()
	if err := stopGateway(drain, server); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("shutdown with an open stream: %v", err)
	}
	if _, err := stream.Recv(); err == nil || ctx.Err() != nil {
		t.Fatalf("gateway did not close the stream: %v, client: %v", err, ctx.Err())
	}
}
