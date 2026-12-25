package api

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"math"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/capacity"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/turnrecord"
)

const (
	// outputKind is a change that only the events of a session's work tell.
	outputKind = "output"
	// followUps is how many responses a turn is listed with.
	followUps = 10
)

var (
	errNoCancel     = refusal(http.StatusConflict, "cancel_unsupported", "the harness cannot stop this work alone")
	errWorkOver     = refusal(http.StatusPreconditionFailed, "changed", "the request is closed or has another answer")
	errUnknownReply = invalid("option_id must be one of the request's options")
)

// workShown returns the work as a response shows it. names holds the names
// read so far.
func (a *api) workShown(ctx context.Context, w store.Work, names map[store.Person]string) (v1.Work, error) {
	shown := v1.Work{
		ID: w.ID.String(), Kind: w.Kind, Title: w.Title, Description: w.Description, StopReason: w.StopReason,
		SubagentID: w.Child, TerminalID: w.Terminal, StartedAt: w.StartedAt, EndedAt: w.EndedAt,
		Cancellable: w.Cancellable && w.EndedAt == nil, OutputTruncated: w.OutputTruncated,
		Continues: w.Continues, Usage: (*v1.Usage)(w.Usage),
	}
	switch {
	case w.State == "idle":
		shown.State = v1.WorkEnded
	case w.State == "requires_action":
		shown.State = v1.WorkWaiting
	case w.State == "running":
		shown.State = v1.WorkRunning
	default:
		shown.State = v1.WorkUnknown
	}
	if w.Turn != uuid.Nil {
		shown.TurnID, shown.TurnSeq = w.Turn.String(), w.TurnSeq
	}
	if w.CancelAt != nil && w.ConfirmBy != nil {
		by, err := a.personShown(ctx, w.CancelledBy, names)
		if err != nil {
			return v1.Work{}, err
		}
		shown.Cancel = &v1.WorkCancel{At: *w.CancelAt, By: by, ConfirmBy: *w.ConfirmBy}
	}
	return shown, nil
}

func (a *api) worksShown(ctx context.Context, works []store.Work) ([]v1.Work, error) {
	names := map[store.Person]string{}
	shown := make([]v1.Work, len(works))
	for i, w := range works {
		var err error
		if shown[i], err = a.workShown(ctx, w, names); err != nil {
			return nil, err
		}
	}
	return shown, nil
}

func approvalShown(p store.WorkApproval) (v1.WorkApproval, error) {
	shown := v1.WorkApproval{
		ID: p.ID.String(), AskedAt: p.AskedAt, OptionID: p.Option, AnsweredAt: p.AnsweredAt, ConfirmBy: p.ConfirmBy, Outcome: p.Outcome,
	}
	if p.Work != uuid.Nil {
		shown.WorkID = p.Work.String()
	}
	var request struct {
		ToolCall json.RawMessage `json:"tool_call"`
		Options  json.RawMessage `json:"options"`
	}
	err := json.Unmarshal(p.Request, &request)
	shown.ToolCall, shown.Options = request.ToolCall, request.Options
	return shown, err
}

// sessionWork returns the session's open approval requests, whether its
// harness tells of its background work, and the work that read returns. The
// requests are read first, so that a list with a new request also has the work
// that asks.
func (a *api) sessionWork(ctx context.Context, session uuid.UUID, read func() ([]store.Work, error)) (v1.SessionWork, error) {
	var shown v1.SessionWork
	approvals, err := a.store.OpenApprovals(ctx, session)
	if err != nil {
		return shown, err
	}
	shown.Approvals = make([]v1.WorkApproval, len(approvals))
	for i, approval := range approvals {
		if shown.Approvals[i], err = approvalShown(approval); err != nil {
			return shown, err
		}
	}
	works, err := read()
	if err != nil {
		return shown, err
	}
	if shown.Work, err = a.worksShown(ctx, works); err != nil {
		return shown, err
	}
	shown.Tracked, err = a.store.TracksWork(ctx, session)
	return shown, err
}

// openWork returns the session's commands and subagents that have not ended,
// and apart from them its responses.
func (a *api) openWork(ctx context.Context, session uuid.UUID) (works, responses []store.Work, err error) {
	open, err := a.store.OpenWork(ctx, session)
	for _, w := range open {
		if w.Kind == store.WorkResponse {
			responses = append(responses, w)
		} else {
			works = append(works, w)
		}
	}
	return works, responses, err
}

