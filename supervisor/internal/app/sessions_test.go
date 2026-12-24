package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/google/uuid"
	credprovider "go.ate.dev/substrate/api/credprovider/v1"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/gateway"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
	"aviary/supervisor/internal/turnrecord"
)

// A queued message does not hide a request for an answer. Even if the
// session is the oldest of 500, a page of one finds it without signing in.
func TestSessionsNeedingAnAnswer(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	agent := s.agent()
	remote := s.remote(agent, a2a.TransportProtocolHTTPJSON, activity)
	first := tell(t, remote, saying("", "clean up"))
	given := s.service.TurnWith(t, string(first.ID))
	given.Tell("started", started)
	given.Tell("approval.requested", asks)
	eventually(t, "the task requires input", func() bool {
		return task(t, remote, first.ID).Status.State == a2a.TaskStateInputRequired
	})
	next := tell(t, remote, saying(first.ContextID, "then check"))
	storetest.Exec(t, s.database, `
		with newer as (
			insert into sessions (id, agent_id)
			select gen_random_uuid(), $1 from generate_series(1, 499) returning id
		)
		insert into turns (id, session_id, seq, state, ended_at)
		select gen_random_uuid(), id, 1, 'completed', now() from newer`, uuid.MustParse(agent))
	var stats v1.SessionStats
	if status := s.request("GET", "/v1/spaces/default/sessions/stats?mine=true", "", &stats); status != http.StatusOK ||
		stats.Total.Open != 500 || stats.Total.Idle != 499 || stats.Total.Waiting != 1 ||
		stats.Total.NeedsResponse != 1 || stats.Total.Queued != 0 || stats.Total.Period != nil {
		t.Fatalf("all 500 sessions including the one waiting: %d, %+v", status, stats)
	}
	for query, want := range map[string]int{
		"needs_response=true": 1, "status=waiting": 1, "status=queued": 0,
		"needs_response=true&ended=true": 0, "needs_response=true&mine=true": 1,
	} {
		var page v1.Sessions
		status := s.request("GET", "/v1/spaces/default/sessions?limit=1&order=active&"+query, "", &page)
		if status != http.StatusOK || len(page.Sessions) != want {
			t.Fatalf("%s: %d, %+v, want %d sessions", query, status, page.Sessions, want)
		}
		if want == 1 {
			got := page.Sessions[0]
			if got.ID != first.ContextID || got.WaitingTurnID != string(first.ID) || got.LastTurn == nil || got.LastTurn.ID != string(next.ID) {
				t.Errorf("%s: session %+v, last turn %+v", query, got, got.LastTurn)
			}
		}
	}
}

// The session whose agent asked first comes first, whatever its owner has sent
// since. An answer takes the session out of the list.
func TestLongestWaitingSessions(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	agent := s.agent()
	remote := s.remote(agent, a2a.TransportProtocolHTTPJSON, activity)
	var sent []*a2a.Task
	for range 3 {
		sent = append(sent, tell(t, remote, saying("", "clean up")))
	}
	last, first, second := sent[0], sent[1], sent[2]
	for _, asking := range []*a2a.Task{first, second, last} {
		given := s.service.TurnWith(t, string(asking.ID))
		given.Tell("started", started)
		given.Tell("approval.requested", asks)
		eventually(t, "the task requires input", func() bool {
			return task(t, remote, asking.ID).Status.State == a2a.TaskStateInputRequired
		})
	}
	tell(t, remote, saying(first.ContextID, "then check"))

	const path = "/v1/spaces/default/sessions?order=waiting"
	list := func(query string, want ...*a2a.Task) []v1.Session {
		t.Helper()
		var page v1.Sessions
		if status := s.request("GET", path+query, "", &page); status != http.StatusOK || len(page.Sessions) != len(want) {
			t.Fatalf("GET %s: %d, %+v, want %d sessions", query, status, page.Sessions, len(want))
		}
		for i, session := range page.Sessions {
			if session.ID != want[i].ContextID || session.WaitingSince == nil {
				t.Errorf("GET %s: session %d = %+v, want %s", query, i, session, want[i].ContextID)
			}
		}
		return page.Sessions
	}
	list("&status=waiting", first, second, last)
	list("&status=waiting&ended=true")
	page := list("&needs_response=true&limit=2", first, second)
	cursor := page[1].WaitingSince.Format(time.RFC3339Nano) + "," + page[1].ID
	list("&needs_response=true&limit=2&before="+url.QueryEscape(cursor), last)
	for _, query := range []string{"", "&status=running", "&status=waiting&status=running", "&status=waiting&before=" + page[1].ID} {
		s.refused(http.StatusBadRequest, "GET", path+query, "")
	}

	var session v1.Session
	if s.request("GET", "/v1/sessions/"+first.ContextID, "", &session); session.WaitingSince == nil || !session.WaitingSince.Equal(*page[0].WaitingSince) {
		t.Errorf("the session alone waits since %v, in the list since %v", session.WaitingSince, page[0].WaitingSince)
	}
	tell(t, remote, answering(t, task(t, remote, first.ID), "1", "once"))
	list("&status=waiting", second, last)
	session = v1.Session{}
	if s.request("GET", "/v1/sessions/"+first.ContextID, "", &session); session.WaitingSince != nil {
		t.Errorf("the session still waits after its answer, since %v", session.WaitingSince)
	}
}

// A session tells what it waits for wherever it is read, and those who follow
// it are told of the next request once the first has an answer: those of its
// turn, and then those of its background work.
func TestWhatASessionWaitsFor(t *testing.T) {
	t.Parallel()
	i, issuer := signingIn(t)
	b := i.background()
	s := i.supervisor()
	alice := issuer.TokenWith(t, map[string]any{"sub": "alice", "groups": []string{"aviary-admins"}})
	agent, _ := s.delegationAgents(alice)
	turn, err := s.sendAs(alice, agent, saying("", "clean up"))
	if err != nil {
		t.Fatal(err)
	}
	events := s.watchSession(alice, turn.ContextID)
	asks := func(want *v1.WaitingFor) {
		t.Helper()
		until(t, events, "session", func(told v1.Session) bool { return reflect.DeepEqual(told.WaitingFor, want) })
		var page v1.Sessions
		s.requestAs(alice, http.MethodGet, "/v1/agents/"+agent+"/sessions", "", &page)
		if len(page.Sessions) != 1 || !reflect.DeepEqual(page.Sessions[0].WaitingFor, want) {
			t.Errorf("the list has %+v, want %+v", page.Sessions, want)
		}
	}
	asks(nil)
	given := i.service.TurnWith(t, string(turn.ID))
	given.Tell("started", b.started())
	child := b.tell(0, turn.ID, "subagent.update", `{"sessionId":"child","state":{"state":"running"}}`)
	b.tell(child, turn.ID, "approval.requested", `{"id":"2","tool_call":{"id":"c","kind":"fetch","title":"Fetch the docs"},"options":[{"id":"once"}]}`)
	beside := &v1.WaitingFor{Kind: v1.WaitingForApproval, ToolKind: "fetch", Title: "Fetch the docs"}
	asks(beside)
	for id, call := range []string{`{"id":"a","kind":"execute","title":"rm -r build","input":{"command":"rm -r build","description":"Build anew"}}`, `{"id":"b","kind":"edit","title":"Edit notes.md","input":"notes.md"}`} {
		given.Tell("approval.requested", json.RawMessage(fmt.Sprintf(`{"id":"%d","tool_call":%s,"options":[{"id":"once","kind":"allow_once"}]}`, id+1, call)))
	}
	asks(&v1.WaitingFor{Kind: v1.WaitingForApproval, ToolKind: "execute", Title: "rm -r build", Description: "Build anew"})
	eventually(t, "the turn asks for both", func() bool {
		var turns v1.Turns
		s.requestAs(alice, http.MethodGet, "/v1/sessions/"+turn.ContextID+"/turns", "", &turns)
		return len(turns.Turns) == 1 && len(turns.Turns[0].Items) == 2
	})
	remote := s.remoteAs(agent, alice)
	tell(t, remote, answering(t, task(t, remote, turn.ID), "1", "once"))
	asks(&v1.WaitingFor{Kind: v1.WaitingForApproval, ToolKind: "edit", Title: "Edit notes.md"})
	tell(t, remote, answering(t, task(t, remote, turn.ID), "2", "once"))
	asks(beside)
}

