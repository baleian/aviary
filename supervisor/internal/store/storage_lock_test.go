package store_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/turnrecord"
)

// Hold the sender's account until one Supervisor is waiting for it and
// the other is waiting behind the first. Once released, both transactions
// must commit. Waiting for the actual locks avoids relying on timing.
func (s supervisor) storageRace(first, second func(context.Context) error) {
	t := s.t
	t.Helper()
	tx := s.hold("select * from storage_accounts for update")
	live, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	pid, one := blockedBy(t, tx, tx.Conn().PgConn().PID(), func() error { return first(live) })
	_, two := blockedBy(t, tx, pid, func() error { return second(live) })
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if a, b := <-one, <-two; a != nil || b != nil {
		t.Fatalf("first: %v, second: %v", a, b)
	}
}

// Recompute the retained charge independently of the per-turn counters.
// These cases have one sender, no files, and no failures.
func (s supervisor) checkStorage(turns int) {
	s.t.Helper()
	got := rows(s.t, s.database, `select count(*), (select records from storage_accounts) = (
		count(*) * 4096
		+ coalesce((select sum(octet_length(message::text)) from turn_messages), 0)
		+ coalesce((select sum(octet_length(item::text)) from turn_items), 0)
		+ coalesce((select sum(octet_length(body)) from turn_segments), 0)
		+ coalesce((select sum(aviary_receipt_size(r)) from turn_requests r), 0)
	) and (select records from storage_accounts) = (select sum(bytes + receipts) from turn_storage)
	from turns`)
	if len(got) != 1 || got[0] != fmt.Sprintf("%d true", turns) {
		s.t.Fatalf("turns and matching storage = %v, want %d true", got, turns)
	}
}

func TestStorageRequestAndAdmission(t *testing.T) {
	for _, op := range []string{"answer", "open", "close"} {
		t.Run(op, func(t *testing.T) {
			t.Parallel()
			st := open(t)
			other := st.another()
			limits := store.StorageLimits{ActionsPerMinute: 4, BytesPerMinute: 1 << 20}
			st.Store = st.WithStorageLimits(limits)
			other.Store = other.WithStorageLimits(limits)
			person := store.Person{Issuer: "issuer", Subject: "ada"}
			session, turn, _, err := st.CreateSession(ctx, st.agentOf("opencode").ID, uuid.New(), nil, 500, nil, person, "")
			if err != nil {
				t.Fatal(err)
			}
			st.dispatch()
			st.authorize(turn.ID)
			const question = `{"id":"1","options":[{"id":"once"}]}`
			if op != "open" {
				st.request(turn.ID, st.writer, turnrecord.ApprovalRequested, question)
			}
			saved := st.record(turn.ID)
			change := func(live context.Context) error {
				if op == "answer" {
					accepted, _, err := st.AnswerTurnRequest(live, turn.ID, "1", choice("once"))
					if err == nil && accepted != "1" {
						return fmt.Errorf("answered %s", accepted)
					}
					return err
				}
				record, err := turnrecord.Restore(saved.Items, saved.Requests)
				if err != nil {
					return err
				}
				kind, data := turnrecord.ApprovalRequested, question
				if op == "close" {
					kind, data = turnrecord.ApprovalResolved, `{"id":"1","outcome":"cancelled"}`
				}
				delta, err := record.Add(kind, data)
				if err != nil {
					return err
				}
				items, err := record.ChangedItems()
				if err != nil {
					return err
				}
				seq := saved.Checkpoint.RecordedSeq + 1
				_, _, err = st.SaveTurnRequest(live, st.writer, saved.Checkpoint, progress(seq, seq, items), *delta.Request)
				return err
			}
			next := uuid.New()
			st.storageRace(change, func(live context.Context) error {
				_, _, err := other.CreateTurn(live, next, session.ID, json.RawMessage(`{"text":"next"}`), person, "", 500)
				return err
			})
			if x := st.turn(next); x.Seq != 2 || x.State != store.TurnQueued {
				t.Fatal(x)
			}
			if waiting := st.turn(turn.ID).WaitingSince != nil; waiting != (op == "open") {
				t.Fatalf("waiting = %v", waiting)
			}
			if op == "answer" {
				const usage = "select actions, written, records from storage_accounts"
				before := rows(t, st.database, usage)
				if accepted, wait, err := other.AnswerTurnRequest(ctx, turn.ID, "1", choice("once")); err != nil || accepted != "1" || wait != 0 {
					t.Fatalf("answer retry = %q %v %v", accepted, wait, err)
				}
				if after := rows(t, st.database, usage); !slices.Equal(before, after) {
					t.Fatalf("retry changed the charge from %v to %v", before, after)
				}
			}
			st.checkStorage(2)
		})
	}
}

