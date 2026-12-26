package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/auth"
	"aviary/supervisor/internal/events/memory"
	"aviary/supervisor/internal/metrics"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
	"aviary/supervisor/internal/turnrecord"
)

type firstBatch struct {
	*httptest.ResponseRecorder
	after func()
}

func (w firstBatch) Write(data []byte) (int, error) {
	n, err := w.ResponseRecorder.Write(data)
	if w.Body.Len() >= bodyStart {
		w.after()
	}
	return n, err
}

func bodyRequest(ctx context.Context, turn store.Turn, id string, end int64, more string) *http.Request {
	r := httptest.NewRequestWithContext(ctx, "GET", fmt.Sprintf("/?end=%d%s", end, more), nil)
	r.SetPathValue("session", turn.SessionID.String())
	r.SetPathValue("turn", turn.ID.String())
	r.SetPathValue("body", id)
	return r
}

func TestBodyTransfer(t *testing.T) {
	t.Parallel()
	ctx, st, turn, cp := recordedTurnIn(t, storetest.New(t))
	h := answerHandler(st, memory.New())
	h.admission = newAdmission(1<<20, metrics.New(nil))
	text := strings.Repeat("🐾", 300000)
	cp, err := st.SaveTurnCheckpoint(ctx, cp.WriterID, cp, messageProgress(1, "", text))
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	var page v1.Turns
	listed := bodyRequest(ctx, turn, "", 0, "&turn="+turn.ID.String())
	if err := h.listTurns(w, listed); err != nil || json.Unmarshal(w.Body.Bytes(), &page) != nil || len(page.Turns) != 1 || len(page.Turns[0].Excerpts) != 1 {
		t.Fatal(err, w.Body.Len())
	}
	ref := page.Turns[0].Excerpts[0]
	if ref != sourceOf(turn, len(text)) || ref != page.Turns[0].Sources[0] {
		t.Fatal(ref)
	}
	req := func() *http.Request { return bodyRequest(ctx, turn, ref.ID, ref.End, "") }
	// The message goes on, which leaves these bytes as they are.
	cp, err = st.SaveTurnCheckpoint(ctx, cp.WriterID, cp, messageProgress(3, text, "later"))
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		header   string
		from, to int
	}{
		{"bytes=65535-65539", 65535, 65540}, {"bytes=-7", len(text) - 7, len(text)}, {"bytes=1199999-", len(text) - 1, len(text)}, {"bytes=3-", 3, len(text)},
	} {
		w := httptest.NewRecorder()
		r := req()
		r.Header.Set("Range", test.header)
		if err := h.readTurnBody(w, r); err != nil || w.Code != 206 || w.Body.String() != text[test.from:test.to] || w.Header().Get("Content-Range") != fmt.Sprintf("bytes %d-%d/%d", test.from, test.to-1, len(text)) {
			t.Fatal(test.header, w.Code, w.Body.Len(), err)
		}
	}
	for _, header := range []string{"bytes=1200000-", "bytes=5-1", "lines=1-"} {
		w := httptest.NewRecorder()
		r := req()
		r.Header.Set("Range", header)
		if err := h.readTurnBody(w, r); !errors.Is(err, errNoSuchRange) || w.Body.Len() > 0 {
			t.Errorf("%s: %v, %d bytes", header, err, w.Body.Len())
		}
	}
	w = httptest.NewRecorder()
	if err := h.readTurnBody(w, req()); err != nil || w.Code != 200 || w.Body.String() != text {
		t.Fatal("changed pinned end", err, w.Body.Len())
	}
	// There is not as much of it. That is told before anything is sent.
	w = httptest.NewRecorder()
	if err := h.readTurnBody(w, bodyRequest(ctx, turn, ref.ID, 2*ref.End, "")); !errors.Is(err, errBodyGone) || w.Body.Len() > 0 {
		t.Fatal("read past the end", err, w.Body.Len())
	}
	other, _, _, err := st.CreateSession(ctx, agentOf(ctx).ID, uuid.New(), nil, 0, nil, store.Person{}, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, fn := range []func(http.ResponseWriter, *http.Request) error{h.readTurnBody, h.moreItems, h.listTurns} {
		r := bodyRequest(ctx, turn, ref.ID, ref.End, "&revision=1&turn="+turn.ID.String())
		r.SetPathValue("session", other.ID.String())
		if err := fn(httptest.NewRecorder(), r); !errors.Is(err, errNotFound) && !errors.Is(err, store.ErrNotFound) {
			t.Fatal("unrelated session", err)
		}
	}
	const read = bodyStart
	for _, kind := range []string{"revoke", "cancel"} {
		t.Run(kind, func(t *testing.T) {
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			response := httptest.NewRecorder()
			defer func() {
				if v := recover(); v != http.ErrAbortHandler || response.Body.Len() != read {
					t.Fatalf("transfer after %s: %v, %d bytes", kind, v, response.Body.Len())
				}
				h.callers.People = nil
			}()
			err := h.readTurnBody(firstBatch{response, func() {
				if kind == "revoke" {
					h.callers.People = &auth.People{}
				} else {
					cancel()
				}
			}}, req().WithContext(ctx))
			t.Fatal("transfer finished", err)
		})
	}
	if _, err := st.FinishTurnRecord(ctx, cp.WriterID, cp, nil, store.Outcome{StopReason: "end_turn"}); err != nil {
		t.Fatal(err)
	}
	t.Run("delete during response", func(t *testing.T) {
		response := httptest.NewRecorder()
		defer func() {
			if v := recover(); v != http.ErrAbortHandler || response.Body.Len() != read {
				t.Errorf("read past session deletion: %v, %d bytes", v, response.Body.Len())
			}
		}()
		err := h.readTurnBody(firstBatch{response, func() {
			if _, err := st.EndSession(ctx, turn.SessionID, ""); err != nil {
				t.Fatal(err)
			}
			if err := st.DeleteSession(ctx, turn.SessionID); err != nil {
				t.Fatal(err)
			}
		}}, req())
		t.Fatal("transfer finished", err)
	})
}