// The preview is limited separately for each selected agent.
func TestRecentSessionsPerAgent(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	busy, quiet := s.agent(), s.agent(`"name":"quiet"`)
	const path = "/v1/spaces/default/sessions/recent"
	for _, q := range []string{"?limit=0", "?limit=21", "?mine=bad", "?agent=bad"} {
		s.refused(http.StatusBadRequest, "GET", path+q, "")
	}
	storetest.Exec(t, s.database, `
	    insert into sessions(id,agent_id,active_at,title,ended_at)
	    select gen_random_uuid(),$1,now()-n*interval '1 second', n::text,null from generate_series(1,100) n`, uuid.MustParse(busy))
	storetest.Exec(t, s.database, `
	    insert into sessions(id,agent_id,active_at,title,ended_at)
	    values (gen_random_uuid(),$1,now()-interval '1 day','archived',now())`, uuid.MustParse(quiet))
	read := func(query string) []v1.SessionSummary {
		t.Helper()
		var result v1.RecentSessions
		if status := s.request("GET", path+query, "", &result); status != http.StatusOK {
			t.Fatalf("GET %s: %d", query, status)
		}
		return result.Sessions
	}
	preview := read("?limit=2&agent=" + busy + "&agent=" + quiet + "&agent=" + busy)
	byAgent := map[string][]v1.SessionSummary{}
	for _, row := range preview {
		byAgent[row.AgentID] = append(byAgent[row.AgentID], row)
	}
	if len(preview) != 3 || len(byAgent[busy]) != 2 || byAgent[busy][0].Title != "1" || byAgent[busy][1].Title != "2" ||
		byAgent[busy][0].Status != "idle" || len(byAgent[quiet]) != 1 || byAgent[quiet][0].Status != "ended" {
		t.Errorf("recent sessions: %+v", preview)
	}
	if got := read("?agent=" + busy); len(got) != 20 || got[19].Title != "20" {
		t.Errorf("busy preview: %+v", got)
	}
	if got := read("?agent=" + uuid.NewString()); len(got) != 0 {
		t.Errorf("unknown agent: %+v", got)
	}
}

// Count original requests by when they arrived, not by the session's latest
// activity or its lifetime token totals.
func TestSessionStats(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	first, second := s.agent(), s.agent(`"name": "second"`)
	empty := s.agent(`"name": "unused"`)
	const path = "/v1/spaces/default/sessions/stats"
	for _, query := range []string{"?mine=no", "?agent=oops", "?since=bad", "?since=", "?until=2026-01-02T00:00:00Z",
		"?since=2026-01-02T00:00:00Z&until=2026-01-02T00:00:00Z", "?bucket=1d"} {
		s.refused(http.StatusBadRequest, "GET", path+query, "")
	}
	read := func(query string) v1.SessionStats {
		t.Helper()
		var stats v1.SessionStats
		if status := s.request("GET", path+query, "", &stats); status != http.StatusOK {
			t.Fatalf("GET %s: %d", query, status)
		}
		return stats
	}
	if stats := read("?agent=" + uuid.NewString()); len(stats.Agents) != 0 || stats.Total.Open != 0 || stats.ObservedAt.IsZero() {
		t.Errorf("unknown agent: %+v", stats)
	}
	start := time.Date(2025, 3, 4, 0, 0, 0, 0, time.UTC)
	id, idle, archived := uuid.New(), uuid.New(), uuid.New()
	storetest.Exec(t, s.database, `
		insert into sessions (id, agent_id, created_at, active_at, ended_at) values
		($1, $4, $6::timestamptz - interval '1 day', $6 + interval '1 day', null),
		($2, $4, $6 + interval '3 hours', $6 + interval '3 hours', null),
		($3, $5, $6, $6, $6 + interval '5 hours')`, id, idle, archived, uuid.MustParse(first), uuid.MustParse(second), start)
	storetest.Exec(t, s.database, `
		insert into turns(id, session_id, seq, state, created_at, ended_at, total_tokens, input_tokens, output_tokens)
		select gen_random_uuid(), session, seq, state, $3::timestamptz + n * interval '1 hour', $3 + n * interval '1 hour', tokens, tokens, 0
		from (values ($1::uuid,1,'completed',-1,100), ($1,2,'completed',0,5), ($1,3,'failed',1,null),
		             ($1,4,'completed',2,7), ($1,5,'completed',24,200),
		             ($2::uuid,1,'completed',0,0)) as given(session,seq,state,n,tokens)`, id, archived, start)
	const window = "?since=2025-03-04T00:00:00Z&until=2025-03-05T00:00:00Z"
	stats := read(window)
	p := stats.Total.Period
	if len(stats.Agents) != 3 || stats.Total.Open != 2 || stats.Total.Idle != 2 || stats.Total.LastActiveAt == nil ||
		!stats.Total.LastActiveAt.Equal(start.Add(24*time.Hour)) || stats.Since == nil || !stats.Since.Equal(start) ||
		p == nil || p.EndedSessions != 1 || p.Requests != 4 || p.DistinctSessions != 2 || p.FailedRequests != 1 ||
		p.ReportedRequests != 3 || p.Usage == nil || p.Usage.TotalTokens != 12 || p.Usage.InputTokens != 12 {
		t.Fatalf("all agents: %+v, period %+v", stats, p)
	}
	if stats.Buckets != nil {
		t.Errorf("buckets that nobody asked for: %+v", stats.Buckets)
	}

	// The second day in Seoul begins at 15:00 UTC, after the requests.
	for query, want := range map[string]string{
		window + "&bucket=1d&time_zone=Asia/Seoul": "2025-03-04T09:00:00+09:00 4 of 2 1 12; 2025-03-05T00:00:00+09:00 0 of 0 0",
		"?since=2025-03-04T00:00:00Z&until=2025-03-04T04:00:00Z&bucket=1h&agent=" + first: "2025-03-04T00:00:00Z 1 of 1 0 5; 2025-03-04T01:00:00Z 1 of 1 1; " +
			"2025-03-04T02:00:00Z 1 of 1 0 7; 2025-03-04T03:00:00Z 0 of 0 0",
	} {
		var got []string
		for _, bucket := range read(query).Buckets {
			told := fmt.Sprintf("%s %d of %d %d", bucket.Start.Format(time.RFC3339), bucket.Requests, bucket.DistinctSessions, bucket.FailedRequests)
			if bucket.Usage != nil {
				told += fmt.Sprint(" ", bucket.Usage.TotalTokens)
			}
			got = append(got, told)
		}
		if told := strings.Join(got, "; "); told != want {
			t.Errorf("buckets of %s: %s\nwant %s", query, told, want)
		}
	}
	stats = read(window + "&agent=" + first + "&agent=" + empty + "&agent=" + first)
	if len(stats.Agents) != 2 || stats.Total.Period.Requests != 3 || stats.Total.Period.DistinctSessions != 1 ||
		stats.Total.Period.EndedSessions != 0 || stats.Total.Period.Usage.TotalTokens != 12 {
		t.Errorf("selected agents: %+v", stats)
	}
	for _, row := range stats.Agents {
		if row.AgentID == empty && (row.LastActiveAt != nil || row.Period.Usage != nil || row.Period.Requests != 0) {
			t.Errorf("unused agent: %+v", row)
		}
	}
	stats = read("?since=2025-03-04T00:00:00Z&agent=" + second)
	if stats.Until == nil || !stats.Until.Equal(stats.ObservedAt) || stats.Total.Period.Usage == nil || stats.Total.Period.Usage.TotalTokens != 0 {
		t.Errorf("reported zero usage: %+v", stats)
	}
}

