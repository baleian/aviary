package app

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
)

// Keep just one turn queued at a time. Cancelling it makes room in the
// queue, but its message still occupies storage.
func TestStorageAcrossSupervisors(t *testing.T) {
	t.Parallel()
	i, issuer := signingIn(t)
	i.config.Storage = store.StorageLimits{RecordBytes: 2 << 20, FileBytes: 2 << 20}
	second := *i
	second.store = storetest.Open(t, i.database)
	a := i.supervisor()
	token := func(subject string) string {
		return issuer.TokenWith(t, map[string]any{"sub": subject, "groups": []string{"aviary-admins"}})
	}
	alice, bob := token("alice"), token("bob")
	agent := a.agentAs(alice)
	first := a.remoteAs(agent, alice)
	head, runner := a.approval(first, "hold")
	id := uuid.MustParse(string(head.ID))
	before, err := i.store.Turn(t.Context(), id)
	if err != nil || before.ExecutionID == uuid.Nil {
		t.Fatal(before, err)
	}
	b := second.supervisor()
	clients := []*a2aclient.Client{first, b.remoteVia(agent, a2a.TransportProtocolJSONRPC, bearing{alice, httpClient.Transport})}

	upload := "/v1/agents/" + agent + "/files?name=notes"
	body := strings.Repeat("x", 1<<20)
	var file v1.File
	if status, _ := b.requestAs(bob, "POST", upload, body, &file); status != http.StatusCreated {
		t.Fatal(status)
	}
	original := tell(t, b.remoteAs(agent, bob), naming("", "read", file.URL))
	other := i.service.TurnWith(t, string(original.ID))
	other.Tell("started", started)
	other.Tell("finished", finished)
	eventually(t, "source complete", func() bool { return i.recorded(original.ID) })
	for _, s := range []*supervisor{a, b} {
		if status, _ := s.requestAs(alice, "POST", upload, body, nil); status != http.StatusCreated {
			t.Fatal(status)
		}
	}
	var failure v1.Error
	if status, _ := a.requestAs(alice, "POST", upload, body, &failure); status != http.StatusTooManyRequests || failure.Code != "storage_full" {
		t.Errorf("%s after two 1 MiB uploads: %d %s", upload, status, failure.Code)
	}
	if n := len(i.objects.Keys("aviary", "spaces/")); n != 3 {
		t.Errorf("stored objects = %d, want 3", n)
	}
	if status, _ := b.requestAs(bob, "POST", upload, body, nil); status != http.StatusCreated {
		t.Error("other uploader", status)
	}
	sent := 0
	for j := range 12 {
		message := saying(head.ContextID, body[:256<<10])
		task, err := clients[j%2].SendMessage(t.Context(), &a2a.SendMessageRequest{Message: message, Config: &a2a.SendMessageConfig{ReturnImmediately: true}})
		if err != nil {
			if !errors.Is(err, a2a.ErrServerError) || codeOf(err) != "storage_full" {
				t.Fatal(err)
			}
			break
		}
		sent++
		if _, err := clients[1-j%2].CancelTask(t.Context(), &a2a.CancelTaskRequest{ID: task.(*a2a.Task).ID}); err != nil {
			t.Fatal(err)
		}
	}
	if sent != 7 {
		t.Errorf("kept %d cancelled 256 KiB messages on a 2 MiB budget, want 7", sent)
	}
	// Cross the limit with output before the handoff. The new writer
	// must still be able to record an answer and the final outcome.
	runner.Tell("message.delta", map[string]string{"text": body[:256<<10]})
	eventually(t, "next small message would exceed the limit", func() bool {
		got, err := i.store.Turn(t.Context(), id)
		return err == nil && got.LastOutputSeq > before.LastOutputSeq
	})
	for _, client := range clients {
		var failure error
		for event, err := range client.SendStreamingMessage(t.Context(), &a2a.SendMessageRequest{Message: saying("", "one more")}) {
			if event != nil {
				t.Fatalf("streamed an unadmitted task: %v", event)
			}
			failure = err
		}
		if !errors.Is(failure, a2a.ErrServerError) || codeOf(failure) != "storage_full" {
			t.Fatalf("refused stream: %v", failure)
		}
	}
	a.stop()
	tell(t, clients[1], answering(t, head, "1", "once"))
	runner.Answered(t)
	runner.Tell("approval.resolved", map[string]string{"id": "1", "outcome": "selected", "option_id": "once"})
	runner.Tell("finished", finished)
	eventually(t, "admitted turn complete", func() bool { return i.recorded(head.ID) })
	after, err := second.store.Turn(t.Context(), id)
	if err != nil || after.ExecutionID != before.ExecutionID || after.RecordIncomplete || after.State != store.TurnCompleted {
		t.Fatal(after, err)
	}
	tell(t, b.remoteAs(agent, bob), saying("", "still admitted"))
}

func TestStorageRateAcrossBindings(t *testing.T) {
	t.Parallel()
	i, issuer := signingIn(t)
	i.config.Storage.ActionsPerMinute = 1
	s := i.supervisor()
	token := issuer.TokenWith(t, map[string]any{"sub": "alice", "groups": []string{"aviary-admins"}})
	agent := s.agentAs(token)
	path := "/v1/agents/" + agent + "/files?name=notes"
	if status, _ := s.requestAs(token, "POST", path, "one", nil); status != http.StatusCreated {
		t.Fatal(status)
	}
	for _, binding := range bindings {
		c := s.remoteVia(agent, binding, bearing{token, httpClient.Transport})
		_, err := c.SendMessage(t.Context(), &a2a.SendMessageRequest{Message: saying("", "two"), Config: &a2a.SendMessageConfig{ReturnImmediately: true}})
		if !errors.Is(err, a2a.ErrServerError) || codeOf(err) != "storage_rate" {
			t.Fatalf("%s: %v", binding, err)
		}
	}
	var failure v1.Error
	if status, _ := s.requestAs(token, "POST", path, "three", &failure); status != http.StatusTooManyRequests || failure.Code != "storage_rate" {
		t.Fatal(status, failure)
	}
}
