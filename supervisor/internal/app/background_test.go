package app

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
)

// background plays the Runner of a session for what outlives its turns: it
// keeps the session's events for whichever Supervisor reads them, and passes
// on the commands that it gets.
type background struct {
	pos      store.SessionPosition
	commands chan workCommand

	mu    sync.Mutex
	told  []string
	grown chan struct{}
}

type workCommand struct {
	op      string
	After   int
	Work    int64
	Request string
	Option  string `json:"option_id"`
}

func (i *installation) background() *background {
	i.service.KeepProcesses()
	b := &background{
		pos: store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}, commands: make(chan workCommand, 100), grown: make(chan struct{}),
	}
	i.service.SessionControl = func(w http.ResponseWriter, req *http.Request, op string, body json.RawMessage) {
		command := workCommand{op: op}
		if err := json.Unmarshal(body, &command); err != nil {
			i.t.Error(err)
		}
		switch op {
		case "session_events":
			w.Header().Set("Content-Type", "text/event-stream")
			for after := command.After; ; after++ {
				w.(http.Flusher).Flush()
				event, ok := b.event(req.Context(), after)
				if !ok {
					return
				}
				fmt.Fprint(w, event)
			}
		case "stop_work", "answer_session_approval":
			b.commands <- command
		}
		w.WriteHeader(http.StatusNoContent)
	}
	return b
}

// event returns the event after the position once there is one.
func (b *background) event(ctx context.Context, after int) (string, bool) {
	for {
		b.mu.Lock()
		told, grown := b.told, b.grown
		b.mu.Unlock()
		if after < len(told) {
			return told[after], true
		}
		select {
		case <-grown:
		case <-ctx.Done():
			return "", false
		}
	}
}

// tell appends an event of the work that begins at the position, or of new
// work if it is 0, and returns the event's position.
func (b *background) tell(work int64, turn a2a.TaskID, name, data string, bodies ...v1.Body) int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pos.Through++
	if work == 0 {
		work = b.pos.Through
	}
	origin := ""
	if turn != "" {
		origin = fmt.Sprintf(`,"turn_id":%q`, turn)
	}
	named := ""
	if len(bodies) > 0 {
		refs, _ := json.Marshal(bodies)
		named = `,"bodies":` + string(refs)
	}
	b.add(name, fmt.Sprintf(`{"harness_id":%q,"session_id":"s","work":{"start":%d%s},"data":%s%s}`, b.pos.Harness, work, origin, data, named))
	return b.pos.Through
}

func (b *background) add(name, data string) {
	b.told = append(b.told, fmt.Sprintf("id: %d\nevent: %s\ndata: %s\n\n", b.pos.Through, name, data))
	close(b.grown)
	b.grown = make(chan struct{})
}

// body tells the pieces of a long value ahead of the event that names it, and
// returns how that event names it at the place.
func (b *background) body(at, value string) v1.Body {
	b.mu.Lock()
	defer b.mu.Unlock()
	body := v1.Body{At: at, ID: strconv.FormatInt(b.pos.Through+1, 10), End: int64(len(value))}
	for start := 0; start < len(value); start += 256 << 10 {
		b.pos.Through++
		piece, _ := json.Marshal(map[string]any{"body": body.ID, "start": start, "text": value[start:min(start+256<<10, len(value))]})
		b.add("body", string(piece))
	}
	return body
}

// command returns the next command. One without a confirmation is repeated.
func (b *background) command(t *testing.T) workCommand {
	t.Helper()
	select {
	case command := <-b.commands:
		return command
	case <-time.After(patience):
		t.Fatal("the runner got no command")
		return workCommand{}
	}
}

func (b *background) started() map[string]any {
	return map[string]any{"harness_session_id": "s", "session_stream": b.position()}
}

func (b *background) finished() map[string]any {
	return map[string]any{"stop_reason": "end_turn", "session_stream": b.position()}
}

func (b *background) position() store.SessionPosition {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.pos
}

// streamed is an event of a session's stream as the server sent it.
type streamed struct {
	name string
	data json.RawMessage
}

