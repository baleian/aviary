package tui

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"

	v1 "aviary/api/v1"
	"aviary/cli/internal/client"
)

func TestSourceScreen(t *testing.T) {
	text := strings.Repeat("x", 16383) + "🌙"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start, end := 0, 16384
		if r.Header.Get("Range") == "bytes=16383-16386" {
			start, end = 16383, len(text)
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end-1, len(text)))
		w.WriteHeader(206)
		fmt.Fprint(w, text[start:end])
	}))
	defer server.Close()
	ref := v1.Excerpt{Source: v1.Source{TurnID: "t", Item: 34, Field: "text", Generation: 1, End: int64(len(text))}, Format: "utf8"}
	s := &sourceScreen{ctx: t.Context(), api: client.New(server.URL, server.Client()), session: "s", scroll: viewport.New(), choices: []reading{{seq: 2, after: 32}}}
	s.view(80, 10)
	s.update(sourceRead{text: "final items", page: v1.ItemPage{Excerpts: []v1.Excerpt{ref}}})
	if len(s.choices) != 2 || s.update(pressOf("enter")) != nil {
		t.Fatal("read past the last page")
	}
	s.update(pressOf("tab"))
	s.update(tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})
	if !strings.Contains(s.view(80, 10), "final items") || s.update(pressOf("enter")) != nil {
		t.Fatal("lost the last page on return", s.view(80, 10))
	}
	s.update(pressOf("tab"))
	first := s.read(s.choices[s.at], 0)
	last := s.read(s.choices[s.at], first.offset)
	if first.err != nil || last.err != nil || last.offset != ref.End || last.text != "🌙" || first.text+last.text != text {
		t.Fatal(first.err, last.err, first.offset, last.offset)
	}
}