// The sessions of an agent are listed newest first, or the latest active
// first, a page at a time, each with its last turn, and so are those of a
// space's agents.
func TestSessions(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	agent := s.agent()
	remote := s.remote(agent, a2a.TransportProtocolHTTPJSON)
	var contexts []string
	for range 3 {
		sent := tell(t, remote, saying("", "\n hello \nthere"))
		given := s.service.TurnWith(t, string(sent.ID))
		given.Tell("started", started)
		given.Tell("session.update", map[string]string{"title": "Greetings"})
		given.Tell("finished", finished)
		eventually(t, "the task completes", func() bool { return task(t, remote, sent.ID).Status.State == a2a.TaskStateCompleted })
		contexts = append(contexts, sent.ContextID)
	}

	var page v1.Sessions
	if status := s.request("GET", "/v1/agents/"+agent+"/sessions?limit=2", "", &page); status != http.StatusOK {
		t.Fatalf("status %d", status)
	}
	if len(page.Sessions) != 2 || page.Sessions[0].ID != contexts[2] || page.Sessions[1].ID != contexts[1] {
		t.Fatalf("first page = %+v", page.Sessions)
	}
	newest := page.Sessions[0]
	if newest.AgentID != agent || newest.Title != "hello" || newest.Sandbox != "awake" || newest.LastTurn == nil ||
		newest.LastTurn.State != "completed" || newest.LastTurn.EndedAt == nil {
		t.Errorf("newest session = %+v, last turn %+v", newest, newest.LastTurn)
	}
	s.request("GET", "/v1/agents/"+agent+"/sessions?limit=2&before="+page.Sessions[1].ID, "", &page)
	if len(page.Sessions) != 1 || page.Sessions[0].ID != contexts[0] {
		t.Errorf("second page = %+v", page.Sessions)
	}
	for _, query := range []string{
		"?limit=0", "?limit=101", "?before=a", "?order=newest", "?order=active&before=" + contexts[0],
		"?order=tokens&before=" + contexts[0], "?order=tokens&before=many," + contexts[0], "?order=tokens&before=5",
		"?order=inactive&before=" + contexts[0],
		"?status=", "?status=idle&status=unknown", "?needs_response=yes", "?called=yes", "?q=%00", "?q=%ff",
	} {
		s.refused(http.StatusBadRequest, "GET", "/v1/agents/"+agent+"/sessions"+query, "")
	}

	// A message makes the first session the one that was active last.
	again := tell(t, remote, saying(contexts[0], "again"))
	given := s.service.TurnWith(t, string(again.ID))
	given.Tell("started", started)
	given.Tell("finished", finished)
	eventually(t, "the task completes", func() bool { return task(t, remote, again.ID).Status.State == a2a.TaskStateCompleted })
	s.request("GET", "/v1/agents/"+agent+"/sessions?order=active&limit=2", "", &page)
	if len(page.Sessions) != 2 || page.Sessions[0].ID != contexts[0] || page.Sessions[1].ID != contexts[2] {
		t.Fatalf("the sessions by activity = %+v", page.Sessions)
	}
	cursor := page.Sessions[1].ActiveAt.Format(time.RFC3339Nano) + "," + page.Sessions[1].ID
	s.request("GET", "/v1/spaces/default/sessions?order=active&limit=2&before="+url.QueryEscape(cursor), "", &page)
	if len(page.Sessions) != 1 || page.Sessions[0].ID != contexts[1] {
		t.Errorf("the sessions of the space by activity after the second = %+v", page.Sessions)
	}
	s.refused(http.StatusNotFound, "GET", "/v1/spaces/nowhere/sessions", "")

	// A client gives a session another title, which the harness did not.
	var titled v1.Session
	if status := s.request("PUT", "/v1/sessions/"+newest.ID, `{"title": "Greetings"}`, &titled); status != http.StatusOK ||
		titled.ID != newest.ID || titled.Title != "Greetings" || titled.LastTurn == nil {
		t.Errorf("PUT of the title: %d, %+v", status, titled)
	}
	if s.request("GET", "/v1/sessions/"+newest.ID, "", &titled); titled.Title != "Greetings" {
		t.Errorf("the title after PUT = %q", titled.Title)
	}
	s.request("GET", "/v1/spaces/default/sessions?order=active&limit=1&q=++gREET++&status=idle", "", &page)
	if len(page.Sessions) != 1 || page.Sessions[0].ID != newest.ID {
		t.Errorf("the search by title = %+v, want only the titled session", page.Sessions)
	}
	if code := s.refused(http.StatusBadRequest, "PUT", "/v1/sessions/"+newest.ID, `{"title": "`+strings.Repeat("é", 201)+`"}`); code != "invalid_request" {
		t.Errorf("PUT of a title of 201 characters: %s, want invalid_request", code)
	}
	var untitled v1.Session
	if status := s.request("PUT", "/v1/sessions/"+newest.ID, `{"title": ""}`, &untitled); status != http.StatusOK || untitled.Title != "" {
		t.Errorf("PUT of an empty title: %d, %+v", status, untitled)
	}

	// Ending a session deletes its sandbox.
	var ended v1.Session
	if status := s.request("DELETE", "/v1/sessions/"+contexts[0], "", &ended); status != http.StatusOK {
		t.Fatalf("end: status %d", status)
	}
	if ended.EndedAt == nil || ended.Sandbox != "" {
		t.Errorf("ended session = %+v", ended)
	}
	if made := s.service.Made(); len(made) != 2 {
		t.Errorf("sandboxes after a session ended = %d, want 2", len(made))
	}
	var read v1.Session
	s.request("GET", "/v1/sessions/"+contexts[0], "", &read)
	if read.EndedAt == nil || read.LastTurn == nil || read.Title != "hello" {
		t.Errorf("read ended session = %+v", read)
	}
	s.refused(http.StatusNotFound, "GET", "/v1/sessions/"+uuid.NewString(), "")

	// The sessions that have ended and those that have not are listed apart, and
	// so are those that agents opened.
	storetest.Exec(t, s.database, "update sessions set depth = 1, total_tokens = 90, cached_read_tokens = 60 where id = $1", contexts[1])
	storetest.Exec(t, s.database, "update sessions set total_tokens = 40 where id = $1", contexts[2])
	storetest.Exec(t, s.database, "update sessions set total_tokens = 35 where id = $1", contexts[0])
	for query, want := range map[string][]string{
		"?ended=true":                                             {contexts[0]},
		"?ended=false":                                            {contexts[2], contexts[1]},
		"?ended=false&order=active":                               {contexts[2], contexts[1]},
		"?ended=true&order=active":                                {contexts[0]},
		"?q=" + strings.ToUpper(contexts[0]):                      {contexts[0]},
		"?ended=true&q=" + contexts[0][28:]:                       {contexts[0]},
		"?status=failed&status=idle":                              {contexts[2], contexts[1]},
		"?status=idle&ended=true":                                 {},
		"?status=idle&needs_response=true":                        {},
		"?needs_response=false&status=idle&before=" + contexts[2]: {contexts[1]},
		// Of the messages just the first line is searched, as the title.
		"?q=heLLo":                  {contexts[1], contexts[0]},
		"?q=there":                  {},
		"?q=again":                  {},
		"?called=false&ended=false": {contexts[2]},
		"?called=true":              {contexts[1]},
		// The most tokens first, without those read again from a cache.
		"?order=tokens":                               {contexts[2], contexts[0], contexts[1]},
		"?order=tokens&before=40," + contexts[2]:      {contexts[0], contexts[1]},
		"?order=tokens&ended=false&status=idle&q=hel": {contexts[1]},
		"?status=background":                          {},
		// The first got the last message.
		"?order=inactive": {contexts[1], contexts[2], contexts[0]},
		"?order=inactive&before=" + url.QueryEscape(cursor): {contexts[0]},
		"?order=inactive&limit=1&ended=false&status=idle":   {contexts[1]},
	} {
		for _, path := range []string{"/v1/agents/" + agent + "/sessions", "/v1/spaces/default/sessions"} {
			s.request("GET", path+query, "", &page)
			var ids []string
			for _, session := range page.Sessions {
				ids = append(ids, session.ID)
			}
			if !slices.Equal(ids, want) {
				t.Errorf("GET %s%s = %v, want %v", path, query, ids, want)
			}
		}
	}
	s.refused(http.StatusBadRequest, "GET", "/v1/agents/"+agent+"/sessions?ended=maybe", "")

	// The agent counts the sessions that have not ended.
	var counted v1.Agent
	if s.request("GET", "/v1/agents/"+agent, "", &counted); counted.OpenSessions != 2 {
		t.Errorf("the open sessions of the agent = %d, want 2", counted.OpenSessions)
	}
	var listed v1.Agents
	if s.request("GET", "/v1/agents", "", &listed); len(listed.Agents) != 1 || listed.Agents[0].OpenSessions != 2 {
		t.Errorf("the agents listed = %+v, want the agent with 2 open sessions", listed.Agents)
	}
}