// watchSession reads the session's stream until the test ends.
func (s *supervisor) watchSession(token, session string) <-chan streamed {
	s.t.Helper()
	request, err := http.NewRequestWithContext(s.t.Context(), http.MethodGet, s.api+"/v1/sessions/"+session+"/events", nil)
	if err != nil {
		s.t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := httpClient.Do(request)
	if err != nil || response.StatusCode != http.StatusOK {
		s.t.Fatal(response, err)
	}
	events := make(chan streamed, 1000)
	go func() {
		defer close(events)
		defer response.Body.Close()
		lines := bufio.NewScanner(response.Body)
		lines.Buffer(nil, 1<<20)
		var event streamed
		for lines.Scan() {
			switch line := lines.Text(); {
			case strings.HasPrefix(line, "event: "):
				event.name = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				event.data = json.RawMessage(strings.TrimPrefix(line, "data: "))
			case line == "" && event.name != "":
				events <- event
				event = streamed{}
			}
		}
	}()
	return events
}

// until returns the first event with the name that holds, skipping others.
func until[T any](t *testing.T, events <-chan streamed, name string, holds func(T) bool) T {
	t.Helper()
	deadline := time.After(patience)
	for {
		select {
		case event, open := <-events:
			if !open {
				t.Fatalf("the stream ended before a %s event", name)
			}
			if event.name != name {
				continue
			}
			var data T
			if err := json.Unmarshal(event.data, &data); err != nil {
				t.Fatal(err)
			}
			if holds(data) {
				return data
			}
		case <-deadline:
			t.Fatalf("no %s event holds", name)
		}
	}
}

func anyWork[T any](T) bool { return true }

// Two commands outlive the turn that started them. While the next turn runs,
// stopping one leaves the other and the turn alone, and the output and the
// state of both reach clients of another Supervisor. What the agent then says
// by itself follows the newest turn.
func TestBackgroundWork(t *testing.T) {
	t.Parallel()
	i, issuer := signingIn(t)
	b := i.background()
	s := i.supervisor()
	alice := issuer.TokenWith(t, map[string]any{"sub": "alice", "groups": []string{"aviary-admins"}})
	root := issuer.TokenWith(t, map[string]any{"sub": "root", "groups": []string{"aviary-admins"}, "name": "Root"})
	agent, _ := s.delegationAgents(alice)
	first, err := s.sendAs(alice, agent, saying("", "start two servers"))
	if err != nil {
		t.Fatal(err)
	}
	// This Supervisor does not follow the session.
	other := i.supervisor()
	at := "/v1/sessions/" + first.ContextID
	runner := i.service.TurnWith(t, string(first.ID))
	runner.Tell("started", b.started())
	a := b.tell(0, first.ID, "terminal.update", `{"terminalId":"a","command":"npm run dev","capabilities":{"cancel":{}}}`)
	web := b.tell(0, first.ID, "terminal.update", `{"terminalId":"b","command":"go run ./web","capabilities":{"cancel":{}}}`)
	runner.Tell("finished", b.finished())

	var listed v1.SessionWork
	eventually(t, "both commands outlive the turn", func() bool {
		s.requestAs(alice, http.MethodGet, at+"/work", "", &listed)
		return len(listed.Work) == 2 && task(t, s.remoteAs(agent, alice), first.ID).Status.State == a2a.TaskStateCompleted
	})
	work := listed.Work[0]
	if work.Kind != v1.WorkTerminal || work.Title != "npm run dev" || work.TerminalID != "a" || work.State != v1.WorkRunning || work.TurnID != string(first.ID) || work.TurnSeq != 1 ||
		!work.Cancellable || work.EndedAt != nil || listed.Tracked == nil || !*listed.Tracked {
		t.Fatalf("listed %+v, tracked %v", work, listed.Tracked)
	}
	kept := listed.Work[1]
	events := other.watchSession(root, first.ContextID)
	if shown := until(t, events, "session", anyWork[v1.Session]); shown.Background == nil || *shown.Background != (v1.Background{Running: 2}) {
		t.Errorf("background = %+v", shown.Background)
	}
	if shown := until(t, events, "background", anyWork[v1.SessionWork]); len(shown.Work) != 2 {
		t.Errorf("the stream begins with %+v", shown)
	}

	// The space tells of a session that only work beside its turns goes on in it.
	inBackground := func(want int64, when string) {
		t.Helper()
		const space = "/v1/spaces/default/sessions"
		var stats v1.SessionStats
		s.requestAs(alice, http.MethodGet, space+"/stats", "", &stats)
		var found v1.Sessions
		s.requestAs(alice, http.MethodGet, space+"?status=background&order=active", "", &found)
		if stats.Total.Background != want || stats.Total.Idle != 0 || len(found.Sessions) != int(want) || want > 0 && found.Sessions[0].ID != first.ContextID {
			t.Errorf("%s: %d in the background and %d idle, listed %+v, want %d", when, stats.Total.Background, stats.Total.Idle, found.Sessions, want)
		}
	}
	inBackground(1, "once the turn is over")

	second, err := s.sendAs(alice, agent, saying(first.ContextID, "meanwhile"))
	if err != nil {
		t.Fatal(err)
	}
	inBackground(0, "with a turn")
	runner = i.service.TurnWith(t, string(second.ID))
	runner.Tell("started", b.started())
	var asked v1.Work
	if status, _ := other.requestAs(root, http.MethodPost, at+"/work/"+work.ID+"/cancel", "", &asked); status != http.StatusOK {
		t.Fatal("an administrator could not stop the command", status)
	}
	if asked.EndedAt != nil || asked.Cancel == nil || asked.Cancel.By == nil || asked.Cancel.By.Subject != "root" || !asked.Cancel.ConfirmBy.After(asked.Cancel.At) {
		t.Errorf("asked to stop: %+v", asked)
	}
	if command := b.command(t); command.op != "stop_work" || command.Work != a {
		t.Errorf("the runner got %+v, want to stop %d", command, a)
	}
	until(t, events, "work", func(w v1.Work) bool { return w.ID == work.ID && w.Cancel != nil && w.EndedAt == nil })

	// The other command goes on, and is read from where the client was.
	var page v1.WorkEvents
	other.requestAs(root, http.MethodGet, at+"/work/"+kept.ID+"/events", "", &page)
	if len(page.Events) != 1 || page.First != web || page.Last != web || page.More {
		t.Fatalf("events of the other command: %+v", page)
	}
	b.tell(web, first.ID, "terminal.output", `{"terminalId":"b","data":"`+base64.StdEncoding.EncodeToString([]byte("listening"))+`"}`)
	eventually(t, "the output is told and read", func() bool {
		until(t, events, "output", anyWork[struct{}])
		other.requestAs(root, http.MethodGet, fmt.Sprintf("%s/work/%s/events?after=%d", at, kept.ID, web), "", &page)
		return len(page.Events) == 1 && page.Events[0].Type == "terminal.output" && page.Last > web
	})
	// What it prints beyond its room is not kept, while it goes on.
	storetest.Exec(t, i.database, "update session_generation set bytes = $1", store.MaxTurnBytes*3/4)
	b.tell(web, first.ID, "terminal.output", `{"terminalId":"b","data":"YQ=="}`)
	if full := until(t, events, "work", func(w v1.Work) bool { return w.ID == kept.ID }); !full.OutputTruncated || full.State != v1.WorkRunning {
		t.Errorf("printed too much: %+v", full)
	}
	b.tell(a, first.ID, "terminal.update", `{"terminalId":"a","exitStatus":{}}`)
	ended := until(t, events, "work", func(w v1.Work) bool { return w.EndedAt != nil })
	if ended.ID != work.ID || ended.State != v1.WorkEnded || ended.Cancel == nil {
		t.Errorf("ended %+v", ended)
	}
	if status, _ := s.requestAs(alice, http.MethodPost, at+"/work/"+work.ID+"/cancel", "", &asked); status != http.StatusOK || asked.EndedAt == nil || asked.Cancel.By.Subject != "root" {
		t.Errorf("stop a command that has ended: status %d, %+v", status, asked)
	}
	if s.requestAs(alice, http.MethodGet, at+"/work", "", &listed); len(listed.Work) != 1 || listed.Work[0].ID != kept.ID || listed.Work[0].State != v1.WorkRunning {
		t.Errorf("goes on: %+v", listed.Work)
	}
	if s.requestAs(alice, http.MethodGet, at+"/work?ended=true", "", &listed); len(listed.Work) != 1 || listed.Work[0].ID != work.ID || listed.Total != 1 {
		t.Errorf("ended: %+v", listed)
	}
	if state := task(t, s.remoteAs(agent, alice), second.ID).Status.State; state != a2a.TaskStateWorking {
		t.Errorf("the turn is %s after a command was stopped", state)
	}
	runner.Tell("finished", b.finished())

	response := b.tell(0, "", "parent.running", `{"capabilities":{"cancel":{}}}`)
	for _, text := range []string{"The first ", "server ", "stopped."} {
		b.tell(response, "", "message.delta", fmt.Sprintf(`{"text":%q,"message_id":"m1"}`, text))
	}
	b.tell(response, "", "parent.idle", `{"stopReason":"end_turn","usage":{"total_tokens":18,"input_tokens":11,"output_tokens":7}}`)
	told := until(t, events, "work", func(w v1.Work) bool { return w.Kind == v1.WorkResponse && w.EndedAt != nil })
	if told.TurnID != string(second.ID) || told.StopReason != "end_turn" {
		t.Errorf("the response %+v does not follow the newest turn", told)
	}
	// It is about the command of the turn before.
	if told.Continues || told.Usage == nil || *told.Usage != (v1.Usage{TotalTokens: 18, InputTokens: 11, OutputTokens: 7}) {
		t.Errorf("the response continues its turn: %v, and took %+v", told.Continues, told.Usage)
	}
	// A client that comes back learns how the response ended.
	if again := until(t, other.watchSession(root, first.ContextID), "background", anyWork[v1.SessionWork]); again.Response == nil ||
		again.Response.ID != told.ID || again.Response.EndedAt == nil || len(again.Work) != 1 {
		t.Errorf("the next stream begins with %+v", again)
	}
	var shown v1.Session
	if other.requestAs(root, http.MethodGet, at, "", &shown); shown.Usage != (v1.Usage{TotalTokens: 18, InputTokens: 11, OutputTokens: 7}) {
		t.Errorf("usage with the response = %+v", shown.Usage)
	}
	var turns v1.Turns
	other.requestAs(root, http.MethodGet, at+"/turns", "", &turns)
	if len(turns.Turns) != 2 || len(turns.Turns[1].FollowUps) != 0 || len(turns.Turns[0].FollowUps) != 1 || turns.Turns[0].EarlierFollowUps {
		t.Fatalf("turns = %+v", turns.Turns)
	}
	said := turns.Turns[0].FollowUps[0].Events
	if said == nil || said.More || len(said.Events) != 1 || string(said.Events[0].Data) != `{"text":"The first server stopped.","message_id":"m1"}` {
		t.Errorf("the agent said %+v", said)
	}
	var earlier v1.FollowUps
	other.requestAs(root, http.MethodGet, at+"/turns/"+string(second.ID)+"/follow-ups?before="+told.ID, "", &earlier)
	if earlier.FollowUps == nil || len(earlier.FollowUps) != 0 || earlier.Earlier {
		t.Errorf("before the first response: %+v", earlier)
	}
}

// A list of turns that has no room for what the agent said leaves that out,
// rather than tell of a response without words. It is read on its own.
func TestFollowUpsWithoutRoom(t *testing.T) {
	t.Parallel()
	i := install(t)
	b := i.background()
	s := i.supervisor()
	turn := tell(t, s.remote(s.agent(), a2a.TransportProtocolJSONRPC), saying("", "watch"))
	runner := i.service.Turn(t)
	runner.Tell("started", b.started())
	b.tell(0, turn.ID, "terminal.update", `{"terminalId":"job","command":"make watch"}`)
	runner.Tell("finished", b.finished())
	const responses = 6
	for n := range responses {
		response := b.tell(0, "", "parent.running", "{}")
		b.tell(response, "", "message.delta", fmt.Sprintf(`{"text":"%d %s"}`, n, strings.Repeat("x", 220<<10)))
		b.tell(response, "", "parent.idle", "{}")
	}
	at := "/v1/sessions/" + turn.ContextID
	var turns v1.Turns
	eventually(t, "the responses are listed", func() bool {
		turns = v1.Turns{}
		s.request(http.MethodGet, at+"/turns", "", &turns)
		listed := turns.Turns[0].FollowUps
		return len(listed) == responses && listed[responses-1].EndedAt != nil
	})
	listed := turns.Turns[0].FollowUps
	for n, response := range listed {
		if has := response.Events != nil; has != (n >= 2) || has && (len(response.Events.Events) != 1 || response.Events.More) {
			t.Errorf("response %d is listed with %v events", n, has)
		}
	}
	var page v1.WorkEvents
	s.request(http.MethodGet, at+"/work/"+listed[0].ID+"/events", "", &page)
	if len(page.Events) != 1 || !strings.HasPrefix(string(page.Events[0].Data), `{"text":"0 x`) || page.More {
		t.Errorf("the first response alone has %d events, more %v", len(page.Events), page.More)
	}
}

// A response that gets pictures is listed with all of its steps. Each picture
// is read on its own, by whoever reads the session.
func TestFollowUpMedia(t *testing.T) {
	t.Parallel()
	i, issuer := signingIn(t)
	b := i.background()
	s := i.supervisor()
	alice := issuer.TokenWith(t, map[string]any{"sub": "alice", "groups": []string{"aviary-admins"}})
	stranger := issuer.TokenWith(t, map[string]any{"sub": "mallory"})
	agent, _ := s.delegationAgents(alice)
	turn, err := s.sendAs(alice, agent, saying("", "draw two birds"))
	if err != nil {
		t.Fatal(err)
	}
	runner := i.service.TurnWith(t, string(turn.ID))
	runner.Tell("started", b.started())
	draw := b.tell(0, turn.ID, "terminal.update", `{"terminalId":"draw","command":"sleep 20"}`)
	runner.Tell("finished", b.finished())
	b.tell(draw, turn.ID, "terminal.update", `{"terminalId":"draw","exitStatus":{}}`)
	response := b.tell(0, "", "parent.running", "{}")
	pictures := []string{strings.Repeat("robin", 60<<10), strings.Repeat("heron", 60<<10)}
	var drawn []v1.Body
	for n, picture := range pictures {
		// The result of the call and what it shows are the same picture.
		body := b.body("/content/1/data", base64.StdEncoding.EncodeToString([]byte(picture)))
		output := body
		output.At = "/output"
		drawn = append(drawn, body)
		b.tell(response, "", "tool.update", fmt.Sprintf(
			`{"id":"%d","status":"completed","content":[{"type":"text","text":"Drawn"},{"type":"image","mimeType":"image/png","data":""}],"output":""}`, n), body, output)
	}
	b.tell(response, "", "message.delta", `{"text":"Two birds."}`)
	b.tell(response, "", "parent.idle", "{}")

	at := "/v1/sessions/" + turn.ContextID
	var turns v1.Turns
	eventually(t, "the response is listed", func() bool {
		turns = v1.Turns{}
		s.requestAs(alice, http.MethodGet, at+"/turns", "", &turns)
		listed := turns.Turns[0].FollowUps
		return len(listed) == 1 && listed[0].EndedAt != nil
	})
	work := turns.Turns[0].FollowUps[0]
	if work.Events == nil || work.Events.More || len(work.Events.Events) != 3 {
		t.Fatalf("listed with %+v", work.Events)
	}
	if !work.Continues {
		t.Error("the response does not continue the turn whose command ended")
	}
	read := func(token, path, within string) (*http.Response, string) {
		t.Helper()
		return s.readAs(token, at+"/work/"+work.ID+"/bodies/"+path, within)
	}
	for n, picture := range pictures {
		event := work.Events.Events[n]
		if len(event.Data) > 200 || len(event.Bodies) != 2 || event.Bodies[0] != drawn[n] || event.Bodies[1].ID != drawn[n].ID {
			t.Errorf("picture %d is listed as %+v %s", n, event, event.Data)
		}
		media := fmt.Sprintf("%s?end=%d&decode=base64", drawn[n].ID, drawn[n].End)
		if response, body := read(alice, media, ""); response.StatusCode != http.StatusOK || body != picture ||
			!strings.HasPrefix(response.Header.Get("Content-Disposition"), "attachment") || response.Header.Get("Content-Security-Policy") != "sandbox" {
			t.Errorf("picture %d is %d bytes: %s %v", n, len(body), response.Status, response.Header)
		}
		if response, body := read(alice, media, "bytes=0-4"); response.StatusCode != http.StatusPartialContent || body != picture[:5] {
			t.Errorf("picture %d begins with %q: %s", n, body, response.Status)
		}
		if response, _ := read(stranger, media, ""); response.StatusCode != http.StatusNotFound && response.StatusCode != http.StatusForbidden {
			t.Errorf("a stranger reads picture %d: %s", n, response.Status)
		}
	}
	for path, status := range map[string]int{"9999?end=5": http.StatusGone, drawn[0].ID + "?end=99999999": http.StatusGone, drawn[0].ID: http.StatusBadRequest} {
		if response, _ := read(alice, path, ""); response.StatusCode != status {
			t.Errorf("read %s: %s, want %d", path, response.Status, status)
		}
	}
}

// readAs reads what is at the path, or the range of it that within names.
func (s *supervisor) readAs(token, path, within string) (*http.Response, string) {
	s.t.Helper()
	request, err := http.NewRequestWithContext(s.t.Context(), http.MethodGet, s.api+path, nil)
	if err != nil {
		s.t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+token)
	if within != "" {
		request.Header.Set("Range", within)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		s.t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		s.t.Fatal(err)
	}
	return response, string(body)
}

// A response can get more pictures than there is room for. Those that do not
// fit are told of without their bytes, and nothing else is lost.
func TestFollowUpWithManyPictures(t *testing.T) {
	t.Parallel()
	i := install(t)
	b := i.background()
	s := i.supervisor()
	turn := tell(t, s.remote(s.agent(), a2a.TransportProtocolJSONRPC), saying("", "draw many"))
	runner := i.service.TurnWith(t, string(turn.ID))
	runner.Tell("started", b.started())
	b.tell(0, turn.ID, "terminal.update", `{"terminalId":"server","command":"npm run dev"}`)
	runner.Tell("finished", b.finished())
	response := b.tell(0, "", "parent.running", "{}")
	const pictures = 60
	for n := range pictures {
		body := b.body("/content/0/data", picture(n, 350<<10))
		b.tell(response, "", "tool.update", fmt.Sprintf(`{"id":"%d","status":"completed","content":[{"type":"image","mimeType":"image/png","data":""}]}`, n), body)
	}
	b.tell(response, "", "message.delta", `{"text":"Here they are."}`)
	b.tell(response, "", "parent.idle", `{"stopReason":"end_turn"}`)

	at := "/v1/sessions/" + turn.ContextID
	var turns v1.Turns
	// The race detector takes many seconds for this many bytes.
	eventuallyWithin(t, time.Minute, "the response ends", func() bool {
		turns = v1.Turns{}
		s.request(http.MethodGet, at+"/turns", "", &turns)
		listed := turns.Turns[0].FollowUps
		return len(listed) == 1 && listed[0].EndedAt != nil
	})
	work := turns.Turns[0].FollowUps[0]
	if work.State != v1.WorkEnded || work.StopReason != "end_turn" {
		t.Fatalf("the response is %q, stopped for %q", work.State, work.StopReason)
	}
	var background v1.SessionWork
	if s.request(http.MethodGet, at+"/work", "", &background); len(background.Work) != 1 || background.Work[0].State != v1.WorkRunning {
		t.Errorf("the other command is %+v", background.Work)
	}
	events := work.Events.Events
	if len(events) != pictures+1 || !strings.Contains(string(events[pictures].Data), "Here they are.") {
		t.Fatalf("listed with %d events, the last of which is %s", len(events), events[len(events)-1].Data)
	}
	kept := 0
	for n, event := range events[:pictures] {
		if len(event.Bodies) != 1 || len(event.Data) > 200 {
			t.Fatalf("picture %d is listed as %s with %+v", n, event.Data, event.Bodies)
		}
		// A list tells what can still be read apart from what is gone.
		body := event.Bodies[0]
		if !body.Dropped {
			kept++
		}
		if n != kept-1 && !body.Dropped {
			t.Errorf("picture %d is kept after one that is not", n)
		}
		status := s.request(http.MethodGet, fmt.Sprintf("%s/work/%s/bodies/%s?end=%d&decode=base64", at, work.ID, body.ID, body.End), "", nil)
		if want := map[bool]int{false: http.StatusOK, true: http.StatusGone}[body.Dropped]; status != want {
			t.Errorf("reading picture %d, dropped %v: %d", n, body.Dropped, status)
		}
	}
	if kept < 45 || kept == pictures {
		t.Errorf("kept %d of %d pictures", kept, pictures)
	}
}

// picture returns bytes that look like those of no other, in base64.
func picture(n, size int) string {
	random := rand.NewChaCha8([32]byte{byte(n)})
	bytes := make([]byte, size)
	_, _ = random.Read(bytes)
	return base64.StdEncoding.EncodeToString(bytes)
}

// Only the owner answers what background work asks. Others can read the
// request, and an administrator can stop the work but not decide for it.
func TestBackgroundApprovals(t *testing.T) {
	t.Parallel()
	i, issuer := signingIn(t)
	b := i.background()
	s := i.supervisor()
	alice := issuer.TokenWith(t, map[string]any{"sub": "alice", "groups": []string{"aviary-admins"}})
	root := issuer.TokenWith(t, map[string]any{"sub": "root", "groups": []string{"aviary-admins"}})
	agent, _ := s.delegationAgents(alice)
	turn, err := s.sendAs(alice, agent, saying("", "delegate"))
	if err != nil {
		t.Fatal(err)
	}
	at := "/v1/sessions/" + turn.ContextID
	runner := i.service.TurnWith(t, string(turn.ID))
	runner.Tell("started", b.started())
	child := b.tell(0, turn.ID, "subagent.update", `{"sessionId":"child","title":"Check the docs","state":{"state":"running"}}`)
	runner.Tell("finished", b.finished())
	// Whoever answers has to read all of a long request.
	command := strings.Repeat("rm -r build/cache\n", 5000)
	long := b.body("/tool_call/input/command", command)
	request := b.tell(child, turn.ID, "approval.requested", `{"id":"3","tool_call":{"id":"t","title":"rm -r build","input":{"command":"rm -r"}},"options":[{"id":"once","name":"Allow"},{"id":"no","name":"Deny"}]}`, long)

	var listed v1.SessionWork
	eventually(t, "the subagent asks", func() bool {
		s.requestAs(root, http.MethodGet, at+"/work", "", &listed)
		return len(listed.Approvals) == 1
	})
	asks := listed.Approvals[0]
	if asks.WorkID != listed.Work[0].ID || !strings.HasSuffix(string(asks.ToolCall), `"input":{"command":"rm -r"}}`) || !strings.Contains(string(asks.Options), `"Allow"`) || asks.Outcome != "" ||
		!reflect.DeepEqual(asks.Bodies, []v1.Body{long}) {
		t.Errorf("asks %+v", asks)
	}
	whole := fmt.Sprintf("/bodies/%s?end=%d", long.ID, long.End)
	if response, body := s.readAs(root, at+"/approvals/"+asks.ID+whole, ""); response.StatusCode != http.StatusOK || body != command {
		t.Errorf("the request has %d bytes: %s", len(body), response.Status)
	}
	if response, _ := s.readAs(root, at+"/approvals/"+uuid.NewString()+whole, ""); response.StatusCode != http.StatusNotFound {
		t.Errorf("read of another request: %s", response.Status)
	}
	waiting := func(token string) []v1.Session {
		t.Helper()
		var sessions v1.Sessions
		s.requestAs(token, http.MethodGet, "/v1/agents/"+agent+"/sessions?status=waiting", "", &sessions)
		return sessions.Sessions
	}
	if sessions := waiting(alice); len(sessions) != 1 || sessions[0].Background == nil || sessions[0].Background.Waiting != 1 ||
		sessions[0].WaitingTurnID != "" || sessions[0].WaitingSince == nil ||
		!reflect.DeepEqual(sessions[0].WaitingFor, &v1.WaitingFor{Kind: v1.WaitingForApproval, Title: "rm -r build"}) {
		t.Errorf("sessions that wait: %+v", sessions)
	}
	answer := func(token, option string) (int, string) {
		t.Helper()
		return s.refusedAs(token, http.MethodPost, at+"/approvals/"+asks.ID, fmt.Sprintf(`{"option_id":%q}`, option))
	}
	if status, code := answer(root, "once"); status != http.StatusForbidden || code != "forbidden" {
		t.Errorf("an administrator answered for the owner: %d %s", status, code)
	}
	if status, code := answer(alice, "maybe"); status != http.StatusBadRequest || code != "invalid_request" {
		t.Errorf("an answer that was not offered: %d %s", status, code)
	}
	if status, code := s.refusedAs(root, http.MethodPost, at+"/work/"+asks.WorkID+"/cancel", ""); status != http.StatusConflict || code != "cancel_unsupported" {
		t.Errorf("stop work that cannot be stopped: %d %s", status, code)
	}
	events := s.watchSession(root, turn.ContextID)
	if shown := until(t, events, "background", anyWork[v1.SessionWork]); len(shown.Approvals) != 1 {
		t.Errorf("the stream begins with %+v", shown)
	}
	var given v1.WorkApproval
	if status, _ := s.requestAs(alice, http.MethodPost, at+"/approvals/"+asks.ID, `{"option_id":"once"}`, &given); status != http.StatusOK || given.OptionID != "once" || given.Outcome != "" {
		t.Fatalf("answer: %d %+v", status, given)
	}
	if command := b.command(t); command.op != "answer_session_approval" || command.Request != fmt.Sprint(request) || command.Option != "once" {
		t.Errorf("the runner got %+v", command)
	}
	if status, code := answer(alice, "no"); status != http.StatusPreconditionFailed || code != "changed" {
		t.Errorf("change an answer: %d %s", status, code)
	}
	b.tell(child, turn.ID, "approval.resolved", `{"id":"3","outcome":"selected","option_id":"once"}`)
	until(t, events, "approval", func(a v1.WorkApproval) bool { return a.ID == asks.ID && a.Outcome == "selected" })
	eventually(t, "the session waits no more", func() bool { return len(waiting(alice)) == 0 })

	// Ending the session ends the work with an unknown outcome.
	if status, _ := s.requestAs(alice, http.MethodDelete, at, "", nil); status != http.StatusOK {
		t.Fatal(status)
	}
	s.requestAs(alice, http.MethodGet, at+"/work?ended=true", "", &listed)
	if len(listed.Work) != 1 || listed.Work[0].State != v1.WorkUnknown || listed.Work[0].EndedAt == nil {
		t.Errorf("work of a session that ended: %+v", listed.Work)
	}
	if status, code := answer(alice, "once"); status != http.StatusConflict || code != "session_ended" {
		t.Errorf("answer in a session that ended: %d %s", status, code)
	}
}

// Another Supervisor takes over the session while a command runs. The request
// to stop it and the output after the handover reach the client.
func TestBackgroundHandover(t *testing.T) {
	t.Parallel()
	i := install(t)
	b := i.background()
	first, stop, stopped := i.start(i.listen(), i.service)
	agent := first.agent()
	turn := tell(t, first.remote(agent, a2a.TransportProtocolJSONRPC), saying("", "serve"))
	runner := i.service.Turn(t)
	runner.Tell("started", b.started())
	job := b.tell(0, turn.ID, "terminal.update", `{"terminalId":"job","command":"serve","capabilities":{"cancel":{}}}`)
	runner.Tell("finished", b.finished())
	at := "/v1/sessions/" + turn.ContextID
	var listed v1.SessionWork
	eventually(t, "the command runs", func() bool {
		first.request(http.MethodGet, at+"/work", "", &listed)
		return len(listed.Work) == 1
	})
	stop()
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	next := i.supervisor()
	events := next.watchSession("", turn.ContextID)
	until(t, events, "background", func(w v1.SessionWork) bool { return len(w.Work) == 1 && w.Work[0].State == v1.WorkRunning })
	b.tell(job, turn.ID, "terminal.output", `{"terminalId":"job","data":"aGk="}`)
	until(t, events, "output", anyWork[struct{}])
	if status := next.request(http.MethodPost, at+"/work/"+listed.Work[0].ID+"/cancel", "", nil); status != http.StatusOK {
		t.Fatal(status)
	}
	if command := b.command(t); command.Work != job {
		t.Errorf("the runner got %+v", command)
	}
	b.tell(job, turn.ID, "terminal.update", `{"terminalId":"job","exitStatus":{}}`)
	until(t, events, "work", func(w v1.Work) bool { return w.EndedAt != nil })
	var page v1.WorkEvents
	next.request(http.MethodGet, at+"/work/"+listed.Work[0].ID+"/events", "", &page)
	names := []string{}
	for _, event := range page.Events {
		names = append(names, event.Type)
	}
	if !slices.Equal(names, []string{"terminal.update", "terminal.output", "terminal.update"}) {
		t.Errorf("events = %v", names)
	}
}
