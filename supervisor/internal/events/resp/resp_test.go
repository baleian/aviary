package resp_test

import (
	"context"
	"io"
	"net"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/valkey-io/valkey-go"

	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/events/eventstest"
	"aviary/supervisor/internal/events/resp"
)

var ctx = context.Background()

// connect connects to the test server for scheme.
func connect(t *testing.T, scheme string) events.Log {
	t.Helper()
	log, err := resp.Open(eventstest.URL(t, scheme))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(log.Close)
	return log
}

// open connects to the default test server.
func open(t *testing.T) events.Log {
	t.Helper()
	return connect(t, "valkey")
}

// The log passes the conformance tests on each server it is tested with.
func TestLog(t *testing.T) {
	for _, server := range []string{"valkey", "redis"} {
		t.Run(server, func(t *testing.T) {
			eventstest.Run(t, func(t *testing.T) events.Log { return connect(t, server) })
		})
	}
}

// Every stream that is open waits on a connection of its own, so what one of
// them takes counts a thousand times.
func TestMemoryOfWaitingReads(t *testing.T) {
	const reads = 100
	address := eventstest.URL(t, "valkey")
	options, err := valkey.ParseURL(address)
	if err != nil {
		t.Fatal(err)
	}
	options.DisableCache = true
	admin, err := valkey.NewClient(options)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	// Other tests read from the server too.
	name := uuid.NewString()
	log, err := resp.Open(address + "?client_name=" + name)
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	blocked := func() (n int) {
		clients, err := admin.Do(ctx, admin.B().ClientList().Build()).ToString()
		if err != nil {
			t.Fatal(err)
		}
		for client := range strings.Lines(clients) {
			if strings.Contains(client, " name="+name+" ") && strings.Contains(client, " cmd=xread ") {
				n++
			}
		}
		return
	}
	inUse := func() uint64 {
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return m.HeapInuse + m.StackInuse
	}
	waiting, stop := context.WithCancel(ctx)
	var all sync.WaitGroup
	defer all.Wait()
	defer stop()
	before := inUse()
	for range reads {
		all.Go(func() { _, _ = log.Read(waiting, uuid.New(), events.Start, time.Minute) })
	}
	for deadline := time.Now().Add(10 * time.Second); blocked() < reads; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d reads wait", blocked())
		}
	}
	if each := (int64(inUse()) - int64(before)) / reads; each > 256<<10 {
		t.Errorf("a read that waits takes %d KiB", each>>10)
	}
}

// Limit only this test's account. Other tests share the server.
func TestCheckWrites(t *testing.T) {
	for _, scheme := range []string{"valkey", "redis"} {
		t.Run(scheme, func(t *testing.T) {
			address := eventstest.URL(t, scheme)
			options, err := valkey.ParseURL(address)
			if err != nil {
				t.Fatal(err)
			}
			options.DisableCache = true
			admin, err := valkey.NewClient(options)
			if err != nil {
				t.Fatal(err)
			}
			defer admin.Close()
			user, password := uuid.NewString(), uuid.NewString()
			acl := func(command string, rules ...string) {
				t.Helper()
				if err := admin.Do(ctx, admin.B().Arbitrary("ACL").Args(command, user).Args(rules...).Build()).Error(); err != nil {
					t.Fatal(err)
				}
			}
			acl("SETUSER", "on", ">"+password, "~turn:*", "~{turn:*}:follower", "+@connection", "+cluster",
				"+eval", "+evalsha", "+get", "+type", "+set", "+pexpire", "+xadd", "+xdel")
			defer acl("DELUSER")
			endpoint, err := url.Parse(address)
			if err != nil {
				t.Fatal(err)
			}
			endpoint.User = url.UserPassword(user, password)
			log, err := resp.Open(endpoint.String())
			if err != nil {
				t.Fatal(err)
			}
			defer log.Close()
			if err := log.CheckWrites(ctx); err != nil {
				t.Fatal(err)
			}
			for _, command := range []string{"set", "pexpire", "xadd", "xdel"} {
				acl("SETUSER", "-"+command)
				if err := log.CheckWrites(ctx); err == nil {
					t.Errorf("ready without %s", command)
				}
				acl("SETUSER", "+"+command)
				if err := log.CheckWrites(ctx); err != nil {
					t.Fatalf("restored %s: %v", command, err)
				}
			}
		})
	}
}