// The record of a session that has ended is deleted: the session, its turns
// and the files that its messages named, with their bytes. The events of its
// space tell that it is gone.
func TestTheRecordOfASession(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	agent := s.agent()
	_, file := s.upload(agent, "notes.txt", "text/plain", strings.NewReader("to do"), 5)
	remote := s.remote(agent, a2a.TransportProtocolHTTPJSON)
	sent := tell(t, remote, naming("", "read the file", file.URL))
	given := s.service.TurnWith(t, string(sent.ID))
	given.Tell("started", started)
	given.Tell("finished", finished)
	eventually(t, "the turn is recorded", func() bool { return s.recorded(sent.ID) })
	other := tell(t, remote, saying("", "hello"))

	record := "/v1/sessions/" + sent.ContextID + "/record"
	if code := s.refused(http.StatusConflict, "DELETE", record, ""); code != "session_not_ended" {
		t.Errorf("the record of a session that has not ended is deleted: %s, want session_not_ended", code)
	}
	if status := s.request("DELETE", "/v1/sessions/"+sent.ContextID, "", nil); status != http.StatusOK {
		t.Fatalf("end: status %d", status)
	}
	told := s.followSpace("", "default")
	if status := s.request("DELETE", record, "", nil); status != http.StatusNoContent {
		t.Fatalf("the record of the session is deleted: status %d, want 204", status)
	}
	spaceTold(t, told, "deleted", func(gone v1.Deleted) bool { return gone == v1.Deleted{Kind: "session", ID: sent.ContextID} })
	for _, path := range []string{"/v1/sessions/" + sent.ContextID, "/v1/sessions/" + sent.ContextID + "/turns"} {
		s.refused(http.StatusNotFound, "GET", path, "")
	}
	s.refused(http.StatusNotFound, "DELETE", record, "")
	if read, _ := s.download(file.URL, ""); read.StatusCode != http.StatusNotFound {
		t.Errorf("the file of the deleted session: status %d, want 404", read.StatusCode)
	}
	eventually(t, "the deleted session's file is removed", func() bool {
		return len(s.objects.Keys("aviary", "spaces/")) == 0
	})
	var listed v1.Sessions
	if s.request("GET", "/v1/agents/"+agent+"/sessions", "", &listed); len(listed.Sessions) != 1 || listed.Sessions[0].ID != other.ContextID {
		t.Errorf("the sessions after the deletion = %+v, want the other alone", listed.Sessions)
	}
}