func TestStorageDeleteAndChildWrite(t *testing.T) {
	for _, relation := range []string{"parent", "fork"} {
		for _, op := range []string{"admit", "finish"} {
			t.Run(relation+"/"+op, func(t *testing.T) {
				t.Parallel()
				st := open(t)
				other := st.another()
				owner := store.Person{Issuer: "issuer", Subject: "ada"}
				agent := st.agentOf("opencode")
				source, head, _, err := st.CreateSession(ctx, agent.ID, uuid.New(), nil, 500, nil, owner, "")
				if err != nil {
					t.Fatal(err)
				}
				if _, _, err := st.CancelTurn(ctx, head.ID, owner, ""); err != nil {
					t.Fatal(err)
				}
				var child store.Session
				if relation == "fork" {
					child, err = st.ForkSession(ctx, source.ID, store.Fork{ID: uuid.New(), Seq: 1, Owner: owner, Sandbox: "child", SandboxUID: uuid.NewString()})
					if err != nil || child.ForkedFrom != source.ID {
						t.Fatal(child, err)
					}
				} else {
					var turn store.Turn
					child, turn, _, err = st.CreateSession(ctx, agent.ID, uuid.New(), nil, 500, &source, owner, "")
					if err != nil || child.Parent != source.ID || child.Root != source.ID {
						t.Fatal(child, err)
					}
					if _, _, err := st.CancelTurn(ctx, turn.ID, owner, ""); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := st.EndSession(ctx, source.ID, ""); err != nil {
					t.Fatal(err)
				}
				next := uuid.New()
				write := func(live context.Context) error {
					_, _, err := other.CreateTurn(live, next, child.ID, nil, owner, "", 500)
					return err
				}
				if op == "finish" {
					if err := write(ctx); err != nil {
						t.Fatal(err)
					}
					other.dispatch()
					other.authorize(next)
					cp := other.record(next).Checkpoint
					final := progress(1, 1, []turnrecord.Change{textChange(0, "", "done")})
					write = func(live context.Context) error {
						_, err := other.FinishTurnRecord(live, other.writer, cp, &final, store.Outcome{StopReason: "end_turn"})
						return err
					}
				}
				st.storageRace(func(live context.Context) error { return st.DeleteSession(live, source.ID) }, write)
				remaining, err := other.Session(ctx, child.ID)
				if err != nil || remaining.Parent != uuid.Nil || remaining.Root != uuid.Nil || remaining.ForkedFrom != uuid.Nil || remaining.EndedAt != nil {
					t.Fatal(remaining, err)
				}
				want := store.TurnQueued
				if op == "finish" {
					want = store.TurnCompleted
					items, err := other.TurnItems(ctx, next)
					if err != nil || len(items) != 1 || string(items[0]) != `{"type":"message","text":"done"}` {
						t.Fatalf("final items = %s, %v", items, err)
					}
				}
				if got := st.turn(next); got.SessionID != child.ID || got.Seq != 2 || got.State != want {
					t.Fatal(got)
				}
				st.checkStorage(2)
			})
		}
	}
}
