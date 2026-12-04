package api

import (
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/net/http/httpguts"

	v1 "aviary/api/v1"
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

// headersOf validates the headers of a request, and returns them as they are
// stored: with lowercase names, and values trimmed of spaces. most limits
// their number, and authorization allows an authorization header, for an
// endpoint that takes no key of its own. A header without a value keeps the
// value that it has in had, the endpoint's current headers, if keeps.
func headersOf(given []v1.Header, most int, authorization bool, had []store.Header, keeps bool) ([]store.Header, error) {
	if len(given) > most {
		return nil, invalid(fmt.Sprintf("headers must be at most %d", most))
	}
	var headers []store.Header
	size := 0
	for i, header := range given {
		at := fmt.Sprintf("headers[%d]", i)
		name, value := strings.ToLower(header.Name), strings.Trim(header.Value, " \t")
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
		case !httpguts.ValidHeaderFieldValue(value):
			return nil, invalid(at + ".value must be the value of an HTTP header")
		}
		if value == "" {
			kept := slices.IndexFunc(had, func(other store.Header) bool { return other.Name == name })
			switch {
			case kept < 0:
				return nil, invalid(at + ".value is required")
			case !keeps:
				return nil, invalid(at + ".value must be given again: the URL changed")
			}
			value = had[kept].Value
		}
		size += len(name) + len(value)
		headers = append(headers, store.Header{Name: name, Value: value})
	}
	if size > maxHeaderBytes {
		return nil, invalid(fmt.Sprintf("the names and values of headers must be at most %d bytes together", maxHeaderBytes))
	}
	return headers, nil
}

// headersShown returns the headers as a response shows them: by name only.
func headersShown(headers []store.Header) []v1.Header {
	var shown []v1.Header
	for _, header := range headers {
		shown = append(shown, v1.Header{Name: header.Name})
	}
	return shown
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
	return nil
}