func TestDeleteSessionRecordDuringStorageOutage(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	agent := s.agent()
	_, file := s.upload(agent, "notes.txt", "text/plain", strings.NewReader("notes"), 5)
	sent := tell(t, s.remote(agent, a2a.TransportProtocolHTTPJSON), naming("", "read", file.URL))
	given := s.service.TurnWith(t, string(sent.ID))
	given.Tell("started", started)
	given.Tell("finished", finished)
	eventually(t, "the turn is recorded", func() bool { return s.recorded(sent.ID) })
	path := "/v1/sessions/" + sent.ContextID
	if status := s.request("DELETE", path, "", nil); status != http.StatusOK {
		t.Fatalf("end: status %d", status)
	}
	s.objects.Down(true)
	if status := s.request("DELETE", path+"/record", "", nil); status != http.StatusNoContent {
		t.Fatalf("delete: status %d, want 204", status)
	}
	if read, _ := s.download(file.URL, ""); read.StatusCode != http.StatusNotFound || len(s.objects.Keys("aviary", "spaces/")) != 1 {
		t.Fatalf("file during outage: status %d, want 404 with the object still pending", read.StatusCode)
	}
	s.refused(http.StatusNotFound, "GET", path, "")
	s.refused(http.StatusNotFound, "DELETE", path+"/record", "")
	s.objects.Down(false)
	eventually(t, "the file is removed without another request", func() bool {
		return len(s.objects.Keys("aviary", "spaces/")) == 0
	})
}

// The sessions of a space are listed for the agents that the request names,
// if it names any.
func TestTheSessionsOfASpaceByAgent(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	agents := []string{s.agent(), s.agent(`"name": "another agent"`), s.agent(`"name": "a third agent"`)}
	opened := make([]string, len(agents))
	for i, agent := range agents {
		remote := s.remote(agent, a2a.TransportProtocolHTTPJSON)
		sent := tell(t, remote, saying("", "hello"))
		given := s.service.TurnWith(t, string(sent.ID))
		given.Tell("started", started)
		given.Tell("finished", finished)
		eventually(t, "the task completes", func() bool { return task(t, remote, sent.ID).Status.State == a2a.TaskStateCompleted })
		opened[i] = sent.ContextID
	}
	listed := func(query string) []string {
		t.Helper()
		var page v1.Sessions
		if status := s.request("GET", "/v1/spaces/default/sessions"+query, "", &page); status != http.StatusOK {
			t.Fatalf("GET %s: status %d", query, status)
		}
		ids := make([]string, len(page.Sessions))
		for i, session := range page.Sessions {
			ids[i] = session.ID
		}
		return ids
	}
	for query, want := range map[string][]string{
		"":                    {opened[2], opened[1], opened[0]},
		"?agent=" + agents[1]: {opened[1]},
		"?order=active&agent=" + agents[2] + "&agent=" + agents[0]: {opened[2], opened[0]},
		"?q=AnOtHeR":                    {opened[1]},
		"?q=another&agent=" + agents[0]: {},
		"?q=AGENT&status=idle&order=active&limit=1&agent=" + agents[2] + "&agent=" + agents[1]: {opened[2]},
		// An agent that is not of the space has no sessions in its list.
		"?agent=" + uuid.NewString(): {},
		// The sessions that the request names, whichever these are.
		"?id=" + opened[0] + "&id=" + uuid.NewString() + "&id=" + opened[2] + "&id=" + opened[0]: {opened[2], opened[0]},
	} {
		if got := listed(query); !reflect.DeepEqual(got, want) {
			t.Errorf("the sessions of the space with %q = %v, want %v", query, got, want)
		}
	}
	for _, query := range []string{
		"?agent=an-agent", "?id=", "?id=a-session", "?id=" + opened[0] + "&limit=1", "?" + strings.Repeat("id="+opened[0]+"&", 101),
	} {
		s.refused(http.StatusBadRequest, "GET", "/v1/spaces/default/sessions"+query, "")
	}
	// Those of an agent that was deleted can still be read by their IDs, and
	// those of another space cannot.
	if status := s.request("DELETE", "/v1/agents/"+agents[0], "", nil); status != http.StatusNoContent {
		t.Fatalf("DELETE of the agent: status %d", status)
	}
	if got := listed("?id=" + opened[0]); !slices.Equal(got, opened[:1]) {
		t.Errorf("the session of a deleted agent by its ID = %v, want it", got)
	}
	storetest.Exec(t, s.database, "insert into spaces (id, name) values (gen_random_uuid(), 'elsewhere')")
	var page v1.Sessions
	if status := s.request("GET", "/v1/spaces/elsewhere/sessions?id="+opened[1], "", &page); status != http.StatusOK || len(page.Sessions) != 0 {
		t.Errorf("a session by its ID in another space: %d, %+v, want none", status, page.Sessions)
	}
	s.refused(http.StatusNotFound, "GET", "/v1/spaces/nowhere/sessions?id="+opened[1], "")
}

// A session turns servers of its agent's space on and off for its next
// turns, and shows the servers that are on.
func TestTheMcpServersOfASession(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	server := func(name string) string {
		return s.create("/v1/mcp-servers", `{"name": "`+name+`", "transport": "stdio", "command": "uvx"}`)
	}
	files, web := server("files"), server("web")
	remote := s.remote(s.agent(`"mcp_servers": ["`+files+`"]`), a2a.TransportProtocolHTTPJSON)
	run := func(text, contextID string) string {
		t.Helper()
		sent := tell(t, remote, saying(contextID, text))
		given := s.service.TurnWith(t, string(sent.ID))
		var named []string
		for _, server := range given.McpServers {
			named = append(named, server.Name)
		}
		given.Tell("started", started)
		given.Tell("finished", finished)
		eventually(t, "the task completes", func() bool { return task(t, remote, sent.ID).Status.State == a2a.TaskStateCompleted })
		return sent.ContextID + " " + strings.Join(named, ",")
	}
	session, _, _ := strings.Cut(run("hello", ""), " ")
	on := func(shown v1.Session) string {
		var names []string
		for _, server := range shown.McpServers {
			names = append(names, server.Name)
		}
		return strings.Join(names, ",")
	}
	var shown v1.Session
	if s.request("GET", "/v1/sessions/"+session, "", &shown); on(shown) != "files" {
		t.Errorf("the servers of a new session = %q, want its agent's", on(shown))
	}
	for path, body := range map[string]string{web: `{"enabled": true}`, files: `{"enabled": false}`} {
		if status := s.request("PUT", "/v1/sessions/"+session+"/mcp-servers/"+path, body, &shown); status != http.StatusOK {
			t.Fatalf("PUT %s: status %d", body, status)
		}
	}
	if on(shown) != "web" || shown.ID != session {
		t.Errorf("the session after web is turned on and files off = %+v", shown)
	}
	if got := run("again", session); got != session+" web" {
		t.Errorf("the next turn's session and servers = %q, want web", got)
	}
	if status := s.request("DELETE", "/v1/sessions/"+session+"/mcp-servers", "", &shown); status != http.StatusOK || on(shown) != "files" {
		t.Errorf("the session after DELETE of its servers: %d, %q, want its agent's", status, on(shown))
	}
	if code := s.refused(http.StatusBadRequest, "PUT", "/v1/sessions/"+session+"/mcp-servers/"+web, `{}`); code != "invalid_request" {
		t.Errorf("PUT without enabled: %s, want invalid_request", code)
	}
	s.refused(http.StatusNotFound, "PUT", "/v1/sessions/"+session+"/mcp-servers/"+uuid.NewString(), `{"enabled": true}`)
	s.refused(http.StatusNotFound, "PUT", "/v1/sessions/"+uuid.NewString()+"/mcp-servers/"+web, `{"enabled": true}`)
	s.request("DELETE", "/v1/sessions/"+session, "", nil)
	if code := s.refused(http.StatusConflict, "PUT", "/v1/sessions/"+session+"/mcp-servers/"+web, `{"enabled": true}`); code != "session_ended" {
		t.Errorf("PUT in an ended session: %s, want session_ended", code)
	}
	var ended v1.Session
	if s.request("GET", "/v1/sessions/"+session, "", &ended); ended.EndedAt == nil || len(ended.McpServers) != 0 {
		t.Errorf("the ended session = %+v, want it without servers", ended)
	}
}

