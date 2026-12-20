// Package idptest serves an identity provider for tests of signing in: its
// discovery document, the device authorization grant, the authorization
// code flow with PKCE, and refresh tokens, for the public client
// aviary-cli. Its access tokens are JWTs that it does not sign.
package idptest

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"
)

// ClientID is the client that the provider takes.
const ClientID = "aviary-cli"

// Provider is an identity provider at URL, whose server stops when the test
// ends.
type Provider struct {
	URL string
	// Lifetime is how long the access tokens that it gives last.
	Lifetime time.Duration

	mu sync.Mutex
	// challenges are the PKCE challenges of the codes that it gave.
	challenges map[string]string
	access     string
	given      int
	refreshed  int
}

// New returns a provider that takes device codes if device is true, and
// whose tokens last an hour.
func New(t *testing.T, device bool) *Provider {
	t.Helper()
	p := &Provider{Lifetime: time.Hour, challenges: map[string]string{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		discovered := map[string]any{
			"issuer": p.URL, "authorization_endpoint": p.URL + "/authorize", "token_endpoint": p.URL + "/token",
			"jwks_uri": p.URL + "/keys", "response_types_supported": []string{"code"},
			"subject_types_supported": []string{"public"}, "id_token_signing_alg_values_supported": []string{"RS256"},
		}
		if device {
			discovered["device_authorization_endpoint"] = p.URL + "/device"
		}
		answer(w, http.StatusOK, discovered)
	})
	mux.HandleFunc("POST /device", func(w http.ResponseWriter, r *http.Request) {
		if r.PostFormValue("client_id") != ClientID {
			answer(w, http.StatusUnauthorized, map[string]string{"error": "invalid_client"})
			return
		}
		answer(w, http.StatusOK, map[string]any{
			"device_code": "a-device-code", "user_code": "WDJB-MJHT", "verification_uri": p.URL + "/device",
			"verification_uri_complete": p.URL + "/device?user_code=WDJB-MJHT", "expires_in": 60, "interval": 1,
		})
	})
	// The person signs in at once, and the browser goes back with a code.
	mux.HandleFunc("GET /authorize", func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if query.Get("client_id") != ClientID || query.Get("code_challenge_method") != "S256" {
			http.Error(w, "not a public client with PKCE", http.StatusBadRequest)
			return
		}
		p.mu.Lock()
		code := fmt.Sprintf("code-%d", len(p.challenges))
		p.challenges[code] = query.Get("code_challenge")
		p.mu.Unlock()
		back, err := url.Parse(query.Get("redirect_uri"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		back.RawQuery = url.Values{"code": {code}, "state": {query.Get("state")}}.Encode()
		http.Redirect(w, r, back.String(), http.StatusFound)
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		if r.PostFormValue("client_id") != ClientID {
			answer(w, http.StatusUnauthorized, map[string]string{"error": "invalid_client"})
			return
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		switch r.PostFormValue("grant_type") {
		case "urn:ietf:params:oauth:grant-type:device_code":
			if r.PostFormValue("device_code") != "a-device-code" {
				answer(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
				return
			}
		case "authorization_code":
			challenge, found := p.challenges[r.PostFormValue("code")]
			sum := sha256.Sum256([]byte(r.PostFormValue("code_verifier")))
			if !found || base64.RawURLEncoding.EncodeToString(sum[:]) != challenge {
				answer(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
				return
			}
			delete(p.challenges, r.PostFormValue("code"))
		case "refresh_token":
			if r.PostFormValue("refresh_token") != fmt.Sprintf("refresh-%d", p.given) {
				answer(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
				return
			}
			p.refreshed++
		default:
			answer(w, http.StatusBadRequest, map[string]string{"error": "unsupported_grant_type"})
			return
		}
		p.given++
		p.access = p.token(p.given)
		answer(w, http.StatusOK, map[string]any{
			"access_token": p.access, "token_type": "Bearer", "expires_in": int(p.Lifetime.Seconds()),
			"refresh_token": fmt.Sprintf("refresh-%d", p.given),
		})
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	p.URL = server.URL
	p.access = p.token(0)
	return p
}

// Token returns the access token that the provider gave last, or an
// expired one before it gave any.
func (p *Provider) Token() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.access
}

// RefreshToken returns the refresh token that goes with Token.
func (p *Provider) RefreshToken() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return fmt.Sprintf("refresh-%d", p.given)
}

// Refreshed returns how many times a refresh token renewed a token.
func (p *Provider) Refreshed() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.refreshed
}

// token returns the nth access token, which expires after Lifetime, or the
// 0th, which has expired.
func (p *Provider) token(n int) string {
	expires := time.Now().Add(p.Lifetime)
	if n == 0 {
		expires = time.Now().Add(-time.Minute)
	}
	claims, _ := json.Marshal(map[string]any{"iss": p.URL, "sub": "ada", "n": n, "exp": expires.Unix()})
	encode := base64.RawURLEncoding.EncodeToString
	return encode([]byte(`{"alg":"none"}`)) + "." + encode(claims) + ".unsigned"
}

func answer(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(body)
}