// backgroundTold returns the event that tells what goes on in the session
// beside its turns, and the last response that its agent began by itself. A
// client that missed the end of a response learns of it from that.
func (a *api) backgroundTold(ctx context.Context, session uuid.UUID) (told, error) {
	var responses []store.Work
	shown, err := a.sessionWork(ctx, session, func() (works []store.Work, err error) {
		works, responses, err = a.openWork(ctx, session)
		return works, err
	})
	if err != nil {
		return told{}, err
	}
	if len(responses) == 0 {
		last, err := a.store.LastResponse(ctx, session)
		if err == nil {
			responses = append(responses, last)
		} else if !errors.Is(err, store.ErrNotFound) {
			return told{}, err
		}
	}
	if len(responses) > 0 {
		response, err := a.workShown(ctx, responses[len(responses)-1], map[store.Person]string{})
		if err != nil {
			return told{}, err
		}
		shown.Response = &response
	}
	data, err := json.Marshal(shown)
	return told{name: "background", data: data}, err
}

func (a *api) workTold(ctx context.Context, w store.Work) (told, error) {
	shown, err := a.workShown(ctx, w, map[store.Person]string{})
	if err != nil {
		return told{}, err
	}
	data, err := json.Marshal(shown)
	return told{name: "work", data: data}, err
}

// tellWork tells the streams of the session that one of its works or approval
// requests changed, or that there is more output.
func (a *api) tellWork(ctx context.Context, c change, session uuid.UUID) error {
	watches := a.watching.matching(func(watch *watch) bool { return watch.session == session })
	if len(watches) == 0 {
		return nil
	}
	event := told{name: "output", data: []byte("{}")}
	var err error
	switch c.kind {
	case store.KindWork:
		var w store.Work
		if w, err = a.store.Work(ctx, session, c.id); err == nil {
			event, err = a.workTold(ctx, w)
		}
	case store.KindApproval:
		var approval store.WorkApproval
		if approval, err = a.store.WorkApproval(ctx, session, c.id); err == nil {
			var shown v1.WorkApproval
			if shown, err = approvalShown(approval); err == nil {
				event.name = "approval"
				event.data, err = json.Marshal(shown)
			}
		}
	}
	if errors.Is(err, store.ErrNotFound) {
		// It is gone with its session, which is told.
		return nil
	}
	if err != nil {
		return err
	}
	for _, watch := range watches {
		a.watching.send(watch, event)
	}
	return nil
}

// listWork lists the work that goes on in a session or, a page at a time, what
// has ended.
func (a *api) listWork(w http.ResponseWriter, r *http.Request) error {
	session, err := a.session(r)
	if err != nil {
		return err
	}
	limit, err := queryNumber(r, "limit", defaultListed, maxListed)
	if err != nil {
		return err
	}
	before, err := queryID(r, "before", uuid.Max)
	if err != nil {
		return err
	}
	choice, err := queryChoice(r, "ended")
	if err != nil {
		return err
	}
	ended := choice != nil && *choice
	shown, err := a.sessionWork(r.Context(), session.ID, func() ([]store.Work, error) {
		if ended {
			return a.store.EndedWork(r.Context(), session.ID, before, limit)
		}
		works, _, err := a.openWork(r.Context(), session.ID)
		return works, err
	})
	if err == nil && ended {
		shown.Total, err = a.store.EndedWorkCount(r.Context(), session.ID)
	}
	if err != nil {
		return err
	}
	respond(w, http.StatusOK, shown)
	return nil
}

// workOf returns the work that the path names, of the session.
func (a *api) workOf(r *http.Request, session store.Session) (store.Work, error) {
	id, err := pathID(r, "work")
	if err != nil {
		return store.Work{}, err
	}
	return a.store.Work(r.Context(), session.ID, id)
}