func TestTurnsOfASession(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	agent := s.agent()
	remote := s.remote(agent, a2a.TransportProtocolHTTPJSON)
	first := tell(t, remote, saying("", "hello"))
	given := s.service.TurnWith(t, string(first.ID))
	given.Tell("started", started)
	given.Tell("thought.delta", map[string]string{"text": "Greet back."})
	given.Tell("tool.call", map[string]string{"id": "t1", "title": "ls", "status": "completed"})
	given.Tell("message.delta", map[string]string{"text": "Hi!"})
	used := v1.Usage{TotalTokens: 18, InputTokens: 11, OutputTokens: 7, CachedReadTokens: new(int64(4))}
	given.Tell("finished", map[string]any{"stop_reason": "end_turn", "usage": used})
	eventually(t, "the first task completes", func() bool { return task(t, remote, first.ID).Status.State == a2a.TaskStateCompleted })
	// The session and its agent sum up the usage of the turns that ended.
	var session v1.Session
	var registered v1.Agent
	if s.request("GET", "/v1/sessions/"+first.ContextID, "", &session); !reflect.DeepEqual(session.Usage, used) {
		t.Errorf("the session's usage = %+v, want %+v", session.Usage, used)
	}
	if s.request("GET", "/v1/agents/"+agent, "", &registered); !reflect.DeepEqual(registered.Usage, used) {
		t.Errorf("the agent's usage = %+v, want %+v", registered.Usage, used)
	}
	second := tell(t, remote, saying(first.ContextID, "again"))
	running := s.service.TurnWith(t, string(second.ID))
	running.Tell("started", started)
	running.Tell("message.delta", map[string]string{"text": "Partly"})
	turns := "/v1/sessions/" + first.ContextID + "/turns"
	// itemTypes returns the types of the turn's items.
	itemTypes := func(turn v1.Turn) string {
		var types []string
		for _, item := range turn.Items {
			var decoded struct{ Type string }
			_ = json.Unmarshal(item, &decoded)
			types = append(types, decoded.Type)
		}
		return strings.Join(types, " ")
	}
	// said returns the text of the turn's message.
	said := func(turn v1.Turn) string {
		var message a2a.Message
		if json.Unmarshal(turn.Message, &message) != nil || len(message.Parts) != 1 {
			return ""
		}
		return message.Parts[0].Text()
	}

	var listed v1.Turns
	eventually(t, "the running turn has said something", func() bool {
		s.request("GET", turns, "", &listed)
		return len(listed.Turns) == 2 && itemTypes(listed.Turns[0]) == "message"
	})
	newest, oldest := listed.Turns[0], listed.Turns[1]
	if newest.ID != string(second.ID) || newest.Seq != 2 || newest.State != v1.TurnRunning || newest.EndedAt != nil || said(newest) != "again" {
		t.Errorf("the running turn = %+v", newest)
	}
	if oldest.ID != string(first.ID) || oldest.Seq != 1 || oldest.State != v1.TurnCompleted || oldest.StopReason != "end_turn" ||
		oldest.StartedAt == nil || oldest.EndedAt == nil || said(oldest) != "hello" || itemTypes(oldest) != "thought tool_call message" {
		t.Errorf("the completed turn = %+v, with items %s", oldest, itemTypes(oldest))
	}
	var page v1.Turns
	if s.request("GET", turns+"?limit=1", "", &page); len(page.Turns) != 1 || page.Turns[0].ID != string(second.ID) {
		t.Errorf("first page = %+v", page.Turns)
	}
	if s.request("GET", turns+"?limit=1&before=2", "", &page); len(page.Turns) != 1 || page.Turns[0].ID != string(first.ID) {
		t.Errorf("second page = %+v", page.Turns)
	}
	for _, query := range []string{"?limit=0", "?limit=101", "?before=0", "?before=a"} {
		s.refused(http.StatusBadRequest, "GET", turns+query, "")
	}
	s.refused(http.StatusNotFound, "GET", "/v1/sessions/"+uuid.NewString()+"/turns", "")
	running.Tell("finished", finished)
}

// The list of a session's turns tells the turns that the agent no longer
// remembers, as when the session's next turn starts in a new sandbox, whose
// runner tells no turn before.
func TestTurnsTellWhatTheAgentForgot(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	remote := s.remote(s.agent(), a2a.TransportProtocolHTTPJSON)
	first := tell(t, remote, saying("", "hello"))
	given := s.service.TurnWith(t, string(first.ID))
	given.Tell("started", started)
	given.Tell("finished", finished)
	eventually(t, "the first task completes", func() bool { return task(t, remote, first.ID).Status.State == a2a.TaskStateCompleted })
	turns := "/v1/sessions/" + first.ContextID + "/turns"
	var listed v1.Turns
	if s.request("GET", turns, "", &listed); len(listed.Turns) != 1 || listed.Turns[0].ForgottenAt != nil {
		t.Errorf("the turns while the agent remembers them = %+v", listed.Turns)
	}
	next := tell(t, remote, saying(first.ContextID, "again"))
	again := s.service.TurnWith(t, string(next.ID))
	again.Tell("started", map[string]any{"harness_session_id": "s-2"})
	again.Tell("finished", finished)
	eventually(t, "the first turn is listed as forgotten", func() bool {
		s.request("GET", turns, "", &listed)
		return len(listed.Turns) == 2 && listed.Turns[0].ForgottenAt == nil &&
			listed.Turns[1].ForgottenAt != nil && listed.Turns[1].ForgottenAfter == ""
	})
}

// A session ends whatever its sandbox is doing, which is deleted once it can be.
func TestEndSessionWithBusySandbox(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	remote := s.remote(s.agent(), a2a.TransportProtocolHTTPJSON)
	sent := tell(t, remote, saying("", "hello"))
	given := s.service.TurnWith(t, string(sent.ID))
	given.Tell("started", started)
	given.Tell("finished", finished)
	eventually(t, "the task completes", func() bool { return task(t, remote, sent.ID).Status.State == a2a.TaskStateCompleted })

	path := "/v1/sessions/" + sent.ContextID
	s.service.Operate(given.Sandbox, 1000)
	var ended v1.Session
	if status := s.request("DELETE", path, "", &ended); status != http.StatusOK || ended.EndedAt == nil || ended.Sandbox == "" || s.service.UID(given.Sandbox) == "" {
		t.Fatalf("DELETE = %d, %+v, want the ended session with its sandbox", status, ended)
	}
	s.service.Operate(given.Sandbox, 1)
	eventually(t, "the sandbox is deleted", func() bool {
		var read v1.Session
		s.request("GET", path, "", &read)
		return read.Sandbox == "" && s.service.UID(given.Sandbox) == ""
	})
}

