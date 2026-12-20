package client

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/oauth2"

	v1 "aviary/api/v1"
	"aviary/cli/internal/client/idptest"
)

// readableByOwner fails the test unless only the owner may read the file.
func readableByOwner(t *testing.T, file string) {
	t.Helper()
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("%s has the permissions %v, want 0600", file, info.Mode().Perm())
	}
}

// A request carries the token in the file, which the refresh token next to
// it renews before it expires, and once when the API refuses it. The retry
// sends the request's body again.
func TestBearerRenews(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	provider := idptest.New(t, true)
	file := filepath.Join(t.TempDir(), "token")
	expired := provider.Token()
	if err := saveToken(file, &oauth2.Token{AccessToken: expired, RefreshToken: provider.RefreshToken()}, idptest.ClientID, provider.URL+"/token"); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var sent []string
	refused := ""
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		sent = append(sent, token)
		if token == refused {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.Copy(w, r.Body)
	}))
	defer api.Close()
	c := New(api.URL, &http.Client{Transport: &Bearer{File: file, Next: http.DefaultTransport}})
	last := func() string {
		mu.Lock()
		defer mu.Unlock()
		return sent[len(sent)-1]
	}

	var echoed map[string]string
	if err := c.do(ctx, http.MethodPost, "/", map[string]string{"said": "hi"}, &echoed); err != nil {
		t.Fatal(err)
	}
	first := provider.Token()
	if kept, _ := readToken(file); last() != first || kept != first || first == expired || provider.Refreshed() != 1 {
		t.Errorf("the request with an expired token sent %q, and the file has %q, want the renewed token", last(), kept)
	}
	readableByOwner(t, file)
	readableByOwner(t, RefreshFile(file))

	mu.Lock()
	refused = first
	mu.Unlock()
	echoed = nil
	if err := c.do(ctx, http.MethodPost, "/", map[string]string{"said": "again"}, &echoed); err != nil || echoed["said"] != "again" {
		t.Fatalf("a request whose token the API refuses = %v, %v, want it sent again", echoed, err)
	}
	if second := provider.Token(); last() != second || second == first || provider.Refreshed() != 2 {
		t.Errorf("the request sent %q again, want a renewed token", last())
	}

	// Without a refresh token, the refusal stands.
	if err := os.Remove(RefreshFile(file)); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	refused = provider.Token()
	mu.Unlock()
	var refusal *Error
	if err := c.do(ctx, http.MethodGet, "/", nil, nil); !errors.As(err, &refusal) || refusal.Status != http.StatusUnauthorized || provider.Refreshed() != 2 {
		t.Errorf("a refused token without a refresh token = %v", err)
	}

	// A file that does not exist is an error, unless it is optional.
	missing := filepath.Join(t.TempDir(), "token")
	if err := New(api.URL, &http.Client{Transport: &Bearer{File: missing, Next: http.DefaultTransport}}).do(ctx, http.MethodGet, "/", nil, nil); err == nil ||
		!strings.Contains(err.Error(), "read the token") {
		t.Errorf("a request without the token file = %v, want an error", err)
	}
	if err := New(api.URL, &http.Client{Transport: &Bearer{File: missing, Optional: true, Next: http.DefaultTransport}}).do(ctx, http.MethodGet, "/", nil, nil); err != nil || last() != "" {
		t.Errorf("a request without the optional token file = %v, sent %q, want no token", err, last())
	}
}

// With the provider's device authorization endpoint, SignIn shows the page
// and the code, and keeps the token and its refresh token.
func TestSignInWithACode(t *testing.T) {
	t.Parallel()
	provider := idptest.New(t, true)
	file := filepath.Join(t.TempDir(), "aviary", "token")
	var out bytes.Buffer
	client := v1.AuthClient{Issuer: provider.URL, ClientID: idptest.ClientID, Scopes: []string{"openid", "offline_access"}}
	if err := SignIn(context.Background(), client, file, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "WDJB-MJHT") || !strings.Contains(out.String(), provider.URL+"/device?user_code=WDJB-MJHT") {
		t.Errorf("SignIn showed %q, want the page and the code", out.String())
	}
	token, err := readToken(file)
	if err != nil || token != provider.Token() {
		t.Errorf("the token file has %q, %v, want the provider's token", token, err)
	} else {
		provider.Lifetime += time.Hour
		if provider.Token() != token {
			t.Error("changing the lifetime of future tokens changed the token already issued")
		}
	}
	kept, err := readRefresh(file)
	if err != nil || kept != (refresh{ClientID: idptest.ClientID, TokenURL: provider.URL + "/token", RefreshToken: provider.RefreshToken()}) {
		t.Errorf("the refresh token = %+v, %v", kept, err)
	}
	readableByOwner(t, file)
	readableByOwner(t, RefreshFile(file))
	if err := DeleteToken(file); err != nil {
		t.Fatal(err)
	}
	for _, each := range []string{file, RefreshFile(file)} {
		if _, err := os.Stat(each); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is left after DeleteToken: %v", each, err)
		}
	}
	if err := DeleteToken(file); err != nil {
		t.Errorf("DeleteToken of no files = %v", err)
	}
}

