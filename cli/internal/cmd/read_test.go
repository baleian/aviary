package cmd

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestReadTurn(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch r.URL.Path {
		case "/v1/sessions/s/turns":
			if q.Get("before") != "8" || q.Get("limit") != "1" {
				t.Error(r.URL)
			}
			fmt.Fprint(w, `{"turns":[{"seq":7,"id":"t","revision":4,"next_item":1,"items":[{"type":"thought"}]}]}`)
		case "/v1/sessions/s/turns/t/items":
			if q.Get("after") != "1" || q.Get("revision") != "4" {
				t.Error(r.URL)
			}
			fmt.Fprint(w, `{"revision":4,"items":[{"type":"message","text":"h"}],"excerpts":[{"turn_id":"t","item":2,"field":"text","format":"utf8","generation":1,"end":5,"sha256":"2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"}]}`)
		case "/v1/sessions/s/turns/t/source":
			if q.Get("item") != "2" || q.Get("field") != "text" || q.Get("generation") != "1" || q.Get("end") != "5" {
				t.Error(r.URL)
			}
			switch r.Header.Get("Range") {
			case "":
				fmt.Fprint(w, "hello")
			case "bytes=2-4":
				w.Header().Set("Content-Range", "bytes 2-4/5")
				w.WriteHeader(206)
				fmt.Fprint(w, "llo")
			default:
				fmt.Fprint(w, "hello")
			}
		default:
			t.Error(r.URL)
		}
	}))
	defer s.Close()
	read := func(args ...string) (string, error) {
		return run(t, s.URL, append([]string{"sessions", "read", "s", "7"}, args...)...)
	}
	if out, err := read("--after", "1", "--revision", "4"); err != nil || !strings.Contains(out, `"excerpts"`) {
		t.Fatal(out, err)
	}
	if out, err := read("--item", "2", "--field", "text"); err != nil || out != "hello" {
		t.Fatal(out, err)
	}
	if out, err := read("--item", "2", "--field", "text", "--revision", "4", "--offset", "2"); err != nil || out != "llo" {
		t.Fatal(out, err)
	}
	for _, args := range [][]string{{"--after", "1"}, {"--after", "1", "--revision", "3"}, {"--field", "text", "--item", "2", "--offset", "3", "--revision", "4"}} {
		if out, err := read(args...); err == nil {
			t.Fatal("accepted stale page or wrong range", args, out)
		}
	}
}