// A session with a turn that runs is not ended.
func TestABusySessionDoesNotEnd(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	remote := s.remote(s.agent(), a2a.TransportProtocolHTTPJSON)
	sent := tell(t, remote, saying("", "hello"))
	s.service.TurnWith(t, string(sent.ID)).Tell("started", started)
	if code := s.refused(http.StatusConflict, "DELETE", "/v1/sessions/"+sent.ContextID, ""); code != "session_busy" {
		t.Errorf("code %q", code)
	}
}

// The egress gateway gets a provider's key for the sandbox of a session in
// which a turn of the provider's agent runs, and metrics count the turns.
func TestTheGatewayAndMetricsAreServed(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	agent := s.agent()
	var read v1.Agent
	s.request("GET", "/v1/agents/"+agent, "", &read)
	remote := s.remote(agent, a2a.TransportProtocolHTTPJSON)
	sent := tell(t, remote, saying("", "hello"))
	given := s.service.TurnWith(t, string(sent.ID))
	given.Tell("started", started)

	made := s.service.Made()[given.Sandbox]
	host, err := sandbox.HostOf("https://models.example.com/v1")
	if err != nil {
		t.Fatal(err)
	}
	key := gateway.ProviderKey(uuid.MustParse(read.Provider), host)
	found := false
	for _, secret := range made.Egress.Secrets {
		found = found || secret.URI == key
	}
	if !found {
		t.Fatalf("the egress of the sandbox has no key %s: %+v", key, made.Egress.Secrets)
	}
	actor := "spiffe://substrate-actor.local/actor/" + atespace + "/" + given.Sandbox
	answer, err := s.gateway.FetchSecret(context.Background(), &credprovider.FetchSecretRequest{Uri: key, ActorSpiffeId: actor})
	if err != nil || string(answer.GetOpaqueBytes()) != "sk-a-key" {
		t.Errorf("FetchSecret = %v, %v", answer, err)
	}

	given.Tell("finished", finished)
	// The turn is counted once it has ended in the store.
	eventually(t, "the metrics count the completed turn", func() bool {
		response, err := httpClient.Get(s.metrics + "/metrics")
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		exposed, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		const size = len(`started{"harness_session_id":"s-1"}finished{"stop_reason":"end_turn"}`)
		report := string(exposed)
		return strings.Contains(report, `aviary_turns_ended_total{harness="opencode",reason="",state="completed"} 1`) &&
			strings.Contains(report, `aviary_turn_recorded_events_sum{harness="opencode",state="completed"} 2`+"\n") &&
			strings.Contains(report, fmt.Sprintf(`aviary_turn_generated_bytes_sum{harness="opencode",state="completed"} %d`+"\n", size))
	})
}

func TestLargeItemMetadata(t *testing.T) {
	for _, binding := range bindings {
		t.Run(string(binding), func(t *testing.T) {
			t.Parallel()
			s := install(t).supervisor()
			remote := s.remote(s.agent(), binding, activity)
			sent := tell(t, remote, saying("", "run"))
			runner := s.service.TurnWith(t, string(sent.ID))
			runner.Tell("started", started)
			ids := []string{
				strings.Repeat("a", 1<<10), strings.Repeat("b", 2<<10),
				strings.Repeat("가<", 20<<10),
				strings.Repeat("d", 3<<10), strings.Repeat("e", 5<<10),
			}
			for _, id := range ids {
				runner.Tell("tool.call", map[string]string{"id": id, "title": "read"})
			}
			runner.Tell("tool.update", map[string]string{"id": ids[2], "status": "completed", "output": "ok"})
			runner.Tell("approval.requested", asks)
			eventually(t, "the approval follows the tools", func() bool {
				return task(t, remote, sent.ID).Status.State == a2a.TaskStateInputRequired
			})
			sub := receiving(t, remote.SubscribeToTask(t.Context(), &a2a.SubscribeToTaskRequest{ID: sent.ID}))
			asked := expect[*a2a.Task](sub)
			sub.ended()
			check := func(view *a2a.Task, count int) {
				t.Helper()
				record, _ := view.Metadata[activity].(map[string]any)
				items, _ := record["items"].([]any)
				if len(items) != count || record["next_item"] != nil || record["incomplete"] == true {
					t.Fatal("unexpected activity page", len(items))
				}
				for n, id := range ids {
					call, _ := items[n].(map[string]any)
					if call["id"] != id || call["title"] != "read" || n == 2 && call["output"] != "ok" {
						t.Fatal("missing or changed tool", n)
					}
				}
			}
			check(asked, 6)
			finish := sending(t, remote, answering(t, asked, "1", "once"))
			if id, choice := runner.Answered(t); id != "1" || choice != "once" {
				t.Fatal("approval", id, choice)
			}
			runner.Tell("approval.resolved", map[string]string{"id": "1", "outcome": "selected", "option_id": "once"})
			runner.Tell("message.delta", map[string]string{"text": "done"})
			runner.Tell("finished", finished)
			if finish().Status.State != a2a.TaskStateCompleted {
				t.Fatal("turn did not complete")
			}
			check(task(t, remote, sent.ID), 7)
			list, err := remote.ListTasks(t.Context(), &a2a.ListTasksRequest{ContextID: sent.ContextID, IncludeArtifacts: true})
			if err != nil || len(list.Tasks) != 1 {
				t.Fatal("task list", err)
			}
			check(list.Tasks[0], 7)
			saved, _, err := s.store.RestoreTurn(t.Context(), uuid.MustParse(string(sent.ID)))
			if err != nil || saved.Turn.RecordIncomplete || saved.Checkpoint.RecordedSeq != 11 || saved.Turn.State != store.TurnCompleted {
				t.Fatal("restore", err)
			}
			next := tell(t, remote, saying(sent.ContextID, "again"))
			given := s.service.TurnWith(t, string(next.ID))
			given.Tell("started", started)
			given.Tell("finished", finished)
			eventually(t, "neighboring turn completes", func() bool { return task(t, remote, next.ID).Status.State == a2a.TaskStateCompleted })
			var page v1.Turns
			if s.request("GET", "/v1/sessions/"+sent.ContextID+"/turns", "", &page) != http.StatusOK ||
				len(page.Turns) != 2 || page.Turns[0].ID != string(next.ID) || page.Turns[1].ID != string(sent.ID) ||
				len(page.Turns[1].Items) != 7 || page.Turns[1].NextItem != 0 {
				t.Fatal("session history")
			}
			var tool struct{ ID string }
			if json.Unmarshal(page.Turns[1].Items[2], &tool) != nil || tool.ID != ids[2] {
				t.Fatal("changed tool ID in session history")
			}
		})
	}
}

