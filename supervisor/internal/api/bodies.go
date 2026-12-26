package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"math"
	"net/http"
	"strconv"
	"time"

	"aviary/supervisor/internal/store"
)

const (
	// bodyPart is the most that a download reads at once. It lets go of its
	// place among the requests in between.
	bodyPart = 1 << 20
	// bodyStart and bodyEnd are what it reads before it answers, to tell of a
	// body that is gone.
	bodyStart = 64 << 10
	bodyEnd   = 8
)

var (
	errBodyGone  = refusal(http.StatusGone, "body_gone", "the value has changed, read the turn again")
	errNotBase64 = refusal(http.StatusUnprocessableEntity, "not_base64", "the body is not base64, read it without decode")
)

// A sandbox may lose its delegation between two parts, even if
// the same session is already running another turn.
func (a *api) bodySession(r *http.Request) (store.Session, error) {
	ctx := r.Context()
	who := callerOf(ctx)
	if who.session != nil {
		origin, err := a.store.SandboxCaller(ctx, who.session.ID)
		if errors.Is(err, store.ErrNotFound) || err == nil && origin != who.delegation {
			return store.Session{}, errNoActiveWork
		}
		if err != nil {
			return store.Session{}, err
		}
	}
	session, err := a.session(r)
	if err == nil && r.PathValue("agent") != "" && agentOf(ctx).ID != session.AgentID {
		return store.Session{}, errNotFound
	}
	return session, err
}

func (a *api) readTurnBody(w http.ResponseWriter, r *http.Request) error {
	turn, err := pathID(r, "turn")
	if err != nil {
		return err
	}
	session, err := a.bodySession(r)
	if err != nil {
		return err
	}
	owner, _, err := a.store.TurnPosition(r.Context(), session.AgentID, turn)
	if err != nil {
		return err
	}
	if owner != session.ID {
		return errNotFound
	}
	id := r.PathValue("body")
	return a.sendBody(w, r, func(ctx context.Context, size, start, end int64) ([]byte, error) {
		return a.store.TurnBody(ctx, turn, id, size, start, end)
	})
}

// readWorkBody sends a body that the events of the session's background work
// name, and readApprovalBody one that an approval request of it names.
func (a *api) readWorkBody(w http.ResponseWriter, r *http.Request) error {
	return a.readStreamBody(w, r, func(session store.Session) (store.ActivityID, error) {
		work, err := a.workOf(r, session)
		return work.ActivityID, err
	})
}

func (a *api) readApprovalBody(w http.ResponseWriter, r *http.Request) error {
	return a.readStreamBody(w, r, func(session store.Session) (store.ActivityID, error) {
		id, err := pathID(r, "approval")
		if err != nil {
			return store.ActivityID{}, err
		}
		approval, err := a.store.WorkApproval(r.Context(), session.ID, id)
		return approval.ActivityID, err
	})
}

func (a *api) readStreamBody(w http.ResponseWriter, r *http.Request, of func(store.Session) (store.ActivityID, error)) error {
	session, err := a.bodySession(r)
	if err != nil {
		return err
	}
	named, err := of(session)
	if err != nil {
		return err
	}
	id := r.PathValue("body")
	return a.sendBody(w, r, func(ctx context.Context, _, start, end int64) ([]byte, error) {
		return a.store.WorkBody(ctx, named.Session, named.Stream, id, start, end)
	})
}

// sendBody sends the first bytes of a body, as many as the request names, or
// what they are the base64 of. It reads them in parts, and checks before each
// that the caller may still read the session.
func (a *api) sendBody(w http.ResponseWriter, r *http.Request, read func(ctx context.Context, size, start, end int64) ([]byte, error)) error {
	ctx := r.Context()
	query := r.URL.Query()
	size, err := strconv.ParseInt(query.Get("end"), 10, 64)
	if err != nil || size <= 0 || size > math.MaxInt32 {
		return invalid("specify the end of the body")
	}
	decode := query.Get("decode")
	if decode != "" && decode != "base64" {
		return invalid("decode takes base64")
	}
	done, err := a.download(ctx, size)
	if err != nil {
		return err
	}
	defer done()
	body := &bodyReader{size: size, read: func(start, end int64) ([]byte, error) {
		release, err := a.store.Request(ctx, personOf(ctx), false)
		if err != nil {
			return nil, err
		}
		defer release()
		if _, err := a.bodySession(r); err != nil {
			return nil, err
		}
		return read(ctx, size, start, end)
	}}
	if err := body.begin(decode != ""); err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "private, no-store")
	asDownload(w, "body", "application/octet-stream")
	sent := &ranged{ResponseWriter: transfer{w}}
	http.ServeContent(sent, r, "", time.Time{}, body)
	if sent.refused {
		return errNoSuchRange
	}
	if body.err != nil {
		// The response has begun. Cut it off, so that no part passes for the whole.
		panic(http.ErrAbortHandler)
	}
	return nil
}

