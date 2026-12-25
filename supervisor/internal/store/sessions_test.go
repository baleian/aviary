package store_test

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
)

// A session begins with its first turn. A session that is not created leaves
// nothing behind.
func TestCreateSession(t *testing.T) {
	t.Parallel()
	st := open(t)
	agent := st.agentOf("opencode")
	id := uuid.New()
	session, turn, queued, err := st.CreateSession(ctx, agent.ID, id, nil, 0, nil, store.Person{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if session.AgentID != agent.ID || session.EndedAt != nil || session.Sandbox != "" || session.Title != "" {
		t.Errorf("session = %+v", session)
	}
	if turn.ID != id || turn.SessionID != session.ID || turn.Seq != 1 || turn.State != store.TurnQueued || queued != 1 {
		t.Errorf("turn = %+v, queued = %d, want the first turn of the session, queued", turn, queued)
	}
	if _, _, _, err := st.CreateSession(ctx, uuid.New(), uuid.New(), nil, 0, nil, store.Person{}, ""); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("CreateSession of no agent: %v, want ErrNotFound", err)
	}
	// With one turn queued and room for one, a second session is refused.
	if _, _, _, err := st.CreateSession(ctx, agent.ID, uuid.New(), nil, 1, nil, store.Person{}, ""); !errors.Is(err, store.ErrQueueFull) {
		t.Errorf("CreateSession beyond the queue limit: %v, want ErrQueueFull", err)
	}
	if listed, err := st.Sessions(ctx, []uuid.UUID{agent.ID}, store.Listing{Limit: 10}); err != nil || len(listed) != 1 {
		t.Errorf("Sessions = %+v, %v, want only the session that was created", listed, err)
	}
}

// A session that an agent opens names the session from which the agent
// called and the first session of the chain, one deeper.
func TestSessionChains(t *testing.T) {
	t.Parallel()
	st := open(t)
	agent := st.agentOf("opencode")
	first, _, _, err := st.CreateSession(ctx, agent.ID, uuid.New(), nil, 0, nil, store.Person{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if first.Parent != uuid.Nil || first.Root != uuid.Nil || first.Depth != 0 || first.RootID() != first.ID {
		t.Errorf("a client's session = %+v, want no chain", first)
	}
	second, _, _, err := st.CreateSession(ctx, agent.ID, uuid.New(), nil, 0, &first, store.Person{}, "")
	if err != nil {
		t.Fatal(err)
	}
	third, _, _, err := st.CreateSession(ctx, agent.ID, uuid.New(), nil, 0, &second, store.Person{}, "")
	if err != nil {
		t.Fatal(err)
	}
	read, err := st.Session(ctx, third.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, got := range []store.Session{third, read} {
		if got.Parent != second.ID || got.Root != first.ID || got.Depth != 2 || got.RootID() != first.ID {
			t.Errorf("the third session = %+v, want the second as its parent, the first as its root, at depth 2", got)
		}
	}
	if second.Parent != first.ID || second.Root != first.ID || second.Depth != 1 {
		t.Errorf("the second session = %+v, want the first as its parent and root, at depth 1", second)
	}
}

// A session keeps its owner, and an owner's sessions of an agent are listed
// apart from the others'.
func TestOwnedSessions(t *testing.T) {
	t.Parallel()
	st := open(t)
	agent := st.agentOf("opencode")
	alice := store.Person{Issuer: "https://idp.example.com", Subject: "alice"}
	// The same subject of another issuer is someone else.
	elsewhere := store.Person{Issuer: "https://other.example.com", Subject: "alice"}
	var hers []uuid.UUID
	for _, owner := range []store.Person{alice, elsewhere, alice, {}} {
		session, first, _, err := st.CreateSession(ctx, agent.ID, uuid.New(), nil, 0, nil, owner, "")
		if err != nil {
			t.Fatal(err)
		}
		if read, err := st.Session(ctx, session.ID); err != nil || read.Owner != owner || session.Owner != owner {
			t.Errorf("the session of %+v = %+v, read as %+v, %v", owner, session, read, err)
		}
		// The owner sent the session's first turn.
		if first.Sender != owner {
			t.Errorf("the sender of the first turn of the session of %+v = %+v", owner, first.Sender)
		}
		if owner == alice {
			hers = append(hers, session.ID)
		}
	}
	agents := []uuid.UUID{agent.ID}
	owned, err := st.Sessions(ctx, agents, store.Listing{Owner: alice, Limit: 10})
	if err != nil || len(owned) != 2 || owned[0].ID != hers[1] || owned[1].ID != hers[0] {
		t.Errorf("the sessions of alice = %+v, %v, want the two of alice, newest first", owned, err)
	}
	if older, err := st.Sessions(ctx, agents, store.Listing{Owner: alice, Before: hers[1], Limit: 10}); err != nil || len(older) != 1 || older[0].ID != hers[0] {
		t.Errorf("the sessions of alice before the newest = %+v, %v, want the first", older, err)
	}
	if _, _, err := st.CreateTurn(ctx, uuid.New(), hers[0], nil, alice, "", 0); err != nil {
		t.Fatal(err)
	}
	active, err := st.Sessions(ctx, agents, store.Listing{Owner: alice, Order: store.LatestActiveFirst, Limit: 1})
	if err != nil || len(active) != 1 || active[0].ID != hers[0] {
		t.Errorf("the session of alice that was active last = %+v, %v, want the one with the newest message", active, err)
	}
	if rest, err := st.Sessions(ctx, agents, store.Listing{Owner: alice, Order: store.LatestActiveFirst, Before: active[0].ID, BeforeAt: active[0].ActiveAt, Limit: 10}); err != nil ||
		len(rest) != 1 || rest[0].ID != hers[1] {
		t.Errorf("the sessions of alice active before = %+v, %v, want the other", rest, err)
	}
	if all, err := st.Sessions(ctx, agents, store.Listing{Limit: 10}); err != nil || len(all) != 4 {
		t.Errorf("Sessions = %+v, %v, want all four", all, err)
	}
}

func TestSessions(t *testing.T) {
	t.Parallel()
	st := open(t)
	agent := st.agentOf("opencode")
	var ids []uuid.UUID
	for range 3 {
		ids = append(ids, st.sessionOf(agent.ID))
	}
	other, err := st.Session(ctx, st.session())
	if err != nil {
		t.Fatal(err)
	}
	agents := []uuid.UUID{agent.ID}
	newest, err := st.Sessions(ctx, agents, store.Listing{Limit: 2})
	if err != nil || len(newest) != 2 || newest[0].ID != ids[2] || newest[1].ID != ids[1] {
		t.Errorf("Sessions = %+v, %v, want the two newest, newest first", newest, err)
	}
	older, err := st.Sessions(ctx, agents, store.Listing{Before: ids[1], Limit: 2})
	if err != nil || len(older) != 1 || older[0].ID != ids[0] {
		t.Errorf("Sessions before the second = %+v, %v, want the first", older, err)
	}
	// A message makes the oldest session the one that was active last.
	st.queue(ids[0])
	active, err := st.Sessions(ctx, agents, store.Listing{Order: store.LatestActiveFirst, Limit: 2})
	if err != nil || len(active) != 2 || active[0].ID != ids[0] || active[1].ID != ids[2] {
		t.Errorf("Sessions by activity = %+v, %v, want the first and the newest", active, err)
	}
	inactive, err := st.Sessions(ctx, agents, store.Listing{Order: store.LongestInactiveFirst, Limit: 2})
	if err != nil || len(inactive) != 2 || inactive[0].ID != ids[1] || inactive[1].ID != ids[2] {
		t.Errorf("Sessions by inactivity = %+v, %v, want the second and the newest", inactive, err)
	}
	last := inactive[1]
	if rest, err := st.Sessions(ctx, agents, store.Listing{Order: store.LongestInactiveFirst, Before: last.ID, BeforeAt: last.ActiveAt, Limit: 2}); err != nil ||
		len(rest) != 1 || rest[0].ID != ids[0] {
		t.Errorf("Sessions by inactivity after the newest = %+v, %v, want the first", rest, err)
	}
	last = active[1]
	if rest, err := st.Sessions(ctx, agents, store.Listing{Order: store.LatestActiveFirst, Before: last.ID, BeforeAt: last.ActiveAt, Limit: 2}); err != nil ||
		len(rest) != 1 || rest[0].ID != ids[1] {
		t.Errorf("Sessions by activity after the newest = %+v, %v, want the second", rest, err)
	}
	// The sessions of several agents are listed together.
	if both, err := st.Sessions(ctx, []uuid.UUID{agent.ID, other.AgentID}, store.Listing{Limit: 10}); err != nil || len(both) != 4 || both[0].ID != other.ID {
		t.Errorf("Sessions of two agents = %+v, %v, want the four, the other agent's first", both, err)
	}
	if err := st.SetSessionTitle(ctx, ids[0], "A title"); err != nil {
		t.Fatal(err)
	}
	if kept, err := st.Session(ctx, ids[0]); err != nil || kept.Title != "A title" {
		t.Errorf("Session = %+v, %v, want the title", kept, err)
	}
	if _, err := st.Session(ctx, uuid.New()); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Session of none: %v, want ErrNotFound", err)
	}
}

func TestFindSessions(t *testing.T) {
	t.Parallel()
	st := open(t)
	agent := st.agentOf("opencode")
	ada := store.Person{Issuer: "https://idp.example.com", Subject: "one"}
	other := store.Person{Issuer: "https://other.example.com", Subject: "one"}
	open := func(owner store.Person, name string) uuid.UUID {
		t.Helper()
		session, _, _, err := st.CreateSession(ctx, agent.ID, uuid.New(), nil, 0, nil, owner, name)
		if err != nil {
			t.Fatal(err)
		}
		return session.ID
	}
	failed := open(ada, "Ada Lovelace")
	failedTurn := st.dispatch().TurnID
	st.claim(failedTurn, st.writer)
	st.end(failedTurn, store.Outcome{Failure: store.Failure{Reason: store.FailureHarness}})
	if err := st.SetSessionTitle(ctx, failed, "배포 100%_Done"); err != nil {
		t.Fatal(err)
	}
	running := open(other, "Grace")
	st.authorize(st.dispatch().TurnID)
	dispatching := open(ada, "Ada Lovelace")
	st.dispatch()
	queued := open(store.Person{}, "")
	idle := st.sessionOf(agent.ID)
	// Every session has the same activity time. The ID breaks the tie.
	at := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	storetest.Exec(t, st.database, "update sessions set active_at = $1", at)
	for _, test := range []struct {
		listing store.Listing
		want    []uuid.UUID
	}{
		{store.Listing{Search: "배포"}, []uuid.UUID{failed}},
		{store.Listing{Search: "배"}, []uuid.UUID{failed}},
		{store.Listing{Search: strings.ToUpper(failed.String())}, []uuid.UUID{failed}},
		{store.Listing{Search: strings.ToUpper(failed.String()[24:])}, []uuid.UUID{failed}},
		{store.Listing{Search: "%%"}, nil},
		{store.Listing{Search: "00%_D", Statuses: []string{"failed"}}, []uuid.UUID{failed}},
		{store.Listing{Search: "ada", Statuses: []string{"idle"}}, nil},
		{store.Listing{Search: "%_done"}, []uuid.UUID{failed}},
		{store.Listing{Search: "%"}, []uuid.UUID{failed}},
		{store.Listing{Search: "_"}, []uuid.UUID{failed}},
		{store.Listing{Search: "LOVELACE"}, []uuid.UUID{dispatching, failed}},
		{store.Listing{Search: "grace", Owner: ada}, nil},
		{store.Listing{Owner: ada, Statuses: []string{"running"}}, []uuid.UUID{dispatching}},
		{store.Listing{Statuses: []string{"failed"}}, []uuid.UUID{failed}},
		{store.Listing{Statuses: []string{"queued"}}, []uuid.UUID{queued}},
		{store.Listing{Statuses: []string{"idle"}}, []uuid.UUID{idle}},
		{store.Listing{Statuses: []string{"running", "queued"}}, []uuid.UUID{queued, dispatching, running}},
		{store.Listing{Statuses: []string{"queued", "queued"}}, []uuid.UUID{queued}},
		{store.Listing{Search: "ada", Limit: 1, Before: dispatching, BeforeAt: at}, []uuid.UUID{failed}},
		{store.Listing{Search: "ada", Statuses: []string{"running", "failed"}, Limit: 1}, []uuid.UUID{dispatching}},
		{store.Listing{Search: "ada", Statuses: []string{"running", "failed"}, Limit: 1, Before: dispatching, BeforeAt: at}, []uuid.UUID{failed}},
	} {
		// None has used tokens: their order is that of the IDs as well.
		for _, order := range []store.Order{store.NewestFirst, store.LatestActiveFirst, store.MostTokensFirst} {
			listing := test.listing
			listing.Order = order
			if listing.Limit == 0 {
				listing.Limit = 10
			}
			listed, err := st.Sessions(ctx, []uuid.UUID{agent.ID}, listing)
			var got []uuid.UUID
			for _, session := range listed {
				got = append(got, session.ID)
			}
			if err != nil || !slices.Equal(got, test.want) {
				t.Errorf("Sessions with %+v = %v, %v, want %v", listing, got, err, test.want)
			}
		}
		// The longest inactive first is the other way around.
		if test.listing.Limit > 0 {
			continue
		}
		listing := test.listing
		listing.Order, listing.Limit = store.LongestInactiveFirst, 10
		listed, err := st.Sessions(ctx, []uuid.UUID{agent.ID}, listing)
		var got []uuid.UUID
		for _, session := range slices.Backward(listed) {
			got = append(got, session.ID)
		}
		if err != nil || !slices.Equal(got, test.want) {
			t.Errorf("Sessions with %+v = %v backward, %v, want %v", listing, got, err, test.want)
		}
	}
}

// The sessions that agents opened are listed apart from those that clients
// did, also once the session that opened them is deleted.
func TestCalledSessions(t *testing.T) {
	t.Parallel()
	st := open(t)
	agent := st.agentOf("opencode")
	ada := store.Person{Issuer: "https://idp.example.com", Subject: "ada"}
	begin := func(parent *store.Session) store.Session {
		t.Helper()
		session, turn, _, err := st.CreateSession(ctx, agent.ID, uuid.New(), nil, 0, parent, ada, "Ada")
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.CancelTurn(ctx, turn.ID, store.Person{}, ""); err != nil {
			t.Fatal(err)
		}
		return session
	}
	end := func(session store.Session) {
		t.Helper()
		if _, err := st.EndSession(ctx, session.ID, ""); err != nil {
			t.Fatal(err)
		}
	}
	gone := begin(nil)
	orphan := begin(&gone)
	end(gone)
	if err := st.DeleteSession(ctx, gone.ID); err != nil {
		t.Fatal(err)
	}
	first := begin(nil)
	called := begin(&first)
	past, pastCalled := begin(nil), begin(&first)
	end(past)
	end(pastCalled)
	storetest.Exec(t, st.database, "update session_status set asking = true")
	storetest.Exec(t, st.database, "update sessions set title = 'Look'")

	yes, no := true, false
	open, over := [2][]uuid.UUID{{first.ID}, {called.ID, orphan.ID}}, [2][]uuid.UUID{{past.ID}, {pastCalled.ID}}
	both := [2][]uuid.UUID{{past.ID, first.ID}, {pastCalled.ID, called.ID, orphan.ID}}
	for _, test := range []struct {
		listing store.Listing
		want    [2][]uuid.UUID
	}{
		{store.Listing{}, both},
		{store.Listing{Owner: ada}, both},
		{store.Listing{Ended: &no}, open},
		{store.Listing{Ended: &yes}, over},
		{store.Listing{Ended: &yes, Owner: ada}, over},
		{store.Listing{Search: "look"}, both},
		{store.Listing{Search: "ada", Ended: &no}, open},
		{store.Listing{Statuses: []string{"waiting"}}, open},
		{store.Listing{Statuses: []string{"waiting"}, Search: "look"}, open},
	} {
		for i, only := range []*bool{&no, &yes} {
			for _, order := range []store.Order{store.NewestFirst, store.LatestActiveFirst, store.MostTokensFirst} {
				listing := test.listing
				listing.Called, listing.Order, listing.Limit = only, order, 10
				listed, err := st.Sessions(ctx, []uuid.UUID{agent.ID}, listing)
				var got []uuid.UUID
				for _, session := range listed {
					got = append(got, session.ID)
				}
				if err != nil || !slices.Equal(got, test.want[i]) {
					t.Errorf("Sessions with %+v, called %t = %v, %v, want %v", listing, *only, got, err, test.want[i])
				}
			}
		}
	}
	waiting, err := st.Sessions(ctx, []uuid.UUID{agent.ID}, store.Listing{Order: store.LongestWaitingFirst, Called: &no, Limit: 10})
	if err != nil || len(waiting) != 1 || waiting[0].ID != first.ID {
		t.Errorf("the sessions that wait and no agent opened = %+v, %v, want the first", waiting, err)
	}
}

// The session that took the most tokens comes first, but for those that its
// model read again from its cache. The ID breaks a tie, also between pages.
func TestHeaviestSessions(t *testing.T) {
	t.Parallel()
	st := open(t)
	agent := st.agentOf("opencode")
	var ids []uuid.UUID
	for _, used := range []struct {
		total  int64
		cached *int64
	}{{100, nil}, {9000, new(int64(8950))}, {0, nil}, {100, new(int64(0))}, {700, new(int64(200))}} {
		id := st.sessionOf(agent.ID)
		storetest.Exec(t, st.database, "update sessions set total_tokens = $2, cached_read_tokens = $3 where id = $1", id, used.total, used.cached)
		ids = append(ids, id)
	}
	want := []uuid.UUID{ids[4], ids[3], ids[0], ids[1], ids[2]}
	for _, limit := range []int{1, 2, 10} {
		listing := store.Listing{Order: store.MostTokensFirst, Limit: limit}
		var got []uuid.UUID
		for range want {
			page, err := st.Sessions(ctx, []uuid.UUID{agent.ID}, listing)
			if err != nil {
				t.Fatal(err)
			}
			if len(page) == 0 {
				break
			}
			for _, session := range page {
				got = append(got, session.ID)
			}
			last := page[len(page)-1]
			listing.Before, listing.BeforeTokens = last.ID, last.Usage.TotalTokens
			if cached := last.Usage.CachedReadTokens; cached != nil {
				listing.BeforeTokens -= *cached
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("Sessions by tokens, %d at a time = %v, want %v", limit, got, want)
		}
	}
}

// A session is in the background, and not idle, while only work beside its
// turns goes on. One whose newest turn runs or failed has that status,
// whatever goes on beside it.
func TestSessionsInTheBackground(t *testing.T) {
	t.Parallel()
	st := open(t)
	agent := st.agentOf("opencode")
	work := func(session uuid.UUID, kind, name string, ended bool) {
		t.Helper()
		storetest.Exec(t, st.database, `insert into session_work (session_id, stream_id, start_seq, id, charged_to, `+kind+`, cancellable, state, ended_at)
			values ($1, gen_random_uuid(), 1, gen_random_uuid(), $1, $2, false, 'running', case when $3 then now() end)`, session, name, ended)
	}
	quiet, over, works, responds, failed := st.sessionOf(agent.ID), st.sessionOf(agent.ID), st.sessionOf(agent.ID), st.sessionOf(agent.ID), st.sessionOf(agent.ID)
	running := st.sessionOf(agent.ID)
	st.queue(running)
	storetest.Exec(t, st.database, "update session_status set state = 'failed' where session_id = $1", failed)
	work(over, "child", "a", true)
	work(works, "child", "a", false)
	work(works, "child", "b", false)
	work(responds, "parent", "a", false)
	work(failed, "child", "a", false)
	work(running, "child", "a", false)
	for _, test := range []struct {
		statuses []string
		want     []uuid.UUID
	}{
		{[]string{"background"}, []uuid.UUID{responds, works}},
		{[]string{"idle"}, []uuid.UUID{over, quiet}},
		{[]string{"idle", "background"}, []uuid.UUID{responds, works, over, quiet}},
		{[]string{"background", "failed"}, []uuid.UUID{failed, responds, works}},
	} {
		for _, order := range []store.Order{store.NewestFirst, store.MostTokensFirst} {
			listed, err := st.Sessions(ctx, []uuid.UUID{agent.ID}, store.Listing{Statuses: test.statuses, Order: order, Limit: 10})
			var got []uuid.UUID
			for _, session := range listed {
				got = append(got, session.ID)
			}
			if err != nil || !slices.Equal(got, test.want) {
				t.Errorf("Sessions %v, in order %d = %v, %v, want %v", test.statuses, order, got, err, test.want)
			}
		}
	}
	stats, err := st.SessionStats(ctx, []uuid.UUID{agent.ID}, store.StatsScope{})
	if err != nil || len(stats.Agents) != 1 || stats.Agents[0].Opened != 6 || stats.Agents[0].Idle != 2 || stats.Agents[0].Background != 2 {
		t.Errorf("SessionStats = %+v, %v, want 2 of the 6 idle, and 2 in the background", stats, err)
	}
	recent, err := st.RecentSessions(ctx, []uuid.UUID{agent.ID}, store.StatsScope{}, 10)
	told := map[uuid.UUID]string{}
	for _, session := range recent {
		told[session.ID] = session.Status
	}
	want := map[uuid.UUID]string{quiet: "idle", over: "idle", works: "background", responds: "background", failed: "failed", running: "queued"}
	if err != nil || !maps.Equal(told, want) {
		t.Errorf("RecentSessions tells %v, %v, want %v", told, err, want)
	}
}

// Requests count from when they came and follow-ups from when they began, for
// their agent and in their bucket alike, even if the last request of a
// follow-up's session came before the period.
func TestRequestStats(t *testing.T) {
	t.Parallel()
	st := open(t)
	agents := []uuid.UUID{st.agentOf("opencode").ID, st.agentOf("opencode").ID}
	slices.SortFunc(agents, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
	ada, bob := store.Person{Issuer: "https://idp.example.com", Subject: "ada"}, store.Person{Issuer: "https://idp.example.com", Subject: "bob"}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	at := func(hours float64) time.Time { return start.Add(time.Duration(hours * float64(time.Hour))) }
	asked := func(session uuid.UUID, state string, hours float64, tokens, cached any) {
		t.Helper()
		storetest.Exec(t, st.database, `insert into turns (id, session_id, seq, state, created_at, ended_at, total_tokens, input_tokens, output_tokens, cached_read_tokens)
			select gen_random_uuid(), $1, max(seq) + 1, $2, $3::timestamptz, case when $2 <> 'queued' then $3 end, $4::bigint, $4, 0, $5
			from turns where session_id = $1`, session, state, at(hours), tokens, cached)
		storetest.Exec(t, st.database, "update sessions set active_at = $2 where id = $1", session, at(hours))
	}
	first, second := st.ownedSession(agents[0], ada), st.ownedSession(agents[0], bob)
	quiet, waits := st.ownedSession(agents[1], ada), st.ownedSession(agents[1], bob)
	asked(first, "completed", -1, 1000, nil)
	asked(first, "completed", 0, 100, 80)
	asked(first, "failed", 25, nil, nil)
	asked(second, "completed", 26, 10, nil)
	asked(second, "completed", 48, 500, nil)
	asked(quiet, "completed", -5, 2000, nil)
	asked(waits, "queued", 40, 3, nil)
	storetest.Exec(t, st.database, `insert into session_work (session_id, stream_id, start_seq, id, charged_to, parent, cancellable, state, started_at, ended_at, total_tokens, input_tokens, output_tokens, cached_read_tokens)
		values ($1, $1, 1, gen_random_uuid(), $1, 'p', false, 'idle', $2, $2, 40, 40, 0, 30)`, quiet, at(30))

	until := at(48)
	starts := []time.Time{start, at(24), at(36), at(47)}
	for _, test := range []struct {
		name   string
		mine   bool
		starts []time.Time
		agents []string
		want   []string
	}{
		{"all", false, starts, []string{"3 of 2, 1 failed, 2 told 110/80", "1 of 1, 0 failed, 0 told 40/30"},
			[]string{"1 of 1, 0 failed, 1 told 100/80", "2 of 2, 1 failed, 1 told 50/30", "1 of 1, 0 failed, 0 told nothing", "0 of 0, 0 failed, 0 told nothing"}},
		{"ada's", true, starts, []string{"2 of 1, 1 failed, 1 told 100/80", "0 of 0, 0 failed, 0 told 40/30"},
			[]string{"1 of 1, 0 failed, 1 told 100/80", "1 of 1, 1 failed, 0 told 40/30", "0 of 0, 0 failed, 0 told nothing", "0 of 0, 0 failed, 0 told nothing"}},
		{"without buckets", false, nil, []string{"3 of 2, 1 failed, 2 told 110/80", "1 of 1, 0 failed, 0 told 40/30"}, nil},
	} {
		stats, err := st.SessionStats(ctx, agents, store.StatsScope{Caller: ada, Mine: test.mine, Since: &start, Until: &until, Starts: test.starts})
		if err != nil {
			t.Fatal(err)
		}
		tell := func(asked store.RequestStats) string {
			used := "nothing"
			if asked.Used {
				used = fmt.Sprintf("%d/%d", asked.Tokens, asked.Cached)
			}
			return fmt.Sprintf("%d of %d, %d failed, %d told %s", asked.Requests, asked.DistinctSessions, asked.FailedRequests, asked.Reported, used)
		}
		var got, buckets []string
		for _, agent := range stats.Agents {
			got = append(got, tell(agent.Asked))
		}
		for _, bucket := range stats.Buckets {
			buckets = append(buckets, tell(bucket))
		}
		if !slices.Equal(got, test.agents) || !slices.Equal(buckets, test.want) {
			t.Errorf("%s: agents %q, buckets %q\nwant %q, %q", test.name, got, buckets, test.agents, test.want)
		}
	}
}

// The session that has waited longest comes first, whichever is the newest.
// The ID breaks a tie.
func TestLongestWaitingSessions(t *testing.T) {
	t.Parallel()
	st := open(t)
	one, two := st.agentOf("opencode").ID, st.agentOf("opencode").ID
	ada := store.Person{Issuer: "https://idp.example.com", Subject: "ada"}
	noon := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	since := map[uuid.UUID]time.Time{}
	waiting := func(agent uuid.UUID, owner store.Person, at time.Time) uuid.UUID {
		t.Helper()
		id := st.ownedSession(agent, owner)
		storetest.Exec(t, st.database, "update session_status set asking = true where session_id = $1", id)
		storetest.Exec(t, st.database, "update session_status set waiting_since = $2 where session_id = $1", id, at)
		since[id] = at
		return id
	}
	last := waiting(one, ada, noon.Add(time.Hour))
	second := waiting(two, store.Person{}, noon)
	third := waiting(one, ada, noon)
	first := waiting(two, ada, noon.Add(-time.Hour))
	st.ownedSession(one, ada)
	if err := st.SetSessionTitle(ctx, last, "Deploy"); err != nil {
		t.Fatal(err)
	}
	yes, no := true, false
	for _, test := range []struct {
		listing store.Listing
		want    []uuid.UUID
	}{
		{store.Listing{}, []uuid.UUID{first, second, third, last}},
		{store.Listing{Statuses: []string{"waiting"}, Ended: &no}, []uuid.UUID{first, second, third, last}},
		{store.Listing{Ended: &yes}, nil},
		{store.Listing{Limit: 2}, []uuid.UUID{first, second}},
		{store.Listing{Limit: 2, Before: second, BeforeAt: noon}, []uuid.UUID{third, last}},
		{store.Listing{Before: last, BeforeAt: noon.Add(time.Hour)}, nil},
		{store.Listing{Owner: ada}, []uuid.UUID{first, third, last}},
		{store.Listing{Owner: ada, Limit: 1, Before: second, BeforeAt: noon}, []uuid.UUID{third}},
		{store.Listing{Ownerless: true}, []uuid.UUID{second}},
		{store.Listing{Search: "deploy"}, []uuid.UUID{last}},
		{store.Listing{Search: "deploy", Owner: store.Person{Issuer: ada.Issuer, Subject: "bob"}}, nil},
	} {
		listing := test.listing
		listing.Order, listing.Limit = store.LongestWaitingFirst, cmp.Or(listing.Limit, 10)
		listed, err := st.Sessions(ctx, []uuid.UUID{one, two}, listing)
		var got []uuid.UUID
		for _, session := range listed {
			got = append(got, session.ID)
			if session.WaitingSince == nil || !session.WaitingSince.Equal(since[session.ID]) {
				t.Errorf("%s waits since %v, want %v", session.ID, session.WaitingSince, since[session.ID])
			}
		}
		if err != nil || !slices.Equal(got, test.want) {
			t.Errorf("Sessions with %+v = %v, %v, want %v", listing, got, err, test.want)
		}
	}
}

// A page reads little beside its own sessions, wherever it begins and however
// many wait.
func TestLongestWaitingReads(t *testing.T) {
	t.Parallel()
	st := open(t)
	agent := st.agentOf("opencode").ID
	storetest.Exec(t, st.database, "insert into sessions (id, agent_id) select gen_random_uuid(), $1 from generate_series(1, 5000)", agent)
	storetest.Exec(t, st.database, "update session_status set asking = true")
	noon := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	storetest.Exec(t, st.database, `update session_status st set waiting_since = $1::timestamptz + n * interval '1 second'
		from (select session_id, row_number() over () as n from session_status) counted where counted.session_id = st.session_id`, noon)
	storetest.Exec(t, st.database, "vacuum analyze session_status")
	reads := indexReads(t, st.database, []string{"session_status"}, func(reader supervisor) {
		for _, before := range []time.Time{{}, noon.Add(4000 * time.Second)} {
			page, err := reader.Sessions(ctx, []uuid.UUID{agent}, store.Listing{Order: store.LongestWaitingFirst, BeforeAt: before, Limit: 20})
			if err != nil || len(page) != 20 {
				t.Fatal(len(page), err)
			}
		}
	})
	if reads > 100 {
		t.Errorf("two pages of 20 read %d index entries, want at most 100", reads)
	}
}

func TestEndSession(t *testing.T) {
	t.Parallel()
	st := open(t)
	session, turn := st.begin("opencode")
	st.sandbox(session, "one", store.SandboxAwake)
	if _, err := st.EndSession(ctx, session, ""); !errors.Is(err, store.ErrSessionBusy) {
		t.Errorf("EndSession with an unfinished turn: %v, want ErrSessionBusy", err)
	}
	if _, _, err := st.CancelTurn(ctx, turn.ID, store.Person{}, ""); err != nil {
		t.Fatal(err)
	}
	ended, err := st.EndSession(ctx, session, store.EndExpired)
	if err != nil || ended.EndedAt == nil || ended.EndReason != store.EndExpired || ended.Sandbox != "one" {
		t.Errorf("EndSession = %+v, %v, want the session ended as expired, with its sandbox", ended, err)
	}
	again, err := st.EndSession(ctx, session, "")
	if err != nil || !again.EndedAt.Equal(*ended.EndedAt) || again.EndReason != store.EndExpired {
		t.Errorf("second EndSession = %+v, %v, want the session unchanged", again, err)
	}
	if _, _, err := st.CreateTurn(ctx, uuid.New(), session, nil, store.Person{}, "", 0); !errors.Is(err, store.ErrSessionEnded) {
		t.Errorf("CreateTurn in an ended session: %v, want ErrSessionEnded", err)
	}
	if _, err := st.EndSession(ctx, uuid.New(), ""); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("EndSession of none: %v, want ErrNotFound", err)
	}
}

// The sessions that have ended and those that have not are listed apart,
// in either order, and an owner's alone.
func TestSessionsEndedOrNot(t *testing.T) {
	t.Parallel()
	st := open(t)
	agent := st.agentOf("opencode")
	ada := store.Person{Issuer: "https://idp.example.com", Subject: "ada"}
	begin := func(owner store.Person) uuid.UUID {
		t.Helper()
		session, turn, _, err := st.CreateSession(ctx, agent.ID, uuid.New(), nil, 0, nil, owner, "")
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.CancelTurn(ctx, turn.ID, store.Person{}, ""); err != nil {
			t.Fatal(err)
		}
		return session.ID
	}
	// Four sessions, the second and the fourth of which are Ada's: the first
	// two end.
	ids := []uuid.UUID{begin(store.Person{}), begin(ada), begin(store.Person{}), begin(ada)}
	for _, id := range ids[:2] {
		if _, err := st.EndSession(ctx, id, ""); err != nil {
			t.Fatal(err)
		}
	}
	yes, no := true, false
	for _, test := range []struct {
		name    string
		listing store.Listing
		want    []uuid.UUID
	}{
		{"all", store.Listing{}, []uuid.UUID{ids[3], ids[2], ids[1], ids[0]}},
		{"not ended", store.Listing{Ended: &no}, []uuid.UUID{ids[3], ids[2]}},
		{"ended", store.Listing{Ended: &yes}, []uuid.UUID{ids[1], ids[0]}},
		{"Ada's that have not ended", store.Listing{Ended: &no, Owner: ada}, []uuid.UUID{ids[3]}},
		{"Ada's that have ended", store.Listing{Ended: &yes, Owner: ada}, []uuid.UUID{ids[1]}},
		{"not ended before the newest", store.Listing{Ended: &no, Before: ids[3]}, []uuid.UUID{ids[2]}},
		{"ended before the newest of them", store.Listing{Ended: &yes, Before: ids[1]}, []uuid.UUID{ids[0]}},
		{"ended and idle", store.Listing{Ended: &yes, Statuses: []string{"idle"}}, nil},
	} {
		for _, order := range []store.Order{store.NewestFirst, store.LatestActiveFirst, store.MostTokensFirst} {
			listing := test.listing
			listing.Limit, listing.Order = 10, order
			if order == store.LatestActiveFirst && listing.Before != uuid.Nil {
				// By activity, a page follows a session's time and ID.
				before, err := st.Session(ctx, listing.Before)
				if err != nil {
					t.Fatal(err)
				}
				listing.BeforeAt = before.ActiveAt
			}
			listed, err := st.Sessions(ctx, []uuid.UUID{agent.ID}, listing)
			if err != nil {
				t.Fatalf("Sessions %s: %v", test.name, err)
			}
			var got []uuid.UUID
			for _, session := range listed {
				got = append(got, session.ID)
			}
			if !slices.Equal(got, test.want) {
				t.Errorf("Sessions %s, in order %d = %v, want %v", test.name, order, got, test.want)
			}
		}
	}
}

// A session that has ended is deleted with its turns, what was said in
// them and the files that its messages named. The sessions that its agent
// opened stay.
func TestDeleteSession(t *testing.T) {
	t.Parallel()
	st := open(t)
	agent := st.agentOf("opencode")
	file := uuid.New()
	if err := st.CreateFile(ctx, store.File{ID: file, AgentID: agent.ID, Name: "notes.txt", MediaType: "text/plain", Size: 5}); err != nil {
		t.Fatal(err)
	}
	session, turn, _, err := st.CreateSession(ctx, agent.ID, uuid.New(), []byte(`{"parts": []}`), 0, nil, store.Person{}, "", file)
	if err != nil {
		t.Fatal(err)
	}
	// Its agent opened a session, whose agent opened another.
	child, first, _, err := st.CreateSession(ctx, agent.ID, uuid.New(), nil, 0, &session, store.Person{}, "")
	if err != nil {
		t.Fatal(err)
	}
	grandchild, second, _, err := st.CreateSession(ctx, agent.ID, uuid.New(), nil, 0, &child, store.Person{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteSession(ctx, session.ID); !errors.Is(err, store.ErrSessionOpen) {
		t.Errorf("DeleteSession of a session that has not ended: %v, want ErrSessionOpen", err)
	}
	for _, queued := range []store.Turn{turn, first, second} {
		if _, _, err := st.CancelTurn(ctx, queued.ID, store.Person{}, ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.EndSession(ctx, session.ID, ""); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteSession(ctx, session.ID); err != nil {
		t.Fatal(err)
	}
	left, err := st.ClaimSessionCleanup(ctx, nil, 10, time.Hour)
	if err != nil || len(left) != 1 || left[0].FileID == nil || *left[0].FileID != file || left[0].SpaceID != agent.Space {
		t.Errorf("cleanup = %+v, %v, want the session's file", left, err)
	}
	if _, err := st.Session(ctx, session.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Session after its deletion: %v, want ErrNotFound", err)
	}
	if _, err := st.Turn(ctx, turn.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Turn of a deleted session: %v, want ErrNotFound", err)
	}
	if files, err := st.Files(ctx, []uuid.UUID{file}); err != nil || len(files) != 0 {
		t.Errorf("Files of a deleted session = %+v, %v, want none", files, err)
	}
	if count := rows(t, st.database, "select count(*) from turn_messages"); count[0] != "0" {
		t.Errorf("%s messages are left of the deleted session's turns", count[0])
	}
	// What its agent opened has neither it as a parent nor it as the first
	// of a chain.
	if kept, err := st.Session(ctx, child.ID); err != nil || kept.Parent != uuid.Nil || kept.Root != uuid.Nil {
		t.Errorf("the session that the deleted one's agent opened = %+v, %v, want it without a chain", kept, err)
	}
	if kept, err := st.Session(ctx, grandchild.ID); err != nil || kept.Parent != child.ID || kept.Root != uuid.Nil {
		t.Errorf("the session below it = %+v, %v, want its parent alone", kept, err)
	}
	if err := st.DeleteSession(ctx, session.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("DeleteSession of none: %v, want ErrNotFound", err)
	}
}

func TestLateSandboxCleanupRespectsAdoption(t *testing.T) {
	t.Parallel()
	st := open(t)
	id := st.session()
	queue := func(uid string) {
		t.Helper()
		if err := st.QueueLateSandbox(ctx, id, "", "actor", uid); err != nil {
			t.Fatal(err)
		}
	}
	queue("adopted")
	if ok, err := st.SetSandbox(ctx, id, "actor", "adopted"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if _, err := st.EndSession(ctx, id, ""); err != nil {
		t.Fatal(err)
	}
	queue("adopted")
	queue("late")
	batch, err := st.ClaimSessionCleanup(ctx, nil, 10, time.Hour)
	if err != nil || len(batch) != 1 || batch[0].SandboxUid == nil || *batch[0].SandboxUid != "late" {
		t.Fatal(batch, err)
	}
}

func TestSessionCleanupClaims(t *testing.T) {
	t.Parallel()
	st := open(t)
	id := st.session()
	st.sandbox(id, "kept", store.SandboxAwake)
	if _, err := st.EndSession(ctx, id, ""); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteSession(ctx, id); err != nil {
		t.Fatal(err)
	}
	if count, err := st.SandboxesOfSpace(ctx, store.DefaultSpace); err != nil || count != 1 {
		t.Fatalf("sandboxes before cleanup = %d, %v, want the pending sandbox", count, err)
	}
	supervisors := st.supervisors(2)
	var batches [2][]store.SessionCleanup
	atOnce(2, func(i int) {
		var err error
		batches[i], err = supervisors[i].ClaimSessionCleanup(ctx, nil, 1, time.Hour)
		if err != nil {
			t.Error(err)
		}
	})
	claimed := slices.Concat(batches[0], batches[1])
	if len(claimed) != 1 || claimed[0].Sandbox == nil || *claimed[0].Sandbox != "kept" {
		t.Fatalf("claimed = %+v, want one claim of the sandbox", claimed)
	}
	// The first claimant stopped. Its work comes due again, and even
	// a late acknowledgement can only remove that same work.
	storetest.Exec(t, st.database, "update session_cleanup set retry_at = now()")
	again, err := st.ClaimSessionCleanup(ctx, nil, 1, time.Hour)
	if err != nil || len(again) != 1 || again[0].ID != claimed[0].ID {
		t.Fatalf("claimed again = %+v, %v", again, err)
	}
	for _, s := range supervisors {
		if err := s.FinishSessionCleanup(ctx, []int64{claimed[0].ID}); err != nil {
			t.Fatal(err)
		}
	}
	if count, err := st.SandboxesOfSpace(ctx, store.DefaultSpace); err != nil || count != 0 {
		t.Errorf("sandboxes after cleanup = %d, %v, want none", count, err)
	}
}

// A message and the end of its session at the same time: either the session
// ends and the message is refused, or the message is accepted and the session
// stays.
func TestConcurrentEndSessionAndCreateTurn(t *testing.T) {
	t.Parallel()
	st := open(t)
	for range 10 {
		session := st.session()
		supervisors := st.supervisors(2)
		var ended, accepted error
		atOnce(2, func(i int) {
			if i == 0 {
				_, ended = supervisors[i].EndSession(ctx, session, "")
			} else {
				_, _, accepted = supervisors[i].CreateTurn(ctx, uuid.New(), session, nil, store.Person{}, "", 0)
			}
		})
		switch {
		case ended == nil && errors.Is(accepted, store.ErrSessionEnded):
		case errors.Is(ended, store.ErrSessionBusy) && accepted == nil:
		default:
			t.Fatalf("EndSession: %v, CreateTurn: %v, want exactly one to succeed", ended, accepted)
		}
	}
}

// A session's turns use its agent's MCP servers but those that the session
// turns off, and the servers of the space that it turns on. In the rest it
// follows the agent.
func TestSessionMcpServers(t *testing.T) {
	t.Parallel()
	st := open(t)
	server := func(name string, space uuid.UUID) store.McpServer {
		t.Helper()
		made, err := st.CreateMcpServer(ctx, store.McpServer{Space: space, Name: name, Transport: store.TransportStdio, Command: name})
		if err != nil {
			t.Fatal(err)
		}
		return made
	}
	a, b, c := server("a", uuid.Nil), server("b", uuid.Nil), server("c", uuid.Nil)
	other, err := st.CreateSpace(ctx, "other", "other")
	if err != nil {
		t.Fatal(err)
	}
	elsewhere := server("elsewhere", other.ID)
	agent := st.agentOf("codex")
	uses := func(servers ...store.McpServer) {
		t.Helper()
		agent.McpServers = nil
		for _, server := range servers {
			agent.McpServers = append(agent.McpServers, server.ID)
		}
		replaced, err := st.ReplaceAgent(ctx, agent)
		if err != nil {
			t.Fatal(err)
		}
		agent = replaced
	}
	uses(a, b)
	session := st.sessionOf(agent.ID)
	on := func(want ...string) {
		t.Helper()
		servers, err := st.SessionMcpServers(ctx, []uuid.UUID{session})
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, server := range servers[session] {
			names = append(names, server.Name)
		}
		if !slices.Equal(names, want) {
			t.Errorf("the session's servers = %v, want %v", names, want)
		}
	}
	set := func(server store.McpServer, enabled bool) {
		t.Helper()
		if err := st.SetSessionMcpServer(ctx, session, server.ID, enabled); err != nil {
			t.Fatal(err)
		}
	}
	on("a", "b")
	set(c, true)
	set(a, false)
	on("b", "c")
	// The agent's change reaches the session, but not where the session
	// chose.
	uses(a)
	on("c")
	// A server that the session turns as its agent has it follows the agent
	// again.
	set(a, true)
	uses()
	on("c")
	if err := st.SetSessionMcpServer(ctx, session, elsewhere.ID, true); !errors.Is(err, store.ErrNoMcpServer) {
		t.Errorf("SetSessionMcpServer of another space's server: %v, want ErrNoMcpServer", err)
	}
	if err := st.SetSessionMcpServer(ctx, uuid.New(), c.ID, true); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("SetSessionMcpServer of no session: %v, want ErrNotFound", err)
	}
	if err := st.ResetSessionMcpServers(ctx, session); err != nil {
		t.Fatal(err)
	}
	on()
	// A deleted server is off.
	set(c, true)
	if err := st.DeleteMcpServer(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	on()
	// A session that has ended has none, and changes none.
	set(b, true)
	on("b")
	if _, err := st.EndSession(ctx, session, ""); err != nil {
		t.Fatal(err)
	}
	on()
	if err := st.SetSessionMcpServer(ctx, session, b.ID, false); !errors.Is(err, store.ErrSessionEnded) {
		t.Errorf("SetSessionMcpServer of an ended session: %v, want ErrSessionEnded", err)
	}
	if err := st.ResetSessionMcpServers(ctx, session); !errors.Is(err, store.ErrSessionEnded) {
		t.Errorf("ResetSessionMcpServers of an ended session: %v, want ErrSessionEnded", err)
	}
}

func TestSandboxes(t *testing.T) {
	t.Parallel()
	st := open(t)
	session := st.session()
	// SetSandbox changes the sandbox only from what the caller read.
	if set, err := st.SetSandbox(ctx, session, "one", "uid-1"); err != nil || !set {
		t.Fatalf("SetSandbox = %t, %v", set, err)
	}
	if set, err := st.SetSandbox(ctx, session, "two", "uid-2"); err != nil || set {
		t.Errorf("SetSandbox from a sandbox that the session does not have = %t, %v, want no change", set, err)
	}
	if kept, err := st.Session(ctx, session); err != nil || kept.Sandbox != "one" || kept.SandboxState != store.SandboxAsleep {
		t.Errorf("Session = %+v, %v, want the sandbox one, asleep", kept, err)
	}
	if err := st.SetSandboxState(ctx, session, "uid-1", 1, store.SandboxAwake); err != nil {
		t.Fatal(err)
	}
	// The state of a sandbox that the session no longer has is not recorded.
	if err := st.LoseSandbox(ctx, session, "uid-2"); err != nil {
		t.Fatal(err)
	}
	if kept, err := st.Session(ctx, session); err != nil || kept.SandboxState != store.SandboxAwake {
		t.Errorf("Session = %+v, %v, want the sandbox awake", kept, err)
	}

	asleep := st.session()
	st.sandbox(asleep, "asleep", store.SandboxAsleep)
	over := st.session()
	st.sandbox(over, "over", store.SandboxAwake)
	if _, err := st.EndSession(ctx, over, ""); err != nil {
		t.Fatal(err)
	}
	st.session() // without a sandbox
	with, err := st.SessionsWithSandbox(ctx)
	if err != nil || len(with) != 3 {
		t.Errorf("SessionsWithSandbox = %+v, %v, want the three with a sandbox, the ended one too", with, err)
	}
	for name, id := range map[string]uuid.UUID{"one": session, "asleep": asleep, "over": over} {
		want, err := st.Session(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		got := with[name].Session(name)
		if got.ID != id || !got.ActiveAt.Equal(want.ActiveAt) ||
			(got.EndedAt == nil) != (want.EndedAt == nil) ||
			got.Sandbox != want.Sandbox || got.SandboxUID != want.SandboxUID ||
			got.SandboxState != want.SandboxState || got.SandboxVersion != want.SandboxVersion {
			t.Errorf("sandbox %q = %+v, want fields from %+v", name, got, want)
		}
	}
	counts, err := st.SandboxCounts(ctx)
	if err != nil || counts[store.SandboxAwake] != 1 || counts[store.SandboxAsleep] != 1 || len(counts) != 2 {
		t.Errorf("SandboxCounts = %v, %v, want one awake and one asleep, without the ended session's", counts, err)
	}

	if set, err := st.ClearSandbox(ctx, session, "one", "uid-1"); err != nil || !set {
		t.Fatalf("SetSandbox to none = %t, %v", set, err)
	}
	if kept, err := st.Session(ctx, session); err != nil || kept.Sandbox != "" || kept.SandboxState != "" {
		t.Errorf("Session = %+v, %v, want no sandbox", kept, err)
	}
}

func TestSandboxObservationOrder(t *testing.T) {
	t.Parallel()
	st := open(t)
	id := st.session()
	st.sandbox(id, "same", store.SandboxAwake)
	before, err := st.Session(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	save := func(uid string, version int64, state string) {
		t.Helper()
		if err := st.SetSandboxState(ctx, id, uid, version, state); err != nil {
			t.Fatal(err)
		}
	}
	check := func(version int64, state string) {
		t.Helper()
		got, err := st.Session(ctx, id)
		if err != nil || got.SandboxVersion != version || got.SandboxState != state {
			t.Fatalf("state %q at version %d: %+v, %v", state, version, got, err)
		}
	}
	uid := before.SandboxUID
	save(uid, 5, store.SandboxAwake)
	save(uid, 3, store.SandboxAsleep)
	save(uid, 5, store.SandboxAsleep)
	check(5, store.SandboxAwake)
	if err := st.LoseSandbox(ctx, id, uid); err != nil {
		t.Fatal(err)
	}
	save(uid, 7, store.SandboxAwake)
	check(5, store.SandboxLost)
	if ok, err := st.ClearSandbox(ctx, id, "same", uid); err != nil || !ok {
		t.Fatalf("clear: %t %v", ok, err)
	}
	if ok, err := st.SetSandbox(ctx, id, "same", "new"); err != nil || !ok {
		t.Fatalf("replace: %t %v", ok, err)
	}
	save("new", 1, store.SandboxAwake)
	save(uid, 9, store.SandboxAsleep)
	if err := st.LoseSandbox(ctx, id, uid); err != nil {
		t.Fatal(err)
	}
	check(1, store.SandboxAwake)
}

func TestSandboxSleepReservation(t *testing.T) {
	t.Parallel()
	st := open(t)
	other := st.another()
	id := st.session()
	st.sandbox(id, "same", store.SandboxAwake)
	session, err := st.Session(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	uid := session.SandboxUID
	begin := func(lease time.Duration) time.Time {
		t.Helper()
		until, err := st.BeginSandboxSleep(ctx, id, uid, lease)
		if err != nil || until.IsZero() {
			t.Fatalf("sleep: %s, %v", until, err)
		}
		return until
	}
	use := func(want bool) {
		t.Helper()
		if held, err := other.UseSandbox(ctx, id, uid, time.Hour); err != nil || held != want {
			t.Fatalf("workspace use: %t, %v, want %t", held, err, want)
		}
	}
	first := begin(time.Minute)
	use(false)
	if until, err := other.BeginSandboxSleep(ctx, id, uid, time.Minute); err != nil || !until.IsZero() {
		t.Fatalf("overlapping sleep: %s %v", until, err)
	}
	// The first supervisor disappears, then its delayed cleanup arrives.
	storetest.Exec(t, st.database, "update sessions set sandbox_sleep_lease_until = now() - interval '1 second' where id = $1", id)
	next := begin(time.Hour)
	if _, err := st.EndSandboxSleep(ctx, id, uid, first); err != nil {
		t.Fatal(err)
	}
	use(false)
	if _, err := st.EndSandboxSleep(ctx, id, uid, next); err != nil {
		t.Fatal(err)
	}
	use(true)
	if until, err := st.BeginSandboxSleep(ctx, id, uid, time.Minute); err != nil || !until.IsZero() {
		t.Fatalf("sleep during use: %s %v", until, err)
	}
	if ok, err := st.ClearSandbox(ctx, id, "same", uid); err != nil || !ok {
		t.Fatalf("clear: %t %v", ok, err)
	}
	st.sandbox(id, "same", store.SandboxAwake)
	use(false)
	if _, held, err := other.SandboxOrigin(ctx, id); err != nil || held {
		t.Fatalf("workspace hold followed a replacement: %t, %v", held, err)
	}
}

func TestIdleSandboxes(t *testing.T) {
	t.Parallel()
	st := open(t)
	// A turn that waits for a person, with another queued behind it, and one
	// that waits but is asked to stop.
	waits := st.session()
	st.sandbox(waits, "waits", store.SandboxAwake)
	waiting := st.running(waits)
	st.request(waiting.ID, st.writer, "approval.requested", `{"id":"1"}`)
	st.queue(waits)
	stopping := st.session()
	st.sandbox(stopping, "stopping", store.SandboxAwake)
	stopped := st.running(stopping)
	st.request(stopped.ID, st.writer, "approval.requested", `{"id":"1"}`)
	if _, _, err := st.CancelTurn(ctx, stopped.ID, store.Person{}, ""); err != nil {
		t.Fatal(err)
	}
	// Two sessions whose turns ended, one long ago.
	old := st.session()
	st.sandbox(old, "old", store.SandboxAwake)
	last := st.running(old)
	st.end(last.ID, store.Outcome{StopReason: "end_turn"})
	storetest.Age(t, st.database, time.Hour, last.ID)
	recent := st.session()
	st.sandbox(recent, "recent", store.SandboxAwake)
	// A session whose turn runs, and one whose sandbox sleeps.
	busy := st.session()
	st.sandbox(busy, "busy", store.SandboxAwake)
	st.running(busy)
	// A session whose next turn has yet to leave the queue.
	between := st.session()
	st.sandbox(between, "between", store.SandboxAwake)
	st.end(st.running(between).ID, store.Outcome{StopReason: "end_turn"})
	st.queue(between)
	asleep := st.session()
	st.sandbox(asleep, "asleep", store.SandboxAsleep)

	storetest.Age(t, st.database, time.Minute, waiting.ID)
	idle, err := st.IdleSandboxes(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(idle) != 3 || idle[0].SessionID != old || idle[0].Sandbox != "old" || idle[0].Idle < time.Hour ||
		idle[1].SessionID != waits || idle[1].Idle < time.Minute || idle[2].SessionID != recent || idle[2].Idle < 0 {
		t.Errorf("IdleSandboxes = %+v, want the one whose turn ended long ago, the one that waits, and the recent one", idle)
	}
	if one, err := st.IdleSandboxes(ctx, 1); err != nil || len(one) != 1 || one[0].SessionID != old {
		t.Errorf("IdleSandboxes up to 1 = %+v, %v, want the longest idle", one, err)
	}
}

// A sandbox that something other than a turn uses is not idle until its use
// ends, and is idle from then on. The gateway is told of the use.
func TestASandboxInUseIsNotIdle(t *testing.T) {
	t.Parallel()
	st := open(t)
	used := st.session()
	st.sandbox(used, "used", store.SandboxAwake)
	last := st.running(used)
	st.end(last.ID, store.Outcome{StopReason: "end_turn"})
	storetest.Age(t, st.database, time.Hour, last.ID)
	attached, err := st.Session(ctx, used)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := st.UseSandbox(ctx, used, attached.SandboxUID, 300*time.Millisecond); err != nil || !ok {
		t.Fatalf("use: %t, %v", ok, err)
	}
	// The use of another sandbox of the session, which it no longer has,
	// changes nothing.
	if ok, err := st.UseSandbox(ctx, used, "earlier", time.Hour); err != nil || ok {
		t.Fatalf("stale use: %t, %v", ok, err)
	}
	if idle, err := st.IdleSandboxes(ctx, 10); err != nil || len(idle) != 0 {
		t.Errorf("IdleSandboxes while the sandbox is used = %+v, %v, want none", idle, err)
	}
	if _, held, err := st.SandboxOrigin(ctx, used); err != nil || !held {
		t.Errorf("SandboxOrigin while the sandbox is used: held %t, %v, want held", held, err)
	}
	time.Sleep(300 * time.Millisecond)
	if _, held, err := st.SandboxOrigin(ctx, used); err != nil || held {
		t.Errorf("SandboxOrigin once the use has ended: held %t, %v, want not held", held, err)
	}
	idle, err := st.IdleSandboxes(ctx, 10)
	if err != nil || len(idle) != 1 || idle[0].SessionID != used || idle[0].Idle >= time.Minute {
		t.Errorf("IdleSandboxes once the use has ended = %+v, %v, want the sandbox, idle since then", idle, err)
	}
}
