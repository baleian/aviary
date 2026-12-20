package api

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/turnrecord"
)

// until waits for database state only. Missing notifications cost
// at most one poll, even if the turn stream is unavailable.
func (h a2aHandler) until(ctx context.Context, turn store.Turn, asks bool) (store.Turn, error) {
	changed, unwatch := h.watching.watchTurns(turn.SessionID)
	defer unwatch()
	poll := time.NewTicker(keepalive)
	defer poll.Stop()
	for {
		release, err := h.observe(ctx, turn.ID, true)
		if err != nil {
			return turn, err
		}
		current, err := h.store.Turn(ctx, turn.ID)
		release()
		if err != nil || current.EndedAt != nil || current.Quarantined ||
			asks && canAnswer(current) && current.WaitingSince != nil {
			return current, err
		}
		select {
		case <-ctx.Done():
			return current, ctx.Err()
		case <-h.closing:
			return current, nil
		case <-changed:
		case <-poll.C:
		}
	}
}

type taskStream struct {
	a2aHandler
	*turnView
	task           *a2a.Task
	said, activity bool
	yield          func(a2a.Event, error) bool
}

func (h a2aHandler) stream(ctx context.Context, turn store.Turn, history *int, again *a2a.TaskStatus, yield func(a2a.Event, error) bool) {
	changed, unwatch := h.watching.watchTurns(turn.SessionID)
	defer unwatch()
	s := taskStream{a2aHandler: h, activity: tellsActivity(ctx), yield: yield}
	if !s.begin(ctx, turn, history, again) {
		return
	}
	ctx, cancel := h.untilStopping(ctx)
	defer cancel()
	if err := s.follow(ctx, changed, keepalive); err != nil && ctx.Err() == nil && !errors.Is(err, errClientGone) {
		yield(nil, err)
	}
}

func (s *taskStream) begin(ctx context.Context, turn store.Turn, history *int, again *a2a.TaskStatus) bool {
	if response, _ := ctx.Value(taskResponseKey{}).(*taskResponse); response != nil {
		response.initial.Lock()
		defer response.initial.Unlock()
		if response.closed {
			return false
		}
		response.streaming = true
	}
	task, view, err := s.snapshot(ctx, turn, history)
	if err != nil {
		s.yield(nil, err)
		return false
	}
	retryStatus(task, again)
	// The live suffix needs the record's indexes and last message
	// boundary, not the history, artifact or activity just sent.
	view.items = nil
	if view.record != nil {
		view.record.MarkSaved()
		view.record.ReleaseSavedText()
	} else if view.turn.State == store.TurnQueued {
		view.record = turnrecord.New()
	}
	if !s.yield(task, nil) || again != nil || view.turn.EndedAt != nil || task.Status.State == a2a.TaskStateInputRequired {
		return false
	}
	s.turnView = view
	s.task = &a2a.Task{ID: task.ID, ContextID: task.ContextID}
	s.said = len(task.Artifacts) > 0
	return true
}

var errClientGone = errors.New("subscriber stopped reading")

// follow checks the database on a separate clock so a busy stream
// cannot postpone a status change indefinitely.
func (s *taskStream) follow(ctx context.Context, changed <-chan struct{}, interval time.Duration) error {
	next := time.Now().Add(interval)
	for {
		batch, err := s.next(ctx, changed, time.Until(next))
		if ctx.Err() != nil {
			return ctx.Err()
		}
		check := len(batch) == 0 || err != nil
		var boundary bool
		for _, event := range batch {
			seq, link := event.SequenceAfter(s.output)
			if link != nil || committedEvent(event) {
				boundary = true
				check = true
				break
			}
			if err := s.tell(event); err != nil {
				return err
			}
			s.output = seq
		}
		if !check && time.Now().Before(next) {
			continue
		}
		before := s.output
		done, checkErr := s.reconcile(ctx)
		if done || checkErr != nil {
			return checkErr
		}
		if err != nil {
			return err
		}
		if boundary && s.output == before {
			return events.ErrGap
		}
		next = time.Now().Add(interval)
	}
}

// A database wake-up interrupts a blocking stream read. Join it before
// re-reading from the same cursor.
func (s *taskStream) next(ctx context.Context, changed <-chan struct{}, wait time.Duration) ([]events.Event, error) {
	select {
	case <-changed:
		return nil, nil
	default:
	}
	if wait <= 0 {
		return nil, nil
	}
	reading, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	var batch []events.Event
	var err error
	go func() {
		defer close(done)
		batch, err = s.events.Read(reading, s.turn.ID, events.OutputID(s.output), wait)
	}()
	select {
	case <-done:
		return batch, err
	case <-changed:
		cancel()
		<-done
		return nil, nil
	}
}

