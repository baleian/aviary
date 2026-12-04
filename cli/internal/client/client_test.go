package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	v1 "aviary/api/v1"
)

func TestFind(t *testing.T) {
	agents := []v1.Agent{
		{ID: "01a2-aaaa", Name: "reviewer"},
		{ID: "01a2-bbbb", Name: "writer"},
		{ID: "01a3-cccc", Name: "writer"},
		{ID: "01a4-dddd", Name: "01a2"},
	}
	id := func(a v1.Agent) string { return a.ID }
	name := func(a v1.Agent) string { return a.Name }
	for ref, want := range map[string]string{
		"01a2-bbbb": "01a2-bbbb",
		"01a3":      "01a3-cccc",
		"reviewer":  "01a2-aaaa",
		"01a4-dd":   "01a4-dddd",
	} {
		if got, err := Find(agents, ref, "agent", id, name); err != nil || got != want {
			t.Errorf("Find(%q) = %q, %v, want %q", ref, got, err, want)
		}
	}
	for ref, why := range map[string]string{
		"writer":  "more than one",
		"01a2":    "more than one",
		"nobody":  "no agent",
		"01a2-cc": "no agent",
	} {
		if got, err := Find(agents, ref, "agent", id, name); err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("Find(%q) = %q, %v, want an error that says %q", ref, got, err, why)
		}
	}
}

func TestRefusals(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/agents/missing" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			w.Write([]byte(`{"code": "not_found", "message": "no such resource"}`))
			return
		}
		if r.Header.Get("Content-Type") != "application/json" {
			w.WriteHeader(http.StatusUnsupportedMediaType)
			return
		}
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer server.Close()
	api := New(server.URL+"/", server.Client())

	_, err := api.Agent(context.Background(), "missing")
	if !NotFound(err) || err.Error() != "no such resource" {
		t.Errorf("Agent of a missing agent: %v", err)
	}
	_, err = api.CreateAgent(context.Background(), v1.Agent{Name: "a"})
	if refusal, ok := err.(*Error); !ok || refusal.Status != http.StatusBadGateway || err.Error() != "Bad Gateway" {
		t.Errorf("CreateAgent behind a proxy that fails: %v", err)
	}
}

func TestServer(t *testing.T) {
	for _, test := range []struct{ flag, environment, want string }{
		{"", "", ""},
		{"https://aviary.example.com/", "http://other.example.com", "https://aviary.example.com"},
		{"", "http://127.0.0.1:8080", "http://127.0.0.1:8080"},
	} {
		if got, err := Server(test.flag, test.environment); err != nil || got != test.want {
			t.Errorf("Server(%q, %q) = %q, %v, want %q", test.flag, test.environment, got, err, test.want)
		}
	}
	if _, err := Server("aviary.example.com", ""); err == nil {
		t.Error("Server took an address without a scheme")
	}
}
