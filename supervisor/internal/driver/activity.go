package driver

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
)

// Use one renewable lease and one stream for all work in a session.
// The prompt's follower can return as soon as its own record is complete.
func (d *Driver) receivers(ctx context.Context) {
	tick := time.NewTicker(d.config.Sweep)
	defer tick.Stop()
	for {
		ids, err := d.store.Receiving(ctx)
		if err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "read active sessions", "error", err)
		}
		for _, id := range ids {
			d.followWith(ctx, id, d.receiveActivity)
		}
	wait:
		for {
			select {
			case <-ctx.Done():
				return
			case id := <-d.receive:
				d.followWith(ctx, id, d.receiveActivity)
				// One that already follows looks for the harness of the turn.
				d.tell(id, func(f *follower) chan struct{} { return f.answers })
			case <-tick.C:
				break wait
			}
		}
	}
}

func (d *Driver) receiveActivity(ctx context.Context, f *follower) {
	id := f.turnID
	r, err := d.store.Receiver(ctx, id)
	if err != nil || d.checkLease(ctx, f) != nil {
		return
	}
	r, err = d.store.ClaimReceiver(ctx, r)
	if err != nil {
		return
	}
	for attempt := 1; ctx.Err() == nil; attempt++ {
		cause := d.receiveOnce(ctx, f, &r)
		if ctx.Err() != nil || cause == nil {
			return
		}
		// The store tells below what an earlier signal was for.
		select {
		case <-f.answers:
		default:
		}
		until := time.Now().Add(d.patience(cause))
		if r.RecoverBy == nil {
			attempt = 1
		} else {
			until = sooner(until, *r.RecoverBy)
		}
		err = d.store.InterruptReceiver(ctx, r, until)
		if err == nil && due(time.Now(), until) {
			if err = d.store.LoseReceiver(ctx, r); err == nil {
				slog.WarnContext(ctx, "gave up session events", "session", id, "error", cause)
				return
			}
		}
		if err == nil && attempt == 2 {
			// Many are over at once, as when a turn begins on another harness.
			slog.WarnContext(ctx, "interrupted session events", "session", id, "until", until, "error", cause)
		}
		switch {
		case err == nil:
			select {
			case <-ctx.Done():
				return
			case <-f.answers:
			case <-time.After(min(time.Until(until), time.Duration(attempt)*time.Second, d.config.Sweep)):
			}
		case !errors.Is(err, store.ErrChanged):
			slog.WarnContext(ctx, "recover session events", "session", id, "error", err)
			return
		}
		last, changed := r, err != nil
		r, err = d.store.Receiver(ctx, id)
		if err != nil || r.Control != last.Control {
			return
		}
		switch {
		case r.Harness != last.Harness:
			// A turn has started on another harness, which is followed now.
			attempt = 0
		case changed:
			return // Nothing is left to recover.
		}
	}
}

var (
	errRecoveryExpired = errors.New("session work was not recovered in time")
	errSandboxGone     = errors.New("the session's sandbox is gone")
)

// patience returns for how long to try again. What is gone does not come
// back. A runner that contradicts what is saved can be ahead of it, if the
// next turn began on another harness and its start is about to be saved.
func (d *Driver) patience(cause error) time.Duration {
	var refusal *sandbox.ControlError
	switch {
	case errors.Is(cause, errSandboxGone), errors.Is(cause, errActorChanged), errors.Is(cause, store.ErrActivityLimit),
		errors.Is(cause, sandbox.ErrInvalidEvent), errors.Is(cause, sandbox.ErrEventTooLarge):
		return 0
	case errors.Is(cause, store.ErrChanged), errors.As(cause, &refusal):
		return d.config.CancelGrace
	}
	return d.config.Recovery
}

