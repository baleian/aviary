// Package outbound connects the Supervisor to projects' model providers and
// MCP servers, to ask them for their models and tools. It refuses addresses
// of the Supervisor's own host and link, and of clouds' metadata servers, so
// that a URL that a project registers cannot reach into the Supervisor or its
// node's metadata.
package outbound

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"syscall"
	"time"
)

// ErrRefused wraps the error of a connection to an address that is refused.
var ErrRefused = errors.New("the address is not reached from the Supervisor")

// Client returns an HTTP client that refuses such addresses and does not
// follow redirects. localhost, if not empty, is the host that it reaches for
// a URL whose host is the local host.
func Client(localhost string) *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second, Control: refuse}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = dialer.DialContext
	transport.Proxy = nil
	return Through(localhost, transport)
}

// Through returns a client like Client's that sends its requests with
// transport, which decides what can be reached.
func Through(localhost string, transport http.RoundTripper) *http.Client {
	return &http.Client{
		Transport:     &substitute{localhost: localhost, next: transport},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// metadata are the IPv6 addresses at which clouds serve their instances'
// metadata and credentials. Unlike the IPv4 ones, they are not link-local.
var metadata = []netip.Addr{
	netip.MustParseAddr("fd00:ec2::254"),
	netip.MustParseAddr("fd00:ec2::23"),
	netip.MustParseAddr("fd20:ce::254"),
}

// refuse refuses a connection to a loopback, link-local, unspecified,
// multicast or metadata address. It runs after the name is resolved.
func refuse(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return err
	}
	ip = ip.Unmap()
	if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() ||
		slices.Contains(metadata, ip.WithZone("")) {
		return fmt.Errorf("%w: %s", ErrRefused, ip)
	}
	return nil
}

// substitute sends a request for the local host to the host that stands in
// for it.
type substitute struct {
	localhost string
	next      http.RoundTripper
}

func (s *substitute) RoundTrip(request *http.Request) (*http.Response, error) {
	if s.localhost == "" || !local(request.URL.Hostname()) {
		return s.next.RoundTrip(request)
	}
	onward := request.Clone(request.Context())
	host := s.localhost
	if port := request.URL.Port(); port != "" {
		host += ":" + port
	}
	onward.URL.Host, onward.Host = host, host
	return s.next.RoundTrip(onward)
}

// local reports whether the host is the local host: by that name, or as a
// loopback address.
func local(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	address, err := netip.ParseAddr(host)
	return err == nil && address.IsLoopback()
}

// Refused reports whether a request failed because its address was refused.
func Refused(err error) bool {
	return errors.Is(err, ErrRefused)
}
