package api

import (
	"context"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/net/http/httpguts"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
)

// maxHeaderBytes limits the names and values of an endpoint's headers
// together: every request to the endpoint carries them.
const maxHeaderBytes = 8192

// reservedHeaders are the headers that an endpoint cannot have, besides
// Aviary's, the egress gateway's and MCP's: they say where a request goes or
// how it is carried.
var reservedHeaders = []string{
	"connection", "content-length", "expect", "host", "keep-alive", "proxy-authenticate", "proxy-authorization",
	"proxy-connection", "te", "trailer", "transfer-encoding", "upgrade",
}

// headerName matches the header names that an endpoint can have: the egress
// gateway names a header in a URI, which cannot have escaped characters.
var headerName = regexp.MustCompile(`^[a-z0-9._~-]+$`)

// headersOf validates the headers of a request for an endpoint in the space,
// and returns them as they are stored: with lowercase names, and values
// trimmed of spaces, in plain text, sealed for their places, which place
// names, or named in the space's secret store. most limits their number, and
// authorization allows an authorization header, for an endpoint that takes
// no key of its own. A secret that the request gives as stored keeps the
// value that the header has in had, the endpoint's current headers, if
// keeps.
func (a *api) headersOf(ctx context.Context, given []v1.Header, most int, authorization bool, had []store.Header, keeps bool,
	place func(name string) string, space string) ([]store.Header, error) {
	if len(given) > most {
		return nil, invalid(fmt.Sprintf("headers must be at most %d", most))
	}
	var headers []store.Header
	size := 0
	for i, header := range given {
		at := fmt.Sprintf("headers[%d]", i)
		name := strings.ToLower(header.Name)
		switch {
		case !httpguts.ValidHeaderFieldName(name) || !headerName.MatchString(name):
			return nil, invalid(at + ".name must be the name of an HTTP header, with only letters, digits, hyphens, dots, underscores and tildes")
		case name == "authorization" && !authorization:
			return nil, invalid(at + ".name must not be authorization: set the key in api_key")
		case slices.Contains(reservedHeaders, name) || strings.HasPrefix(name, "x-aviary-") || strings.HasPrefix(name, "x-envoy-") ||
			strings.HasPrefix(name, "mcp-"):
			return nil, invalid(at + ".name must not be " + name + ", which is reserved")
		case slices.ContainsFunc(headers, func(other store.Header) bool { return other.Name == name }):
			return nil, invalid(at + ".name must not be " + name + ", which another header has")
		}
		var kept store.Credential
		if found := slices.IndexFunc(had, func(other store.Header) bool { return other.Name == name }); found >= 0 {
			kept = had[found].Credential
		}
		value, length, err := a.credentialOf(ctx, header.Credential, at, place(name), space, kept, keeps)
		if err != nil {
			return nil, err
		}
		size += len(name) + length
		headers = append(headers, store.Header{Name: name, Credential: value})
	}
	if size > maxHeaderBytes {
		return nil, invalid(fmt.Sprintf("the names and values of headers must be at most %d bytes together", maxHeaderBytes))
	}
	return headers, nil
}

// credentialOf validates a value of a request for an endpoint in the space,
// at its place in the request, and returns it as it is stored, with the
// length of the value: in plain text, sealed for the place where it is kept,
// or named by its key in the space's secret store, which must have it. A
// secret that the request gives as stored keeps had, the value that is
// stored, if keeps.
func (a *api) credentialOf(ctx context.Context, given v1.Credential, at, place, space string, had store.Credential, keeps bool) (store.Credential, int, error) {
	switch {
	case given.Value != "" && given.Secret != nil:
		return store.Credential{}, 0, invalid(at + " must have either value or secret")
	case given.Secret != nil && given.Secret.Key != "":
		if given.Secret.Value != "" || given.Secret.Stored {
			return store.Credential{}, 0, invalid(at + ".secret must have one of value, stored and key")
		}
		if !a.secrets.Stores.Has(space) {
			return store.Credential{}, 0, invalid(at + ".secret.key names a key of the space's secret store, and the space " + space + " declares none")
		}
		value, err := a.secrets.Stores.Value(ctx, space, given.Secret.Key)
		if err != nil {
			return store.Credential{}, 0, invalid(at + ".secret.key cannot be read from the space's secret store: " + err.Error())
		}
		return store.Credential{Ref: given.Secret.Key}, len(value), nil
	case given.Secret == nil:
		value := strings.Trim(given.Value, " \t")
		switch {
		case value == "":
			return store.Credential{}, 0, invalid(at + ".value or " + at + ".secret is required")
		case !httpguts.ValidHeaderFieldValue(value):
			return store.Credential{}, 0, invalid(at + ".value must be the value of an HTTP header")
		}
		return store.Credential{Plain: value}, len(value), nil
	case given.Secret.Value == "" && given.Secret.Stored:
		switch {
		case len(had.Sealed) == 0:
			return store.Credential{}, 0, invalid(at + ".secret.stored names no stored secret: give its value")
		case !keeps:
			return store.Credential{}, 0, invalid(at + ".secret.value must be given again: the URL changed")
		}
		// The length of a stored value is not known without opening it, and
		// it was counted when it was given.
		return had, 0, nil
	}
	value := strings.Trim(given.Secret.Value, " \t")
	switch {
	case value == "":
		return store.Credential{}, 0, invalid(at + ".secret.value is required")
	case !httpguts.ValidHeaderFieldValue(value):
		return store.Credential{}, 0, invalid(at + ".secret.value must be the value of an HTTP header")
	case a.secrets.Keys == nil:
		return store.Credential{}, 0, invalid(at + ".secret cannot be stored: the installation has no encryption key, so give the value in plain text")
	}
	sealed, err := a.secrets.Keys.Seal(value, place)
	if err != nil {
		return store.Credential{}, 0, err
	}
	return store.Credential{Sealed: sealed}, len(value), nil
}