// lockedBuffer is a buffer that one goroutine writes while another reads.
type lockedBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.String()
}

// Without a device authorization endpoint, SignIn shows a page that comes
// back to this machine with a code, which it takes with PKCE.
func TestSignInInABrowser(t *testing.T) {
	t.Parallel()
	provider := idptest.New(t, false)
	file := filepath.Join(t.TempDir(), "token")
	var out lockedBuffer
	signed := make(chan error, 1)
	go func() {
		signed <- SignIn(context.Background(), v1.AuthClient{Issuer: provider.URL, ClientID: idptest.ClientID}, file, &out)
	}()
	page := signInPage(t, &out, provider.URL)
	// The browser opens the page, and goes back with the code.
	response, err := http.Get(page)
	if err != nil {
		t.Fatal(err)
	}
	shown, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusOK || !strings.Contains(string(shown), "Signed in") {
		t.Errorf("the page that the browser came back to: %d %q", response.StatusCode, shown)
	}
	if err := <-signed; err != nil {
		t.Fatal(err)
	}
	if token, err := readToken(file); err != nil || token != provider.Token() {
		t.Errorf("the token file has %q, %v, want the provider's token", token, err)
	} else {
		provider.Lifetime += time.Hour
		if provider.Token() != token {
			t.Error("changing the lifetime of future tokens changed the token already issued")
		}
	}
}

func signInPage(t *testing.T, out *lockedBuffer, issuer string) string {
	t.Helper()
	var page string
	for deadline := time.Now().Add(10 * time.Second); page == ""; time.Sleep(10 * time.Millisecond) {
		for line := range strings.Lines(out.String()) {
			if line = strings.TrimSpace(line); strings.HasPrefix(line, issuer+"/authorize?") {
				page = line
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("SignIn showed %q, want a page to open", out.String())
		}
	}
	return page
}

func TestBrowserCallback(t *testing.T) {
	for _, result := range []string{"denied", "cancelled"} {
		t.Run(result, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			const issuer = "https://issuer.example.com"
			config := &oauth2.Config{Endpoint: oauth2.Endpoint{AuthURL: issuer + "/authorize"}}
			var out lockedBuffer
			signed := make(chan error, 1)
			go func() {
				_, err := inBrowser(ctx, config, &out)
				signed <- err
			}()
			page, err := url.Parse(signInPage(t, &out, issuer))
			if err != nil {
				t.Fatal(err)
			}
			callback := page.Query().Get("redirect_uri")
			if result == "cancelled" {
				cancel()
				if err := <-signed; !errors.Is(err, context.Canceled) {
					t.Fatalf("cancel sign-in: %v", err)
				}
				if r, err := http.Get(callback); err == nil {
					r.Body.Close()
					t.Fatal("callback server still listening")
				}
				return
			}

			for _, state := range []string{"wrong", page.Query().Get("state")} {
				r, err := http.Get(callback + "?error=access_denied&state=" + url.QueryEscape(state))
				if err != nil {
					t.Fatal(err)
				}
				body, err := io.ReadAll(r.Body)
				r.Body.Close()
				want := http.StatusForbidden
				if state == "wrong" {
					want = http.StatusBadRequest
				}
				if err != nil || r.StatusCode != want || want == http.StatusForbidden && !strings.Contains(string(body), "sign-in failed") {
					t.Fatalf("callback: %d %q, %v", r.StatusCode, body, err)
				}
			}
			if err := <-signed; err == nil || !strings.Contains(err.Error(), "access_denied") {
				t.Fatalf("sign-in: %v", err)
			}
		})
	}
}