// Re-read after the row: a publication can race the first read. Once a
// prefix was sent, a gap cannot be repaired by appending a final status.
func (s *taskStream) reconcile(ctx context.Context) (bool, error) {
	release, err := s.observe(ctx, s.turn.ID, false)
	if err != nil {
		return false, err
	}
	current, err := s.store.Turn(ctx, s.turn.ID)
	release()
	if err != nil {
		return false, err
	}
	if current.EndedAt != nil && current.LastOutputSeq < s.output {
		return false, events.ErrGap
	}
	// Hold questions until the whole committed prefix is accounted for.
	// An answer to the first may arrive while we are sending the rest.
	var questions []events.Event
	pending := make(map[string]int)
	if err := s.through(ctx, current.ID, s.output, current.LastOutputSeq, settle, func(event events.Event) error {
		// The same read can already contain a later question or completion.
		if event.Type == events.TurnStarted && s.turn.State == store.TurnQueued &&
			current.DispatchedAt != nil && current.DispatchedAt.After(s.turn.StatusChangedAt) {
			s.turn.StatusChangedAt = current.DispatchedAt.Truncate(time.Millisecond)
		}
		if requesting(event) {
			pending[requestOf(event)] = len(questions)
			questions = append(questions, event)
			_, err := s.record.Add(event.Type, event.Data)
			return err
		}
		switch event.Type {
		case turnrecord.ApprovalResolved, turnrecord.SurfaceAnswered, turnrecord.SurfaceCancelled:
			id := requestOf(event)
			if i, ok := pending[id]; ok {
				if err := s.history(questions[i]); err != nil {
					return err
				}
				delete(pending, id)
				questions[i] = events.Event{}
			}
		}
		return s.tell(event)
	}); err != nil {
		return false, err
	}
	s.output = max(s.output, current.LastOutputSeq)
	if len(questions) > 0 {
		done, err := s.questions(ctx, current, questions)
		if done || err != nil {
			return done, err
		}
	}
	if current.EndedAt != nil {
		last := statusEvent(current, s.task, nil)
		if s.activity {
			names, err := s.namesOf(ctx, current)
			if err != nil {
				return false, err
			}
			kind, data := lastOf(current, names.canceller)
			telling(last, kind, data, false)
		}
		s.yield(last, nil)
		return true, nil
	}
	previous := s.turn
	s.turn = current
	// The started event already announces the transition to working.
	if executionOf(previous) != executionOf(current) {
		update := statusEvent(current, s.task, nil)
		if s.activity {
			data, _ := json.Marshal(turnShown(current))
			telling(update, "turn.status", string(data), false)
		}
		if !s.yield(update, nil) {
			return true, nil
		}
	}
	return false, nil
}

func (s *taskStream) questions(ctx context.Context, current store.Turn, questions []events.Event) (bool, error) {
	var waiting *turnrecord.Request
	if canAnswer(current) && current.WaitingSince != nil {
		release, err := s.observe(ctx, current.ID, false)
		if err != nil {
			return false, err
		}
		waiting, current.StatusChangedAt, err = s.store.FirstWaitingRequest(ctx, current.ID)
		release()
		if err != nil {
			return false, err
		}
	}
	var prompt *events.Event
	for _, event := range questions {
		if event.ID == "" {
			continue
		}
		if waiting != nil && waiting.ID == requestOf(event) {
			prompt = &event
		} else if err := s.history(event); err != nil {
			return false, err
		}
	}
	if prompt == nil {
		return false, nil
	}
	asking, err := askingFor(*waiting)
	if err != nil {
		return false, err
	}
	update := statusEvent(current, s.task, asking)
	if s.activity {
		telling(update, prompt.Type, prompt.Data, false)
	}
	s.yield(update, nil)
	return true, nil
}

// A request already answered or blocked is history only.
func (s *taskStream) history(event events.Event) error {
	if !s.activity {
		return nil
	}
	update := statusEvent(s.turn, s.task, nil)
	telling(update, event.Type, event.Data, false)
	update.Metadata[activityExtension].(map[string]any)["waiting"] = false
	if !s.yield(update, nil) {
		return errClientGone
	}
	return nil
}

func (s *taskStream) tell(event events.Event) error {
	delta, err := s.record.Add(event.Type, event.Data)
	if err != nil {
		return err
	}
	if delta.Text != "" || delta.Block != nil {
		s.record.MarkSaved()
		s.record.ReleaseSavedText()
	}
	told := responseChunk(s.task, delta, &s.said)
	switch event.Type {
	case events.TurnStarted:
		s.turn.State = store.TurnRunning
		told = statusEvent(s.turn, s.task, nil)
	case turnrecord.SurfaceUpdate:
		var update struct {
			Message json.RawMessage `json:"message"`
		}
		if err := json.Unmarshal([]byte(event.Data), &update); err != nil {
			return err
		}
		shown := statusEvent(s.turn, s.task, nil)
		shown.Status.Message = drawn(s.turn, s.task, "event "+event.ID, []json.RawMessage{update.Message})
		told = shown
	}
	if s.activity {
		if told == nil {
			told = statusEvent(s.turn, s.task, nil)
		}
		telling(told, event.Type, event.Data, delta.Begins)
	}
	if told != nil && !s.yield(told, nil) {
		return errClientGone
	}
	return nil
}