func TestLargeHistoryPages(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	agent, session := s.agent(), uuid.New()
	s.stop()
	storetest.Exec(t, s.database, "insert into sessions (id, agent_id) values ($1, $2)", session, uuid.MustParse(agent))
	const large = 11 << 20
	for seq := 1; seq <= 3; seq++ {
		id, writer := uuid.New(), uuid.New()
		storetest.Exec(t, s.database, `insert into turns (id,session_id,seq,state,execution_id,writer_id)
            values ($1,$2,$3,'running',gen_random_uuid(),$4)`, id, session, seq, writer)
		saved, _, err := s.store.RestoreTurn(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		fields := func(text string) map[string]turnrecord.Field {
			return map[string]turnrecord.Field{"text": {Format: turnrecord.UTF8, Data: []byte(text)}}
		}
		final := store.TurnProgress{Through: 3, LastOutput: 2, GeneratedBytes: 3, Items: []turnrecord.Change{
			{Seq: 1, Header: json.RawMessage(`{"type":"message"}`), Fields: fields(strconv.Itoa(seq))},
		}}
		if seq == 2 {
			final.Items = append(final.Items, turnrecord.Change{Seq: 2, Header: json.RawMessage(`{"type":"thought"}`), Fields: fields(strings.Repeat("x", large))})
		}
		if _, err := s.store.FinishTurnRecord(t.Context(), writer, saved.Checkpoint, &final, store.Outcome{StopReason: "end_turn", Incomplete: seq == 2}); err != nil {
			t.Fatal(err)
		}
	}

	s = s.installation.supervisor()
	remote := s.remote(agent, a2a.TransportProtocolHTTPJSON)
	req := &a2a.ListTasksRequest{ContextID: session.String(), Status: a2a.TaskStateCompleted}
	path := "/v1/sessions/" + session.String() + "/turns"
	var page v1.Turns
	if s.request("GET", path, "", &page) != 200 || len(page.Turns) != 3 {
		t.Fatalf("got %d turns", len(page.Turns))
	}
	// A private thought takes the same space on the task page regardless of its original size.
	all, err := remote.ListTasks(t.Context(), req)
	if err != nil || len(all.Tasks) != 3 || all.TotalSize != 3 || all.NextPageToken != "" {
		t.Fatal("an omitted thought shortened the task page", err)
	}
	req.PageSize = 1
	for seq := 3; seq > 0; seq-- {
		turn := page.Turns[3-seq]
		if turn.Seq != seq || string(all.Tasks[3-seq].ID) != turn.ID {
			t.Fatal(turn.Seq)
		}
		if seq == 2 {
			if !turn.Incomplete || len(turn.Items) != 2 || len(turn.Items[1]) > 8192 || len(turn.Excerpts) != 1 || turn.Excerpts[0].End != large {
				t.Fatal("large turn lost its preview, source or incomplete flag")
			}
			ref := turn.Excerpts[0]
			target := path + "/" + turn.ID + "/source?item=2&field=thought&generation=1&end=" + strconv.Itoa(large)
			s.refused(410, "GET", target, "")
			target = strings.Replace(target, "field=thought", "field="+ref.Field, 1)
			res, err := httpClient.Get(s.api + target)
			if err != nil {
				t.Fatal(err)
			}
			h := sha256.New()
			n, err := io.Copy(h, res.Body)
			res.Body.Close()
			if err != nil || res.StatusCode != 200 || n != large || hex.EncodeToString(h.Sum(nil)) != ref.SHA256 {
				t.Fatalf("source: %d %d %v", res.StatusCode, n, err)
			}
		}
		listed, err := remote.ListTasks(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		if len(listed.Tasks) != 1 || string(listed.Tasks[0].ID) != turn.ID || listed.TotalSize != 3 ||
			(listed.NextPageToken == "") != (seq == 1) {
			t.Fatalf("at %d: got %d of %d tasks, token %q", seq, len(listed.Tasks), listed.TotalSize, listed.NextPageToken)
		}
		req.PageToken = listed.NextPageToken
	}
	req.PageSize = 0
	req.HistoryLength = new(int)
	listed, err := remote.ListTasks(t.Context(), req)
	if err != nil || len(listed.Tasks) != 3 || listed.NextPageToken != "" {
		t.Fatalf("status-only page: %+v, %v", listed, err)
	}
}

func TestCardLastMessage(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	agent, session, id, writer := s.agent(), uuid.New(), uuid.New(), uuid.New()
	s.stop()
	storetest.Exec(t, s.database, "insert into sessions (id,agent_id) values ($1,$2)", session, uuid.MustParse(agent))
	storetest.Exec(t, s.database, `insert into turns(id,session_id,seq,state,execution_id,writer_id)
		values($1,$2,1,'running',gen_random_uuid(),$3)`, id, session, writer)
	turn, record, err := s.store.RestoreTurn(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	add := func(kind, data string) {
		t.Helper()
		if _, err := record.Add(kind, data); err != nil {
			t.Fatal(err)
		}
	}
	add("message.delta", `{"text":"Starting"}`)
	for i := 1; i <= 2048; i++ {
		add("tool.call", fmt.Sprintf(`{"id":"%d","status":"completed"}`, i))
	}
	add("message.delta", `{"message_id":"final","text":"`+strings.Repeat("y", 6000)+`"}`)
	add("tool.call", `{"id":"cleanup\u0000after"}`)
	changes, err := record.ChangedItems()
	if err != nil {
		t.Fatal(err)
	}
	prog := store.TurnProgress{Through: 2052, LastOutput: 2051, GeneratedBytes: 2052, Items: changes}
	if _, err := s.store.FinishTurnRecord(t.Context(), writer, turn.Checkpoint, &prog, store.Outcome{StopReason: "end_turn"}); err != nil {
		t.Fatal(err)
	}

	s = s.installation.supervisor()
	path := "/v1/sessions/" + session.String() + "/turns"
	var listed v1.Turns
	if s.request("GET", path, "", &listed) != 200 || len(listed.Turns) != 1 {
		t.Fatal("missing turn")
	}
	card := listed.Turns[0]
	if card.LastMessageItem != 2050 || card.NextItem != 32 || card.Revision == nil {
		t.Fatal(card.LastMessageItem, card.NextItem, card.Revision)
	}
	var page v1.ItemPage
	target := fmt.Sprintf("%s/%s/items?revision=%d&after=%d", path, card.ID, *card.Revision, card.LastMessageItem-1)
	if s.request("GET", target, "", &page) != 200 || len(page.Items) != 2 || page.NextItem != 0 ||
		len(page.Excerpts) != 1 || page.Excerpts[0].Item != 2050 || page.Excerpts[0].End != 6000 ||
		!strings.Contains(string(page.Items[1]), "cleanup") {
		t.Fatal("last message", len(page.Items), page.Excerpts)
	}
}