func (d *Driver) sessionRunner(ctx context.Context, f *follower, r *store.Receiver) (*sandbox.Runner, error) {
	setup, done := context.WithTimeout(ctx, storeTimeout)
	defer done()
	session, err := d.store.Session(setup, r.Session)
	if err != nil || session.EndedAt != nil {
		return nil, err
	}
	if err = d.checkLease(setup, f); err != nil {
		return nil, err
	}
	seen, err := d.lookupActor(setup, session.Sandbox, session.SandboxUID)
	if errors.Is(err, sandbox.ErrNotFound) || err == nil && seen.State == sandbox.Lost {
		return nil, errSandboxGone
	}
	if err != nil {
		return nil, err
	}
	if seen.State != sandbox.Running && seen.State != sandbox.Crashed && !r.Busy && !r.CatchingUp {
		// An evacuation can close the stream before its sleep is recorded.
		// Nothing is left to recover, and a model wait has its own deadline.
		if r.RecoverBy != nil {
			if err = d.store.Recovered(setup, *r); err != nil {
				return nil, err
			}
			r.RecoverBy = nil
		}
		if !r.AwaitingModel {
			return nil, nil
		}
	}
	if r.RecoverBy != nil && due(time.Now(), *r.RecoverBy) {
		return nil, errRecoveryExpired
	}
	if seen.State == sandbox.Crashed {
		// What ran there cannot come back, and ends without waiting for the
		// next look at all sandboxes.
		d.recover(setup, session, seen)
		return nil, sandbox.ErrOperating
	}
	held, stop := context.WithTimeout(ctx, d.waking())
	defer stop()
	if seen.State != sandbox.Running {
		var free func()
		if held, free, err = d.usePlace(held, session.Owner, r.Session, "", true); err != nil {
			return nil, err
		}
		defer free()
	}
	_, err = d.awaken(held, session.ID, seen)
	if errors.Is(err, sandbox.ErrNoWorker) {
		d.makeRoom(held)
	}
	if err != nil {
		return nil, err
	}
	return d.sandboxes.Runner(session.Sandbox), nil
}

func (d *Driver) receiveOnce(ctx context.Context, f *follower, r *store.Receiver) error {
	if r.Retirable {
		if retired, err := d.store.RetireReceiver(ctx, *r); err != nil || retired {
			return err
		}
	}
	runner, err := d.sessionRunner(ctx, f, r)
	if err != nil || runner == nil {
		return err
	}
	w := sandbox.SessionWriter{SessionID: r.Session, StreamID: r.ID, ControlSeq: r.Control}
	opened := make(chan struct{})
	stream := readStream(ctx, func(ctx context.Context, send func(sandbox.Event) error) error {
		return runner.SessionEvents(ctx, w, r.Through, func() { close(opened) }, send)
	})
	defer stream.close()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-opened:
	case err := <-stream.done:
		stream.cancel()
		stream.cancel = nil
		if err == nil {
			return sandbox.ErrControlUnavailable
		}
		return err
	}
	if r.Through > 0 {
		if err = runner.ConfirmSession(ctx, w, r.Through); err != nil {
			return err
		}
	}
	// A previous writer can have stopped before it told of its last events.
	saved := make(chan struct{}, 1)
	poke(saved)
	defer close(saved)
	go d.announceOutput(ctx, r.Session, saved)
	attached := time.Now()
	check := time.NewTicker(d.config.Sweep)
	defer check.Stop()
	poke(f.answers)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-check.C:
			poke(f.answers)
		case <-f.answers:
			current, err := d.store.Receiver(ctx, r.Session)
			if errors.Is(err, store.ErrNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			if current.Control != r.Control || current.ID != r.ID {
				return store.ErrChanged
			}
			*r = current
			if current.Retirable {
				if retired, err := d.store.RetireReceiver(ctx, current); err != nil || retired {
					return err
				}
			}
			if r.RecoverBy != nil && r.CatchingUp && !time.Now().Before(*r.RecoverBy) {
				return d.store.LoseReceiver(ctx, *r)
			}
			if r.RecoverBy != nil && !r.CatchingUp && time.Since(attached) >= min(d.config.CancelGrace/2, time.Second) {
				if err = d.store.Recovered(ctx, *r); err != nil {
					return err
				}
				r.RecoverBy = nil
			}
			if r.Busy {
				if err = d.deliverActivity(ctx, runner, w, *r); err != nil {
					return err
				}
			}
		case event, ok := <-stream.events:
			if !ok {
				if err := stream.close(); err != nil {
					return err
				}
				return sandbox.ErrControlUnavailable
			}
			batch := activityBatch(ctx, &stream, event)
			write, done := context.WithTimeout(ctx, storeTimeout)
			next, err := d.store.SaveActivity(write, *r, batch)
			done()
			if err != nil {
				return err
			}
			*r = next
			poke(saved)
			d.tellTitles(ctx, r.Session, batch)
			if err = runner.ConfirmSession(ctx, w, r.Through); err != nil {
				return err
			}
		}
	}
}

