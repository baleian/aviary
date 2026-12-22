package api

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/turnrecord"
)

// A sandbox may lose its delegation between two batches, even if
// the same session is already running another turn.
func (a *api) sourceSession(r *http.Request) (store.Session, error) {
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

func (a *api) readSource(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "turn")
	if err != nil {
		return err
	}
	q := r.URL.Query()
	item, err := strconv.ParseInt(q.Get("item"), 10, 32)
	if err != nil || item < 0 || q.Get("field") == "" || strings.ContainsRune(q.Get("field"), 0) {
		return invalid("specify an item and field")
	}
	gen, err := strconv.ParseInt(q.Get("generation"), 10, 64)
	if err != nil || gen <= 0 {
		return invalid("specify a positive generation")
	}
	size, err := strconv.ParseInt(q.Get("end"), 10, 64)
	if err != nil || size <= 0 || item == 0 && size > math.MaxInt32 {
		return invalid("specify the committed end")
	}
	ref := v1.Source{TurnID: id.String(), Item: int(item), Field: q.Get("field"), Generation: gen, End: size}
	ctx := r.Context()
	session, err := a.sourceSession(r)
	if err != nil {
		return err
	}
	owner, _, err := a.store.TurnPosition(ctx, session.AgentID, id)
	if err != nil {
		return err
	}
	if owner != session.ID {
		return errNotFound
	}
	start, end, ok := sourceRange(r.Header.Get("Range"), size)
	if !ok {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", size))
		return refusal(http.StatusRequestedRangeNotSatisfiable, "invalid_range", "the source has nothing in the range")
	}
	done, err := a.download(ctx, end-start)
	if err != nil {
		return err
	}
	defer done()
	const batch = 1 << 20
	read := func(at, until int64) (store.SourceRange, error) {
		release, err := a.store.Request(ctx, personOf(ctx), false)
		if err != nil {
			return store.SourceRange{}, err
		}
		defer release()
		if _, err := a.sourceSession(r); err != nil {
			return store.SourceRange{}, err
		}
		return a.store.SessionSource(ctx, session.ID, ref, at, until)
	}
	h := sha256.New()
	var digest []byte
	for at := start; at < end; {
		until := at + min(end-at, batch)
		part, err := read(at, until)
		if err != nil {
			if at != start {
				panic(http.ErrAbortHandler)
			}
			if errors.Is(err, store.ErrSourceExpired) {
				return refusal(http.StatusGone, "source_expired", "this version is no longer available")
			}
			return err
		}
		if at == start {
			digest = part.Digest
		}
		if start == 0 && end == size && digest != nil {
			h.Write(part.Data)
			if until == end && !bytes.Equal(digest, h.Sum(nil)) {
				if at != start {
					panic(http.ErrAbortHandler)
				}
				return turnrecord.ErrConflict
			}
		}
		if at == start {
			header := w.Header()
			header.Set("Cache-Control", "private, no-store")
			header.Set("Accept-Ranges", "bytes")
			header.Set("Content-Length", strconv.FormatInt(end-start, 10))
			asDownload(w, "turn-field", sourceMedia(part.Format))
			if r.Header.Get("Range") != "" {
				header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end-1, size))
				w.WriteHeader(http.StatusPartialContent)
			}
			if r.Method == http.MethodHead {
				return nil
			}
		}
		if _, err := (transfer{w}).Write(part.Data); err != nil {
			return nil
		}
		at = until
	}
	return nil
}

// Convert a single HTTP byte range to a half-open interval.
func sourceRange(value string, size int64) (int64, int64, bool) {
	if value == "" {
		return 0, size, true
	}
	raw, ok := strings.CutPrefix(value, "bytes=")
	first, last, dash := strings.Cut(raw, "-")
	if !ok || !dash || strings.Contains(raw, "+") {
		return 0, 0, false
	}
	if first == "" {
		n, err := strconv.ParseInt(last, 10, 64)
		return size - min(size, n), size, err == nil && n > 0
	}
	start, err := strconv.ParseInt(first, 10, 64)
	if err != nil || start < 0 || start >= size {
		return 0, 0, false
	}
	if last == "" {
		return start, size, true
	}
	stop, err := strconv.ParseInt(last, 10, 64)
	return start, min(stop, size-1) + 1, err == nil && stop >= start
}