// credentialShown returns a value as a response shows it: a secret as
// stored, a key of the secret store and a value in plain text as they are.
func credentialShown(value store.Credential) v1.Credential {
	switch {
	case value.Ref != "":
		return v1.Credential{Secret: &v1.Secret{Key: value.Ref}}
	case len(value.Sealed) > 0:
		return v1.Credential{Secret: &v1.Secret{Stored: true}}
	}
	return v1.Credential{Value: value.Plain}
}

// headersShown returns the headers as a response shows them.
func headersShown(headers []store.Header) []v1.Header {
	var shown []v1.Header
	for _, header := range headers {
		shown = append(shown, v1.Header{Name: header.Name, Credential: credentialShown(header.Credential)})
	}
	return shown
}

// userTokens checks that the endpoint at the URL may get the tokens of the
// turns' senders: callers sign in, the installation names the endpoint's
// host among the hosts that get them, and has an encryption key, with which
// the tokens are kept sealed.
func (a *api) userTokens(address string) error {
	switch {
	case !a.signingIn():
		return invalid("auth cannot be user_token: callers do not sign in")
	case a.secrets.Keys == nil:
		return invalid("auth cannot be user_token: the installation has no encryption key, with which the users' tokens are kept")
	}
	reached, err := sandbox.Reached(address, a.driver.Localhost())
	if err != nil {
		return invalid("url must be a URL")
	}
	host, err := sandbox.HostOf(reached)
	if err != nil {
		return invalid("url must be a URL that sandboxes reach: " + err.Error())
	}
	if !slices.ContainsFunc(a.callers.UserTokenHosts, func(allowed sandbox.Host) bool { return allowed.Matches(host) }) {
		return invalid("auth cannot be user_token at this URL: the installation sends the users' tokens only to the hosts that auth.userTokenHosts names")
	}
	return nil
}

// authShown returns the auth of an endpoint as a response shows it: empty
// for its key and headers.
func authShown(auth string) string {
	if auth == store.AuthUserToken {
		return v1.AuthUserToken
	}
	return ""
}

// endpoint validates an endpoint's base URL. secrets says where the
// endpoint's secrets go instead of the URL.
func (a *api) endpoint(address, secrets string) error {
	parsed, err := url.Parse(address)
	switch {
	case err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "":
		return invalid("url must be a URL that begins with http:// or https://")
	case parsed.User != nil:
		return invalid("url must not contain a user name or password: " + secrets)
	case parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "":
		return invalid("url must not have a query or fragment")
	}
	// A sandbox's egress policy names the hosts of its endpoints, and cannot
	// name an IP address. localhost and loopback addresses stand for the local
	// host, which sandboxes reach only if the installation names a host in its
	// place.
	host := parsed.Hostname()
	ip, err := netip.ParseAddr(host)
	local := strings.EqualFold(host, "localhost") || (err == nil && ip.IsLoopback())
	switch {
	case err == nil && !local:
		return invalid("url must have a host name, not an IP address")
	case local && a.driver.Localhost() == "":
		return invalid("url must not be at localhost or a loopback address, which this installation does not reach")
	}
	// Sandboxes reach only the hosts that the installation allows, so an
	// endpoint at another host would never be reached.
	reached, err := sandbox.Reached(address, a.driver.Localhost())
	if err != nil {
		return invalid("url must be a URL")
	}
	at, err := sandbox.HostOf(reached)
	if err != nil {
		return invalid("url must be a URL that sandboxes reach: " + err.Error())
	}
	if !a.driver.Allows(at) {
		origin, _ := url.Parse(reached)
		return refusal(http.StatusBadRequest, "host_not_allowed", "this installation does not let sandboxes reach "+
			origin.Scheme+"://"+origin.Host+": an administrator adds it to egress.allowedHosts")
	}
	return nil
}
