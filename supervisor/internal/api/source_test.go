package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/auth"
	"aviary/supervisor/internal/events/memory"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
)

type firstBatch struct {
	*httptest.ResponseRecorder
	after func()
}

func (w firstBatch) Write(data []byte) (int, error) {
	n, err := w.ResponseRecorder.Write(data)
	w.after()
	return n, err
}

func TestSourceTransfer(t *testing.T) {
	t.Parallel()
	ctx, st, turn, cp := recordedTurnIn(t, storetest.New(t))
	h := answerHandler(st, memory.New())
	h.admission = newAdmission(1 << 20)
	text := strings.Repeat("🐾", 300000)
	cp, err := st.SaveTurnCheckpoint(ctx, cp.WriterID, cp, messageProgress(1, 0, text))
	if err != nil {
		t.Fatal(err)
	}
	req := func(path string) *http.Request {
		r := httptest.NewRequestWithContext(ctx, "GET", path, nil)
		r.SetPathValue("session", turn.SessionID.String())
		r.SetPathValue("turn", turn.ID.String())
		return r
	}
	w := httptest.NewRecorder()
	var page v1.Turns
	if err := h.listTurns(w, req("/?turn="+turn.ID.String())); err != nil || json.Unmarshal(w.Body.Bytes(), &page) != nil || len(page.Turns) != 1 || len(page.Turns[0].Excerpts) != 1 {
		t.Fatal(err, w.Body.Len())
	}
	ref := page.Turns[0].Excerpts[0]
	path := fmt.Sprintf("/?item=%d&field=%s&generation=%d&end=%d", ref.Item, ref.Field, ref.Generation, ref.End)
	cp, err = st.SaveTurnCheckpoint(ctx, cp.WriterID, cp, messageProgress(3, ref.End, "later"))
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		header   string
		from, to int
	}{
		{"bytes=65535-65539", 65535, 65540}, {"bytes=-7", len(text) - 7, len(text)}, {"bytes=1199999-", len(text) - 1, len(text)},
	} {
		w := httptest.NewRecorder()
		r := req(path)
		r.Header.Set("Range", test.header)
		if err := h.readSource(w, r); err != nil || w.Code != 206 || w.Body.String() != text[test.from:test.to] || w.Header().Get("Content-Range") != fmt.Sprintf("bytes %d-%d/%d", test.from, test.to-1, len(text)) {
			t.Fatal(test.header, w.Code, err)
		}
	}
	w = httptest.NewRecorder()
	if err := h.readSource(w, req(path)); err != nil || w.Code != 200 || w.Body.String() != text {
		t.Fatal("changed pinned end", err, w.Body.Len())
	}
	other, _, _, err := st.CreateSession(ctx, agentOf(ctx).ID, uuid.New(), nil, 0, nil, store.Person{}, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, fn := range []func(http.ResponseWriter, *http.Request) error{h.readSource, h.moreItems, h.listTurns} {
		r := req(path + "&revision=1&turn=" + turn.ID.String())
		r.SetPathValue("session", other.ID.String())
		if err := fn(httptest.NewRecorder(), r); !errors.Is(err, errNotFound) && !errors.Is(err, store.ErrNotFound) {
			t.Fatal("unrelated session", err)
		}
	}
	for _, kind := range []string{"revoke", "cancel"} {
		t.Run(kind, func(t *testing.T) {
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			response := httptest.NewRecorder()
			defer func() {
				if v := recover(); v != http.ErrAbortHandler || response.Body.Len() != 1<<20 {
					t.Fatalf("transfer after %s: %v, %d bytes", kind, v, response.Body.Len())
				}
				h.callers.People = nil
			}()
			err := h.readSource(firstBatch{response, func() {
				if kind == "revoke" {
					h.callers.People = &auth.People{}
				} else {
					cancel()
				}
			}}, req(path).WithContext(ctx))
			t.Fatal("transfer finished", err)
		})
	}
	if _, err := st.FinishTurnRecord(ctx, cp.WriterID, cp, nil, store.Outcome{StopReason: "end_turn"}); err != nil {
		t.Fatal(err)
	}
	t.Run("delete during response", func(t *testing.T) {
		response := httptest.NewRecorder()
		defer func() {
			if v := recover(); v != http.ErrAbortHandler || response.Body.Len() != 1<<20 {
				t.Errorf("read past session deletion: %v, %d bytes", v, response.Body.Len())
			}
		}()
		err := h.readSource(firstBatch{response, func() {
			if _, err := st.EndSession(ctx, turn.SessionID, ""); err != nil {
				t.Fatal(err)
			}
			if err := st.DeleteSession(ctx, turn.SessionID); err != nil {
				t.Fatal(err)
			}
		}}, req(path))
		t.Fatal("transfer finished", err)
	})
}

func TestSourceRange(t *testing.T) {
	for _, value := range []string{"bytes=3-2", "items=0-2", "bytes=-0", "bytes=1-2,4-5", "bytes=8-", "bytes=1-99999999999999999999", "bytes=-"} {
		if _, _, ok := sourceRange(value, 8); ok {
			t.Fatal(value)
		}
	}
}
