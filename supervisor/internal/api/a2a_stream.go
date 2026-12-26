package api

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/turnrecord"
)

// await returns the task once it is due. It waits for database state only.
// Missing notifications cost at most one poll, even if the turn stream is
// unavailable.
func (h a2aHandler) await(ctx context.Context, turn store.Turn, asks bool, history *int) (*a2a.Task, error) {
	finishWork(ctx)
	changed, unwatch := h.watching.watchTurns(turn.SessionID)
	defer unwatch()
	var task *a2a.Task
	err := waitFor(ctx, h.closing, changed, func(last bool) (_ bool, err error) {
		task, err = h.due(ctx, turn.ID, asks, last, history)
		return task != nil, err
	})
	return task, err
}

// due returns the task if its turn has ended or is quarantined, or waits for
// an answer if asks, or in any case if last. Otherwise it returns nil.
func (h a2aHandler) due(ctx context.Context, id uuid.UUID, asks, last bool, history *int) (*a2a.Task, error) {
	release, err := h.observe(ctx, id, true)
	if err != nil {
		return nil, err
	}
	state, err := h.store.TaskStatus(ctx, id)
	release()
	if err != nil {
		return nil, err
	}
	turn := state.Turn
	if !last && turn.EndedAt == nil && !turn.Quarantined && !(asks && canAnswer(turn) && turn.WaitingSince != nil) {
		return nil, nil
	}
	task, _, err := h.snapshot(ctx, turn, history)
	if err != nil {
		// The turn may go on, and the task not be due again for hours.
		responseOf(ctx).release(false)
		return nil, err
	}
	return task, nil
}

// waitFor looks whenever something has changed, and now and then without that,
// until look is done, or a last time as the Supervisor stops. The response
// shows signs of life meanwhile. Once look has worked, a failure of it only
// puts off the next one, unless it goes on failing.
func waitFor(ctx context.Context, closing, changed <-chan struct{}, look func(last bool) (done bool, err error)) error {
	poll := time.NewTicker(keepalive)
	defer poll.Stop()
	var worked time.Time
	var last, quiet bool
	for {
		done, err := look(last)
		if done || last || err != nil && (time.Since(worked) > retryFor || errors.Is(err, store.ErrNotFound)) {
			return err
		}
		if quiet {
			responseOf(ctx).alive()
		}
		quiet = false
		var retry <-chan time.Time
		if err == nil {
			worked = time.Now()
		} else {
			retry = time.After(retryRead)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-closing:
			last = true
		case <-changed:
		case <-retry:
		case <-poll.C:
			quiet = true
		}
	}
}

type taskStream struct {
	a2aHandler
	*turnView
	task                     *a2a.Task
	base                     string
	said, surfaces, activity bool
	surfacesChanged          bool
	bytes                    int
	yield                    func(a2a.Event, error) bool
}

func (h a2aHandler) stream(ctx context.Context, turn store.Turn, history *int, again *a2a.TaskStatus, yield func(a2a.Event, error) bool) {
	changed, unwatch := h.watching.watchTurns(turn.SessionID)
	defer unwatch()
	s := taskStream{a2aHandler: h, activity: tellsActivity(ctx), yield: yield}
	if !s.begin(ctx, turn, history, again) {
		return
	}
	finishWork(ctx)
	err := errSnapshot
	live := s.record != nil || s.turn.State == store.TurnQueued
	s.record = nil
	if live {
		err = s.follow(ctx, changed, keepalive)
	}
	if errors.Is(err, errSnapshot) {
		err = s.snapshots(ctx, changed, live)
	}
	if err != nil && ctx.Err() == nil && !errors.Is(err, errClientGone) {
		yield(nil, err)
	}
}

