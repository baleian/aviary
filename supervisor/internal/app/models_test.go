package app

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/driver"
)

// A provider's models are as its endpoint lists them, by name, asked with the
// key and the headers of the provider. An endpoint that does not list them
// gets models_unlisted, which says why.
func TestAProvidersModels(t *testing.T) {
	t.Parallel()
	asked := make(chan http.Header, 1)
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			select {
			case asked <- r.Header.Clone():
			default:
			}
			_, _ = w.Write([]byte(`{"object": "list", "data": [{"id": "small"}, {"id": "big"}, {"id": "small"}]}`))
		case "/refusing/models":
			w.WriteHeader(http.StatusUnauthorized)
		default:
			_, _ = w.Write([]byte(`<html>models</html>`))
		}
	}))
	t.Cleanup(endpoint.Close)
	// The installation takes URLs at the local host, where the endpoint is.
	s := install(t, func(c *driver.Config) { c.Localhost = "host.example.com" }).supervisor()
	at := strings.Replace(endpoint.URL, "127.0.0.1", "localhost", 1)
	provider := s.create("/v1/providers", `{"name": "models", "url": "`+at+`/v1", "api_key": {"secret": {"value": "sk-1"}},
		"headers": [{"name": "x-team", "value": "a"}]}`)
	var listed v1.Models
	if status := s.request("GET", "/v1/providers/"+provider+"/models", "", &listed); status != http.StatusOK ||
		!slices.Equal(listed.Models, []string{"big", "small"}) {
		t.Errorf("the models: %d, %+v", status, listed)
	}
	select {
	case header := <-asked:
		if header.Get("Authorization") != "Bearer sk-1" || header.Get("X-Team") != "a" {
			t.Errorf("the endpoint was asked with %v", header)
		}
	default:
		t.Error("the endpoint was not asked")
	}

	for path, why := range map[string]string{
		"/refusing": "the provider answered 401 Unauthorized",
		"/html":     "the provider's answer is not a list of models",
	} {
		other := s.create("/v1/providers", `{"name": "other", "url": "`+at+path+`"}`)
		var refused v1.Error
		if status := s.request("GET", "/v1/providers/"+other+"/models", "", &refused); status != http.StatusBadGateway ||
			refused.Code != "models_unlisted" || refused.Message != why {
			t.Errorf("the models at %s: %d, %+v, want 502 models_unlisted: %s", path, status, refused, why)
		}
	}
}