func TestOpenKeepsThePasswordToItself(t *testing.T) {
	t.Parallel()
	_, err := resp.Open("valkey://default:secret@events:port")
	if err == nil {
		t.Fatal("Open with an invalid port succeeded")
	}
	if strings.Contains(err.Error(), "secret") {
		t.Errorf("error contains the password: %v", err)
	}
}

// Messages that are not IDs are ignored.
func TestWatchPassesOverWhatIsNoTurn(t *testing.T) {
	t.Parallel()
	log, channel := open(t), "tests:"+uuid.NewString()
	options, err := valkey.ParseURL(eventstest.URL(t, "valkey"))
	if err != nil {
		t.Fatal(err)
	}
	options.DisableCache = true
	client, err := valkey.NewClient(options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)

	watching, stop := context.WithCancel(ctx)
	t.Cleanup(stop)
	told := make(chan uuid.UUID, 100)
	go log.Watch(watching, channel, func(turn uuid.UUID) { told <- turn })
	// Announcements made before the watcher subscribes are lost, so the turn
	// is announced until it is heard.
	heard := func() {
		t.Helper()
		turn := uuid.New()
		deadline := time.After(10 * time.Second)
		for {
			if err := log.Announce(ctx, channel, turn); err != nil {
				t.Fatal(err)
			}
			select {
			case got := <-told:
				if got == turn {
					return
				}
			case <-time.After(20 * time.Millisecond):
			case <-deadline:
				t.Fatal("announcement not received")
			}
		}
	}
	heard()
	// The watcher keeps working after a message that is not a turn ID.
	if err := client.Do(ctx, client.B().Publish().Channel(channel).Message("not a turn").Build()).Error(); err != nil {
		t.Fatal(err)
	}
	heard()
}

// Without the server, Read fails instead of retrying, which would leave the
// reader of a turn's events waiting without an error.
func TestReadFailsWithoutTheServer(t *testing.T) {
	t.Parallel()
	address, err := url.Parse(eventstest.URL(t, "valkey"))
	if err != nil {
		t.Fatal(err)
	}
	// The connections go through a relay that the test can cut.
	relay, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := address.Host
	var mu sync.Mutex
	var connections []net.Conn
	go func() {
		for {
			incoming, err := relay.Accept()
			if err != nil {
				return
			}
			outgoing, err := net.Dial("tcp", server)
			if err != nil {
				incoming.Close()
				continue
			}
			mu.Lock()
			connections = append(connections, incoming, outgoing)
			mu.Unlock()
			go io.Copy(outgoing, incoming)
			go io.Copy(incoming, outgoing)
		}
	}()
	cut := func() {
		relay.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, connection := range connections {
			connection.Close()
		}
	}
	t.Cleanup(cut)

	address.Host = relay.Addr().String()
	log, err := resp.Open(address.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(log.Close)
	turn := uuid.New()
	if err := log.AppendSession(ctx, turn, "message.delta", `{"text":"hello"}`, false, time.Hour); err != nil {
		t.Fatal(err)
	}
	if recorded, err := log.Read(ctx, turn, events.Start, 0); err != nil || len(recorded) != 1 {
		t.Fatalf("Read through the relay = %d events, %v; want 1", len(recorded), err)
	}

	cut()
	for _, wait := range []time.Duration{time.Second, 0} {
		failed := make(chan error, 1)
		go func() {
			_, err := log.Read(ctx, turn, events.Start, wait)
			failed <- err
		}()
		select {
		case err := <-failed:
			if err == nil {
				t.Errorf("Read with wait %s returned no error without the server", wait)
			}
		case <-time.After(10 * time.Second):
			t.Errorf("Read with wait %s blocks without the server", wait)
		}
	}
}