func (s *taskStream) begin(ctx context.Context, turn store.Turn, history *int, again *a2a.TaskStatus) bool {
	if response := responseOf(ctx); response != nil {
		response.initial.Lock()
		defer response.initial.Unlock()
		if response.closed {
			return false
		}
	}
	task, view, err := s.snapshot(ctx, turn, history)
	if err != nil {
		s.yield(nil, err)
		return false
	}
	retryStatus(task, again)
	for _, item := range view.items {
		s.bytes += len(item.Item)
	}
	view.items = nil
	view.card = nil
	if !s.yield(task, nil) || again != nil || view.turn.EndedAt != nil || task.Status.State == a2a.TaskStateInputRequired {
		return false
	}
	s.turnView = view
	s.task = &a2a.Task{ID: task.ID, ContextID: task.ContextID}
	s.base = turnAddress(ctx, task.ContextID, string(task.ID))
	s.surfaces = hasSurfaceArtifact(task)
	s.said = len(task.Artifacts) > 0 && task.Artifacts[0].ID == responseArtifact
	return true
}

func streamEnds(t store.Turn) bool {
	return t.EndedAt != nil || canAnswer(t) && t.WaitingSince != nil
}

func hasSurfaceArtifact(task *a2a.Task) bool {
	return slices.ContainsFunc(task.Artifacts, func(a *a2a.Artifact) bool { return a.ID == surfaceArtifact })
}

// When a single event cannot be sent inline, use the committed record.
// Replacing the artifact is safe even when a publication was missed;
// appending to a preview would silently corrupt the answer.
var errSnapshot = errors.New("read committed snapshots")

// Use the log to wake a reader following committed snapshots.
// A delta can precede its checkpoint. Coalesce updates while waiting for
// that position instead of reading the same (possibly large) event again.
func (s *taskStream) waitForSnapshot(ctx context.Context, changed <-chan struct{}, pending uint64) (uint64, error) {
	delay := 250 * time.Millisecond
	if pending <= s.output {
		batch, err := s.next(ctx, changed, keepalive)
		switch {
		case err != nil:
			delay = keepalive
		case len(batch) == 0:
			return 0, ctx.Err()
		default:
			tail, err := events.ParseTail(batch[len(batch)-1].ID)
			if err != nil {
				return 0, nil
			} // A final notice needs the committed outcome now.
			pending = tail.Through
		}
	}
	select {
	case <-ctx.Done():
		return 0, ctx.Err()
	case <-changed:
	case <-time.After(delay):
	}
	return pending, nil
}