// cancelWork asks the harness to stop the work, and returns the work as it is
// then. The work has ended only once the harness says so.
func (a *api) cancelWork(w http.ResponseWriter, r *http.Request) error {
	session, err := a.sessionToManage(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	work, err := a.workOf(r, session)
	if err != nil {
		return err
	}
	if work.EndedAt == nil {
		err = a.driver.CancelWork(ctx, work.ActivityID, personOf(ctx), !a.owns(ctx, session))
		if errors.Is(err, store.ErrCancelUnsupported) {
			return errNoCancel
		}
		// Work that is no longer found has ended in the meantime.
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if work, err = a.store.Work(ctx, session.ID, work.ID); err != nil {
			return err
		}
	}
	shown, err := a.workShown(ctx, work, map[store.Person]string{})
	if err != nil {
		return err
	}
	respond(w, http.StatusOK, shown)
	return nil
}

// answerApproval gives the owner's answer to an approval request of the
// session's background work, and returns the request as it is then.
func (a *api) answerApproval(w http.ResponseWriter, r *http.Request) error {
	session, err := a.ownedSession(r, memberRole)
	if err != nil {
		return err
	}
	id, err := pathID(r, "approval")
	if err != nil {
		return err
	}
	var answer v1.ApprovalAnswer
	if err := decode(w, r, &answer); err != nil {
		return err
	}
	ctx := r.Context()
	approval, err := a.store.WorkApproval(ctx, session.ID, id)
	if err != nil {
		return err
	}
	if session.EndedAt != nil {
		return errSessionOver
	}
	switch err := a.driver.AnswerActivity(ctx, approval.ActivityID, personOf(ctx), answer.OptionID); {
	case errors.Is(err, store.ErrNoOption):
		return errUnknownReply
	case errors.Is(err, store.ErrChanged):
		return errWorkOver
	case err != nil:
		return err
	}
	if approval, err = a.store.WorkApproval(ctx, session.ID, id); err != nil {
		return err
	}
	shown, err := approvalShown(approval)
	if err != nil {
		return err
	}
	respond(w, http.StatusOK, shown)
	return nil
}

// workEvents lists the events of the work after a position, or the last ones,
// or the last ones before a position.
func (a *api) workEvents(w http.ResponseWriter, r *http.Request) error {
	limit, err := queryNumber(r, "limit", 500, 1000)
	if err != nil {
		return err
	}
	after, err := queryPosition(r, "after", 0)
	if err != nil {
		return err
	}
	before, err := queryPosition(r, "before", math.MaxInt64)
	if err != nil {
		return err
	}
	last := !r.URL.Query().Has("after")
	if !last && r.URL.Query().Has("before") {
		return invalid("specify after or before, not both")
	}
	position := after
	if last {
		position = before
	}
	var room pageReservation
	defer room.freePage()
	work, admit, err := a.workToRead(r, &room)
	if err != nil {
		return err
	}
	ctx := r.Context()
	events, more, err := a.store.WorkEvents(ctx, work, position, last, limit, admit)
	if err != nil {
		return err
	}
	finishLookup(ctx)
	page, err := eventsShown(events, more)
	if err != nil {
		return err
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(pageTimeout))
	respond(w, http.StatusOK, page)
	return nil
}

// workEvent returns an event of the work with all that it has.
func (a *api) workEvent(w http.ResponseWriter, r *http.Request) error {
	var room pageReservation
	defer room.freePage()
	event, err := a.eventOf(r, &room)
	if err != nil {
		return err
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(pageTimeout))
	respond(w, http.StatusOK, v1.WorkEvent{Seq: event.Seq, Type: event.Name, At: event.At, Data: event.Data, Dropped: event.Dropped})
	return nil
}

// workEventMedia sends the nth image, audio or file in the content of an event
// of the work.
func (a *api) workEventMedia(w http.ResponseWriter, r *http.Request) error {
	media, err := a.mediaOf(r)
	if err != nil {
		return err
	}
	done, err := a.download(r.Context(), int64(len(media.Data)))
	if err != nil {
		return err
	}
	defer done()
	if _, _, err := mime.ParseMediaType(media.Type); err != nil {
		media.Type = "application/octet-stream"
	}
	w.Header().Set("Cache-Control", "private, no-store")
	asDownload(w, cmp.Or(media.Name, "media"), media.Type)
	http.ServeContent(transfer{w}, r, "", time.Time{}, bytes.NewReader(media.Data))
	return nil
}

// mediaOf takes the file that the request names out of its event, which has
// room among the pages only until then.
func (a *api) mediaOf(r *http.Request) (turnrecord.Media, error) {
	var room pageReservation
	defer room.freePage()
	event, err := a.eventOf(r, &room)
	if err != nil {
		return turnrecord.Media{}, err
	}
	n, err := strconv.Atoi(r.PathValue("n"))
	media, ok := event.Media(n)
	if err != nil || !ok {
		return turnrecord.Media{}, errNotFound
	}
	return media, nil
}

// eventOf reads the event that the request names. room keeps what it takes
// until the caller frees it.
func (a *api) eventOf(r *http.Request, room *pageReservation) (store.WorkEvent, error) {
	seq, err := strconv.ParseInt(r.PathValue("seq"), 10, 64)
	if err != nil {
		return store.WorkEvent{}, errNotFound
	}
	work, admit, err := a.workToRead(r, room)
	if err != nil {
		return store.WorkEvent{}, err
	}
	event, err := a.store.WorkEvent(r.Context(), work, seq, admit)
	finishLookup(r.Context())
	return event, err
}

// workToRead returns the work that the request names, and what reserves the
// room for what is read of it.
func (a *api) workToRead(r *http.Request, room *pageReservation) (store.ActivityID, func(bytes int) error, error) {
	session, err := a.session(r)
	if err != nil {
		return store.ActivityID{}, nil, err
	}
	work, err := a.workOf(r, session)
	if err != nil {
		return store.ActivityID{}, nil, err
	}
	admit := room.admit(r.Context(), a.responses, 1)
	return work.ActivityID, func(bytes int) error { return admit(min(bytes, historyBytes)) }, nil
}

// eventsShown returns a page of the events of a work. It joins the pieces of
// a message, and leaves out the events that only say what the work itself
// tells.
func eventsShown(events []store.WorkEvent, more bool) (v1.WorkEvents, error) {
	page := v1.WorkEvents{Events: []v1.WorkEvent{}, More: more}
	if len(events) > 0 {
		page.First, page.Last = events[0].Seq, events[len(events)-1].Seq
	}
	type piece struct {
		Text    *string `json:"text"`
		Message string  `json:"message_id,omitempty"`
	}
	var text strings.Builder
	var said piece
	join := func() error {
		if said.Text == nil {
			return nil
		}
		whole := text.String()
		data, err := json.Marshal(piece{Text: &whole, Message: said.Message})
		page.Events[len(page.Events)-1].Data = data
		text.Reset()
		said = piece{}
		return err
	}
	for _, e := range events {
		shown := v1.WorkEvent{Seq: e.Seq, Type: e.Name, At: e.At, Data: e.Data, Omitted: e.Omitted, Dropped: e.Dropped}
		switch e.Name {
		case "parent.running", "parent.idle":
			continue
		case "message.delta", "thought.delta":
			var next piece
			if err := json.Unmarshal(e.Data, &next); err != nil {
				return page, err
			}
			if next.Text == nil {
				break
			}
			if last := len(page.Events) - 1; said.Text != nil && page.Events[last].Type == e.Name && said.Message == next.Message {
				text.WriteString(*next.Text)
				continue
			}
			if err := join(); err != nil {
				return page, err
			}
			page.Events = append(page.Events, shown)
			said = next
			text.WriteString(*next.Text)
			continue
		}
		if err := join(); err != nil {
			return page, err
		}
		page.Events = append(page.Events, shown)
	}
	return page, join()
}

// followUpsOf returns, for each of the turns that has any, what the agent said
// and did by itself after it: the last responses before the one with the ID,
// up to limit, with the last events of each that there is room for. room keeps
// what they take until the caller frees it.
func (a *api) followUpsOf(ctx context.Context, session uuid.UUID, turns []uuid.UUID, before uuid.UUID, limit int,
	room *pageReservation) (map[uuid.UUID]v1.FollowUps, error) {
	// One more than the limit tells whether there are earlier ones.
	works, err := a.store.Responses(ctx, session, turns, before, limit+1)
	if err != nil || len(works) == 0 {
		return nil, err
	}
	events, err := a.store.LastEvents(ctx, session, works, func(bytes int) error {
		var err error
		room.finish, err = a.responses.pages.Acquire(ctx, personOf(ctx), int64(bytes), 0)
		return err
	})
	// The turns are not refused for what a client can read on its own.
	if err != nil && !errors.Is(err, capacity.ErrBusy) {
		return nil, err
	}
	shown, err := a.worksShown(ctx, works)
	if err != nil {
		return nil, err
	}
	after := map[uuid.UUID]v1.FollowUps{}
	for i, w := range works {
		page, err := eventsShown(events[w.ID], false)
		if err != nil {
			return nil, err
		}
		page.More = page.First != w.Seq
		// Without room for anything to show, it is read on its own.
		if len(page.Events) > 0 || !page.More {
			shown[i].Events = &page
		}
		listed := after[w.Turn]
		listed.FollowUps = append(listed.FollowUps, shown[i])
		after[w.Turn] = listed
	}
	for turn, listed := range after {
		if len(listed.FollowUps) > limit {
			after[turn] = v1.FollowUps{FollowUps: listed.FollowUps[1:], Earlier: true}
		}
	}
	return after, nil
}

func (a *api) listFollowUps(w http.ResponseWriter, r *http.Request) error {
	session, err := a.session(r)
	if err != nil {
		return err
	}
	turn, err := pathID(r, "turn")
	if err != nil {
		return err
	}
	limit, err := queryNumber(r, "limit", followUps, maxListed)
	if err != nil {
		return err
	}
	before, err := queryID(r, "before", uuid.Max)
	if err != nil {
		return err
	}
	ctx := r.Context()
	if owner, _, err := a.store.TurnPosition(ctx, session.AgentID, turn); err != nil {
		return err
	} else if owner != session.ID {
		return errNotFound
	}
	var reservation pageReservation
	defer reservation.freePage()
	listed, err := a.followUpsOf(ctx, session.ID, []uuid.UUID{turn}, before, limit, &reservation)
	if err != nil {
		return err
	}
	finishLookup(ctx)
	shown := listed[turn]
	if shown.FollowUps == nil {
		shown.FollowUps = []v1.Work{}
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(pageTimeout))
	respond(w, http.StatusOK, shown)
	return nil
}
