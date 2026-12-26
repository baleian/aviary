package auth

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
)

// Issuer is an identity provider whose tokens people and services call the
// API with.
type Issuer struct {
	// URL is where the issuer publishes its discovery document, and names
	// the issuer in its tokens.
	URL string `json:"url"`
	// Audiences, if any, are the audiences of which a token must name one.
	// Without them, a token of any audience is taken.
	Audiences []string `json:"audiences,omitempty"`
	// CABundle, if not empty, holds the certificates in PEM that sign the
	// issuer's, in place of the public authorities.
	CABundle string `json:"caBundle,omitempty"`
}

// Rule matches a caller whose token has the claim with one of the values. The
// claim is named as in the token, or by its dotted path if it is nested, such
// as realm_access.roles, and is a string or a list of strings.
type Rule struct {
	Claim  string   `json:"claim"`
	Values []string `json:"values"`
}

// Roles are the rules that match the editors and the members of a space.
// Members talk to the space's agents, and editors also register its agents,
// model providers and MCP servers.
type Roles struct {
	Editors []Rule `json:"editors,omitempty"`
	Members []Rule `json:"members,omitempty"`
}

// Caller is a person or a service that calls the API with a token of one of
// the installation's issuers: Token, from Issued, which is zero if the token
// does not tell, until Expiry.
type Caller struct {
	Issuer, Subject string
	Token           string
	Issued, Expiry  time.Time
	claims          map[string]any
}

// IssuedBefore reports whether the caller's token was issued before the
// other's, as far as both tell.
func (c Caller) IssuedBefore(other Caller) bool {
	return !c.Issued.IsZero() && c.Issued.Before(other.Issued)
}

// Matches reports whether one of the rules matches the caller.
func (c Caller) Matches(rules []Rule) bool {
	for _, rule := range rules {
		for _, value := range c.strings(rule.Claim) {
			if slices.Contains(rule.Values, value) {
				return true
			}
		}
	}
	return false
}

// Name returns the caller's name as the claim tells it, named as a rule
// names one, or "" if the claim holds no string.
func (c Caller) Name(claim string) string {
	if values := c.strings(claim); len(values) > 0 {
		return values[0]
	}
	return ""
}

// strings returns the values of the claim that are strings.
func (c Caller) strings(name string) []string {
	var value any = c.claims
	if found, ok := c.claims[name]; ok {
		value = found
	} else {
		for _, step := range strings.Split(name, ".") {
			inside, _ := value.(map[string]any)
			value = inside[step]
		}
	}
	switch value := value.(type) {
	case string:
		return []string{value}
	case []any:
		var all []string
		for _, one := range value {
			if one, ok := one.(string); ok {
				all = append(all, one)
			}
		}
		return all
	}
	return nil
}

// People checks the tokens with which people and services call the API.
type People struct {
	issuers map[string]*issuer
}

type issuer struct {
	Issuer
	client *http.Client

	mu       sync.Mutex
	verifier *oidc.IDTokenVerifier
}

// NewPeople returns the checker of the issuers' tokens.
func NewPeople(issuers []Issuer) (*People, error) {
	if len(issuers) == 0 {
		return nil, errors.New("no issuers")
	}
	p := &People{issuers: map[string]*issuer{}}
	for _, given := range issuers {
		at, err := url.Parse(given.URL)
		if err != nil || (at.Scheme != "https" && at.Scheme != "http") || at.Host == "" || at.RawQuery != "" || at.Fragment != "" {
			return nil, fmt.Errorf("issuer %q is not an http or https URL", given.URL)
		}
		if _, taken := p.issuers[given.URL]; taken {
			return nil, fmt.Errorf("issuer %s is given twice", given.URL)
		}
		transport := http.DefaultTransport.(*http.Transport).Clone()
		if given.CABundle != "" {
			roots := x509.NewCertPool()
			if !roots.AppendCertsFromPEM([]byte(given.CABundle)) {
				return nil, fmt.Errorf("the caBundle of issuer %s has no certificate", given.URL)
			}
			transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}
		}
		p.issuers[given.URL] = &issuer{Issuer: given, client: &http.Client{Timeout: 10 * time.Second, Transport: transport}}
	}
	return p, nil
}

// Issuers returns the issuers.
func (p *People) Issuers() []Issuer {
	all := make([]Issuer, 0, len(p.issuers))
	for _, is := range p.issuers {
		all = append(all, is.Issuer)
	}
	slices.SortFunc(all, func(a, b Issuer) int { return strings.Compare(a.URL, b.URL) })
	return all
}

// Caller returns whom the token is for, if one of the issuers signed it, it
// has not expired, and it names one of the issuer's audiences if the issuer
// has any.
func (p *People) Caller(ctx context.Context, token string) (Caller, error) {
	named, err := issuerOf(token)
	if err != nil {
		return Caller{}, err
	}
	is, found := p.issuers[named]
	if !found {
		return Caller{}, fmt.Errorf("the token's issuer %q is not one of the installation's", named)
	}
	verifier, err := is.verifierFor(ctx)
	if err != nil {
		return Caller{}, err
	}
	verified, err := verifier.Verify(ctx, token)
	if err != nil {
		return Caller{}, err
	}
	if len(is.Audiences) > 0 && !slices.ContainsFunc(verified.Audience, func(audience string) bool { return slices.Contains(is.Audiences, audience) }) {
		return Caller{}, fmt.Errorf("the token is for %v, none of which the issuer's audiences are", verified.Audience)
	}
	var claims map[string]any
	if err := verified.Claims(&claims); err != nil {
		return Caller{}, err
	}
	if verified.Subject == "" {
		return Caller{}, errors.New("the token has no subject")
	}
	return Caller{Issuer: verified.Issuer, Subject: verified.Subject, Token: token, Issued: verified.IssuedAt, Expiry: verified.Expiry, claims: claims}, nil
}

// verifierFor returns the issuer's verifier, which it makes from the issuer's
// discovery document when it first needs it. A failure is not kept, so that
// the next token tries again.
func (is *issuer) verifierFor(ctx context.Context) (*oidc.IDTokenVerifier, error) {
	is.mu.Lock()
	defer is.mu.Unlock()
	if is.verifier != nil {
		return is.verifier, nil
	}
	// The keys are fetched with the context of the first token, so they must
	// outlive its request.
	discovering := oidc.ClientContext(context.WithoutCancel(ctx), is.client)
	provider, err := oidc.NewProvider(discovering, is.URL)
	if err != nil {
		return nil, fmt.Errorf("discover issuer %s: %w", is.URL, err)
	}
	is.verifier = provider.Verifier(&oidc.Config{SkipClientIDCheck: true})
	return is.verifier, nil
}

// issuerOf returns the issuer that the token names, before the token is
// verified, which tells which issuer verifies it.
func issuerOf(token string) (string, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", errors.New("the token is not a JWT")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", errors.New("the token is not a JWT")
	}
	var claims struct {
		Issuer string `json:"iss"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil || claims.Issuer == "" {
		return "", errors.New("the token names no issuer")
	}
	return claims.Issuer, nil
}