// inLines breaks the text as many encoders do.
func inLines(text string, length int, end string) string {
	var lines []string
	for line := range slices.Chunk([]byte(text), length) {
		lines = append(lines, string(line))
	}
	return strings.Join(lines, end)
}

// The bytes of a file come as they are, whichever part of them is asked for,
// and also if the base64 is on lines.
func TestBodyDecoded(t *testing.T) {
	t.Parallel()
	ctx, st, turn, cp := recordedTurnIn(t, storetest.New(t))
	h := answerHandler(st, memory.New())
	h.admission = newAdmission(1<<20, metrics.New(nil))
	const whole, refused, broken = "whole", "refused", "broken off"
	var files []struct{ want, text string }
	add := func(want string, texts ...string) {
		for _, text := range texts {
			files = append(files, struct{ want, text string }{want, text})
		}
	}
	for _, size := range []int{1, 2, 3, 4, 57, 58, 114, 100_000, 100_001, 1<<20 + 5} {
		text := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte("robin\x00\xff"), size/7+1)[:size])
		add(whole, text, text+"\n", inLines(text, 76, "\n"), inLines(text, 60, "\n")+"\n", inLines(text, 64, "\r\n")+"\r\n")
	}
	long := strings.Repeat("robin+bird/s", 10_000)
	add(refused, "iVBO!Rw0", "iVBOR", "AA==AAAA", "====", "\n", "\nAAAA", "AAAA AAA", long[:119_998]+"\n", inLines(long, 75, "\n"))
	add(broken, long+"?AAA"+"AAAA")
	// Where the lines are not all of one length, any of these will do. Other
	// bytes than those of the file will not.
	add("", "AAAA\nAAAAAAAA\nAAAA", long[:76]+"\n"+long[76:], long+"\n"+long, inLines(long, 76, "\n")+long[:8]+"\n"+long,
		inLines(long, 76, "\n")+"\n"+inLines(long, 4, "\n"), inLines(long, 4, "\n")+"\n"+inLines(long, 76, "\n"), inLines(long, 76, "\n")+"\n\n\n"+long)
	progress := messageProgress(1, "", "files")
	for n, file := range files {
		progress.Bodies = append(progress.Bodies, turnrecord.Body{ID: fmt.Sprint(n), Data: []byte(file.text)})
	}
	if _, err := st.SaveTurnCheckpoint(ctx, cp.WriterID, cp, progress); err != nil {
		t.Fatal(err)
	}
	read := func(id string, end int, header string) (w *httptest.ResponseRecorder, err error) {
		w = httptest.NewRecorder()
		r := bodyRequest(ctx, turn, id, int64(end), "&decode=base64")
		if header != "" {
			r.Header.Set("Range", header)
		}
		defer func() {
			if v := recover(); v != nil {
				err = v.(error)
			}
		}()
		return w, h.readTurnBody(w, r)
	}
	for n, file := range files {
		id := fmt.Sprint(n)
		w, err := read(id, len(file.text), "")
		data, wrong := base64.StdEncoding.DecodeString(file.text)
		got := whole
		switch {
		case errors.Is(err, errNotBase64) && w.Body.Len() == 0:
			got = refused
		case err == http.ErrAbortHandler:
			got = broken
		case err != nil || wrong != nil || w.Code != 200 || !bytes.Equal(w.Body.Bytes(), data) || w.Header().Get("Content-Length") != fmt.Sprint(len(data)):
			t.Errorf("%.90q of %d characters: %d other bytes, %v", file.text, len(file.text), w.Body.Len(), err)
			continue
		}
		if file.want != "" && got != file.want {
			t.Errorf("%.90q of %d characters is %s, want %s", file.text, len(file.text), got, file.want)
		}
		if file.want != whole {
			continue
		}
		for _, start := range []int{0, 1, 2, 3, 4, 44, 45, 46, 56, 57, len(data) - 1} {
			for _, end := range []int{start + 1, start + 58, len(data)} {
				if start >= len(data) || end > len(data) {
					continue
				}
				w, err := read(id, len(file.text), fmt.Sprintf("bytes=%d-%d", start, end-1))
				if err != nil || w.Code != 206 || !bytes.Equal(w.Body.Bytes(), data[start:end]) {
					t.Fatalf("bytes %d to %d of %d in %.90q: %d bytes, %v", start, end, len(data), file.text, w.Body.Len(), err)
				}
			}
		}
	}
	for _, gone := range []struct {
		id  string
		end int
	}{{"0", 8}, {"999", 4}, {"0", 2 << 20}} {
		if w, err := read(gone.id, gone.end, ""); !errors.Is(err, errBodyGone) || w.Body.Len() != 0 {
			t.Errorf("read %+v: %v", gone, err)
		}
	}
	for _, query := range []string{"&end=0", "", "&decode=gzip"} {
		r := bodyRequest(ctx, turn, "1", 0, "")
		r.URL.RawQuery = strings.TrimPrefix(query, "&")
		if err := h.readTurnBody(httptest.NewRecorder(), r); err == nil {
			t.Errorf("took %q", query)
		}
	}
}