// ranged leaves out what net/http answers to a range that the content does
// not have. The API has an answer of its own.
type ranged struct {
	http.ResponseWriter
	refused bool
}

func (w *ranged) WriteHeader(status int) {
	w.refused = status == http.StatusRequestedRangeNotSatisfiable
	if !w.refused {
		w.ResponseWriter.WriteHeader(status)
	}
}

func (w *ranged) Write(p []byte) (int, error) {
	if w.refused {
		return len(p), nil
	}
	return w.ResponseWriter.Write(p)
}

// bodyReader reads a body in parts.
type bodyReader struct {
	read     func(start, end int64) ([]byte, error)
	size, at int64
	// part is what was read of the bytes that come next.
	part []byte
	err  error
}

func (b *bodyReader) begin(decode bool) error {
	var err error
	b.part, err = b.read(0, min(bodyStart, b.size))
	end := b.part
	if err == nil && b.size > bodyStart {
		// There may not be as much of the body as the request says.
		end, err = b.read(b.size-bodyEnd, b.size)
	}
	if err == nil && decode {
		err = b.decode(end)
	}
	if errors.Is(err, store.ErrBodyGone) {
		return errBodyGone
	}
	return err
}

func (b *bodyReader) Read(p []byte) (int, error) {
	if b.at >= b.size {
		return 0, io.EOF
	}
	if len(b.part) == 0 {
		if b.part, b.err = b.read(b.at, min(b.at+bodyPart, b.size)); b.err != nil {
			return 0, b.err
		}
	}
	n := copy(p, b.part)
	b.at, b.part = b.at+int64(n), b.part[n:]
	return n, nil
}

func (b *bodyReader) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekCurrent:
		offset += b.at
	case io.SeekEnd:
		offset += b.size
	}
	if offset < 0 {
		return 0, errors.New("before the beginning")
	}
	// What was read ahead stays useful for a reader that comes back to it.
	if offset != b.at {
		ahead := offset - b.at
		if ahead > 0 && ahead < int64(len(b.part)) {
			b.part = b.part[ahead:]
		} else if offset < b.size {
			b.part = nil
		}
		if offset < b.size {
			b.at = offset
		}
	}
	return offset, nil
}

// decode has the reader read what the body is the base64 of, which ends as
// given. Each four characters are three bytes, but for the padding at the end.
// Many encoders put them on lines, all of one length but the last.
func (b *bodyReader) decode(end []byte) error {
	last := bytes.TrimRight(end, "\r\n")
	padding := len(last) - len(bytes.TrimRight(last, "="))
	size := b.size - int64(len(end)-len(last))
	line, gap := size, int64(0)
	if n := int64(bytes.IndexByte(b.part, '\n')); n >= 0 && n < size {
		line = int64(len(bytes.TrimRight(b.part[:n], "\r")))
		gap = n + 1 - line
	}
	if line == 0 || line%4 != 0 || padding > 2 {
		return errNotBase64
	}
	size -= size / (line + gap) * gap
	if size%4 != 0 {
		return errNotBase64
	}
	text := b.read
	// after returns where so many characters end.
	after := func(characters int64) int64 { return characters + max(0, characters-1)/line*gap }
	b.size = size/4*3 - int64(padding)
	b.read = func(start, end int64) ([]byte, error) {
		first, last := start/3, (end+2)/3
		encoded, err := text(after(first*4), after(last*4))
		if err != nil {
			return nil, err
		}
		data, err := base64.StdEncoding.AppendDecode(nil, encoded)
		if err != nil || int64(len(data)) != min(last*3, b.size)-first*3 {
			return nil, errNotBase64
		}
		return data[start-first*3 : end-first*3], nil
	}
	var err error
	b.part, err = b.read(0, min(bodyStart, b.size))
	return err
}