func (s *taskStream) snapshots(ctx context.Context, changed <-chan struct{}, readNow bool) error {
	// A subscriber that began with a saved preview already has this
	// snapshot. Only a switch from live events needs an immediate read.
	var pending uint64
	for {
		if !readNow {
			var err error
			pending, err = s.waitForSnapshot(ctx, changed, pending)
			if err != nil {
				return err
			}
		}
		readNow = false
		release, err := s.observe(ctx, s.turn.ID, false)
		if err != nil {
			return err
		}
		page, err := s.savedPage(ctx, s.turn.SessionID, store.HistoryQuery{Before: s.turn.Seq + 1, Limit: 1, Items: true, Details: s.activity})
		release()
		if err != nil {
			return err
		}
		if len(page.Turns) != 1 || page.Turns[0].ID != s.turn.ID {
			return errNoTask
		}
		t := page.Turns[0]
		if t.EndedAt != nil && t.LastOutputSeq < s.output {
			return events.ErrGap
		}
		done := streamEnds(t)
		if t.LastOutputSeq >= s.output && (done || t.LastOutputSeq > s.output || executionOf(t) != executionOf(s.turn)) {
			task, err := page.task(ctx, page.view(t), true, new(int))
			if err != nil {
				return err
			}
			// When the last result becomes a question, replace the old drawings
			// with an empty A2UI list. Artifact updates require at least one part.
			hasSurfaces := hasSurfaceArtifact(task)
			if s.surfaces && !hasSurfaces {
				task.Artifacts = append(task.Artifacts, &a2a.Artifact{ID: surfaceArtifact, Name: surfaceArtifact, Parts: a2a.ContentParts{drawing(nil)}})
			}
			s.surfaces = hasSurfaces
			for _, artifact := range task.Artifacts {
				update := a2a.NewArtifactUpdateEvent(s.task, artifact.ID, artifact.Parts...)
				update.Artifact.Name = artifact.Name
				update.Append = false
				update.LastChunk = t.EndedAt != nil
				if !s.yield(update, nil) {
					return nil
				}
			}
			event := &a2a.TaskStatusUpdateEvent{TaskID: task.ID, ContextID: task.ContextID, Status: task.Status}
			if s.activity {
				event.Metadata = map[string]any{activityExtension: map[string]any{"type": "turn.snapshot", "data": task.Metadata[activityExtension]}}
			}
			if !s.yield(event, nil) || done {
				return nil
			}
			s.turn, s.output = t, t.LastOutputSeq
		}
	}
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
	state, err := s.store.TaskStatus(ctx, s.turn.ID)
	current := state.Turn
	release()
	if err != nil {
		return false, err
	}
	if len(state.Excerpts) > 0 {
		return false, errSnapshot
	}
	if current.EndedAt != nil && current.LastOutputSeq < s.output {
		return false, events.ErrGap
	}
	// Hold questions until the whole committed prefix is accounted for.
	// An answer to the first may arrive while we are sending the rest.
	var questions []events.Event
	var pendingBytes int
	pending := make(map[string]int)
	if err := s.through(ctx, current.ID, s.output, events.Tail{Through: current.LastOutputSeq}, settle, func(event events.Event) error {
		// The same read can already contain a later question or completion.
		if event.Type == events.TurnStarted && s.turn.State == store.TurnQueued &&
			current.DispatchedAt != nil && current.DispatchedAt.After(s.turn.StatusChangedAt) {
			s.turn.StatusChangedAt = current.DispatchedAt.Truncate(time.Millisecond)
		}
		if requesting(event) {
			pendingBytes += len(event.Data)
			if len(event.Data) > turnrecord.Inline || pendingBytes > maxLiveBytes {
				return errSnapshot
			}
			if s.surfaces && event.Type == turnrecord.SurfaceWaiting {
				return errSnapshot
			}
			s.bytes += len(event.Data)
			pending[requestOf(event)] = len(questions)
			questions = append(questions, event)
			return nil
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
		// A deferred question must not move past subsequent items.
		// Source references use the positions in the committed record.
		if s.activity && len(pending) != 0 {
			return errSnapshot
		}
		return s.tell(event)
	}); err != nil {
		return false, err
	}
	s.output = max(s.output, current.LastOutputSeq)
	// Live drawings update the status only. Replace a previously sent
	// artifact once, before the stream ends or asks for input.
	if s.surfacesChanged && streamEnds(current) {
		return false, errSnapshot
	}
	if len(questions) > 0 {
		done, err := s.questions(ctx, current, questions)
		if done || err != nil {
			return done, err
		}
	}
	if current.EndedAt != nil {
		// Many small deltas can cross the inline boundary too.
		if s.bytes > turnrecord.Inline {
			return false, errSnapshot
		}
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
	update.Status.Message.Parts = append(update.Status.Message.Parts, links(s.base, askedIn(*waiting), "tool_call")...)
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
	s.bytes += len(event.Data)
	// Subscribers only need the current piece. The writer already knows
	// whether it continues the last message, even across tool updates.
	if len(event.Data) > maxLiveBytes || (!s.activity && len(event.Data) > turnrecord.Inline) {
		return errSnapshot
	}
	var delta turnrecord.Delta
	var bodies []v1.Body
	if event.Type == "message.delta" || event.Type == "thought.delta" {
		var piece struct {
			Text    string          `json:"text"`
			Content json.RawMessage `json:"content"`
			Bodies  []v1.Body       `json:"bodies"`
		}
		if err := json.Unmarshal([]byte(event.Data), &piece); err != nil {
			return err
		}
		delta = turnrecord.Delta{Text: piece.Text, Block: piece.Content, Thought: event.Type == "thought.delta", Begins: event.Begins}
		if string(delta.Block) == "null" {
			delta.Block = nil
		}
		if delta.Text == "" && delta.Block == nil {
			return nil
		}
		bodies = piece.Bodies
	}
	told := responseChunk(s.task, s.base, delta, bodies, &s.said)
	switch event.Type {
	case events.TurnStarted:
		s.turn.State = store.TurnRunning
		told = statusEvent(s.turn, s.task, nil)
	case turnrecord.SurfaceUpdate:
		s.surfacesChanged = s.surfaces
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