// outputPace is how often clients are told of more output at most.
const outputPace = 250 * time.Millisecond

// announceOutput tells of the events saved so far each time that saved
// signals, until it is closed. The log can be slow without holding up the
// receiver.
func (d *Driver) announceOutput(ctx context.Context, session uuid.UUID, saved <-chan struct{}) {
	for range saved {
		tell, done := context.WithTimeout(context.WithoutCancel(ctx), storeTimeout)
		if err := d.events.AnnounceOutput(tell, session); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "announce output", "session", session, "error", err)
		}
		done()
		time.Sleep(outputPace)
	}
}

// tellTitles tells of the titles among the events, which the harness gave the
// conversation outside of a turn.
func (d *Driver) tellTitles(ctx context.Context, session uuid.UUID, saved []store.ActivityEvent) {
	for _, event := range saved {
		if event.Name != "session.update" {
			continue
		}
		var body struct{ Data json.RawMessage }
		_ = json.Unmarshal(event.Body, &body)
		tell, done := context.WithTimeout(ctx, storeTimeout)
		if err := d.tellTitle(tell, session, body.Data); err != nil {
			slog.WarnContext(ctx, "publish session observation", "session", session, "error", err)
		}
		done()
	}
}

// Coalesce bursts without making a single large event wait for a batch.
func activityBatch(ctx context.Context, s *stream, e sandbox.Event) []store.ActivityEvent {
	var batch []store.ActivityEvent
	timer := time.NewTimer(10 * time.Millisecond)
	defer timer.Stop()
	size := 0
	for {
		batch = append(batch, store.ActivityEvent{Seq: int64(e.Seq), Name: e.Name, Body: e.Data})
		size += eventSize(e)
		s.release(e)
		if size >= checkpointBytes || len(batch) >= checkpointEvents {
			return batch
		}
		select {
		case <-ctx.Done():
			return batch
		case <-timer.C:
			return batch
		case next, ok := <-s.events:
			if !ok {
				return batch
			}
			e = next
		}
	}
}

func (d *Driver) deliverActivity(ctx context.Context, runner *sandbox.Runner, w sandbox.SessionWriter, r store.Receiver) error {
	commands, err := d.store.ActivityCommands(ctx, r)
	if err != nil {
		return err
	}
	for _, cmd := range commands {
		send, done := context.WithDeadline(ctx, cmd.Until)
		if cmd.Option == "" {
			err = runner.StopWork(send, w, cmd.Seq, cmd.Until)
		} else {
			err = runner.AnswerSessionApproval(send, w, cmd.Seq, cmd.Option)
		}
		done()
		// Even a lost acknowledgement may be followed by the confirming event.
		var rejection *sandbox.ControlError
		if errors.As(err, &rejection) && rejection.Reason == sandbox.StaleControl {
			return store.ErrChanged
		}
		if err != nil && !errors.As(err, &rejection) {
			break
		}
	}
	return nil
}

func (d *Driver) CancelWork(ctx context.Context, id store.ActivityID, by store.Person, operator bool) error {
	if err := d.store.CancelWork(ctx, id, by, operator, d.config.CancelGrace); err != nil {
		return err
	}
	d.notifyActivity(ctx, id.Session)
	return nil
}

func (d *Driver) AnswerActivity(ctx context.Context, id store.ActivityID, by store.Person, option string) error {
	if err := d.store.AnswerActivity(ctx, id, by, option, d.config.CancelGrace); err != nil {
		return err
	}
	d.notifyActivity(ctx, id.Session)
	return nil
}

func (d *Driver) notifyActivity(ctx context.Context, session uuid.UUID) {
	d.tell(session, func(f *follower) chan struct{} { return f.answers })
	if err := d.events.AnnounceAnswer(ctx, session); err != nil {
		slog.WarnContext(ctx, "notify session writer", "error", err)
	}
}
