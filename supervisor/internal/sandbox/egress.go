package sandbox

import (
	"cmp"
	"fmt"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"

	ateapi "go.ate.dev/substrate/api/ateapi/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

// Egress says where a sandbox may connect. Substrate's egress gateway refuses
// any other connection.
type Egress struct {
	// Hosts that Secrets and Read do not name get no secrets: the gateway
	// passes their TLS through and adds nothing to their requests.
	Hosts []Host
	// Secrets go into the requests to their hosts. The gateway terminates TLS
	// for these hosts with its own certificate, which the sandbox trusts.
	Secrets []Secret
	// Read are hosts whose requests the gateway reads, terminating their TLS
	// as for Secrets, to ask the Supervisor for the headers of the MCP server
	// that a request names.
	Read []Host
}

// Host is where a sandbox connects: a host name, or a pattern with "*" as
// its leftmost label, and a port.
type Host struct {
	// TLS is set for HTTPS.
	TLS  bool
	Name string
	// Port is 0 in a pattern for every port. A policy takes only one rule for
	// every port of a name, over TLS or not.
	Port int
}

// AnyHTTP is every host at every port, without TLS.
var AnyHTTP = Host{Name: "*"}

// Matches reports whether the host is h, or one that h matches if it is a
// pattern: "*" matches any host name, and "*.example.com" a host name of one
// more label than example.com.
func (h Host) Matches(host Host) bool {
	if h.TLS != host.TLS || h.Port != 0 && h.Port != host.Port {
		return false
	}
	switch {
	case h.Name == "*":
		return true
	case strings.HasPrefix(h.Name, "*."):
		label, rest, found := strings.Cut(host.Name, ".")
		return found && label != "" && rest == h.Name[len("*."):]
	}
	return h.Name == host.Name
}

// Secret goes into a header of the requests to its host: the gateway replaces
// the header's value with Prefix followed by the secret that URI names, or,
// if Audience is set, by a JWT that Substrate signs for the sandbox with that
// audience. A request without the header is sent unchanged.
type Secret struct {
	Host
	Header, Prefix, URI string
	Audience            string
}

// tokenSeconds is how long a sandbox's token lasts. The gateway reuses a
// token until a third of its time is left.
const tokenSeconds = 900

// HostOf returns the host of an http or https URL, with the scheme's default
// port unless the URL has one. The host name may be "*", or have "*" as its
// leftmost label, which matches exactly one label. An IP address is refused,
// since the gateway's rules name hosts, and so is localhost, since the
// gateway does not connect to loopback addresses.
func HostOf(address string) (Host, error) {
	at, err := url.Parse(address)
	if err != nil {
		return Host{}, err
	}
	host := Host{TLS: at.Scheme == "https", Name: strings.ToLower(at.Hostname()), Port: 80}
	if host.TLS {
		host.Port = 443
	}
	switch {
	case at.Scheme != "http" && at.Scheme != "https":
		return Host{}, fmt.Errorf("%s is not an http or https URL", address)
	case host.Name == "":
		return Host{}, fmt.Errorf("%s has no host", address)
	}
	if _, err := netip.ParseAddr(host.Name); err == nil {
		return Host{}, fmt.Errorf("%s has an IP address in place of a host name, which an egress policy cannot name", address)
	}
	if host.Name == "localhost" {
		return Host{}, fmt.Errorf("%s is at the local host, which sandboxes cannot reach", address)
	}
	if port := at.Port(); port != "" {
		if host.Port, err = strconv.Atoi(port); err != nil || host.Port < 1 || host.Port > 65535 {
			return Host{}, fmt.Errorf("%s has an invalid port", address)
		}
	}
	pattern := strings.TrimPrefix(host.Name, "*.")
	if host.Name != "*" && len(validation.IsDNS1123Subdomain(pattern)) > 0 {
		return Host{}, fmt.Errorf("%s does not have a valid host name", address)
	}
	return host, nil
}

// Reached returns the URL as a sandbox reaches it, with localhost, if not
// empty, in place of a local host.
func Reached(address, localhost string) (string, error) {
	at, err := url.Parse(address)
	if err != nil {
		return "", err
	}
	if localhost == "" || !local(at.Hostname()) {
		return address, nil
	}
	host := localhost
	if port := at.Port(); port != "" {
		host += ":" + port
	}
	at.Host = host
	return at.String(), nil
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

// kind is a host's kind of rule: plain HTTP, HTTPS that the gateway
// terminates, or TLS that it passes through.
type kind int

const (
	httpRule kind = iota
	httpsRule
	passthroughRule
)

// key identifies a rule: there is one for each name and port.
type key struct {
	name string
	port int
}

// rules returns the egress as the rules of a policy, in a stable order. The
// gateway reads the requests to a host that gets secrets or is in Read, even
// if Hosts also has the host.
func (e Egress) rules() ([]*ateapi.EgressRule, error) {
	kinds := map[key]kind{}
	secrets := map[key][]*ateapi.CredentialHeader{}
	for _, host := range e.Hosts {
		at := key{host.Name, host.Port}
		if _, taken := kinds[at]; !taken {
			kinds[at] = httpRule
			if host.TLS {
				kinds[at] = passthroughRule
			}
		}
	}
	for _, host := range e.Read {
		at := key{host.Name, host.Port}
		kinds[at] = httpRule
		if host.TLS {
			kinds[at] = httpsRule
		}
	}
	for _, secret := range e.Secrets {
		at := key{secret.Name, secret.Port}
		kinds[at] = httpRule
		if secret.TLS {
			kinds[at] = httpsRule
		}
		header := strings.ToLower(secret.Header)
		for _, given := range secrets[at] {
			if given.Header == header {
				return nil, fmt.Errorf("two secrets for the header %s of %s", header, secret.Name)
			}
		}
		credential := &ateapi.CredentialHeader{Header: header, Prefix: secret.Prefix, CredentialUri: secret.URI}
		if secret.Audience != "" {
			credential = &ateapi.CredentialHeader{Header: header, Prefix: secret.Prefix, ActorJwt: &ateapi.ActorJwtSource{
				Audiences: []string{secret.Audience}, ExpirationSeconds: tokenSeconds,
			}}
		}
		secrets[at] = append(secrets[at], credential)
	}
	keys := make([]key, 0, len(kinds))
	for at := range kinds {
		keys = append(keys, at)
	}
	slices.SortFunc(keys, func(a, b key) int { return cmp.Or(cmp.Compare(a.name, b.name), cmp.Compare(a.port, b.port)) })
	rules := make([]*ateapi.EgressRule, 0, len(keys))
	for _, at := range keys {
		ports := &ateapi.Ports{Numbers: []int32{int32(at.port)}}
		if at.port == 0 {
			ports = &ateapi.Ports{All: &ateapi.AllPorts{}}
		}
		var effects *ateapi.HttpRuleEffects
		if given := secrets[at]; len(given) > 0 {
			slices.SortFunc(given, func(a, b *ateapi.CredentialHeader) int { return cmp.Compare(a.Header, b.Header) })
			effects = &ateapi.HttpRuleEffects{ReplaceHeaders: given}
		}
		hostnames := []string{at.name}
		switch kinds[at] {
		case httpRule:
			rules = append(rules, &ateapi.EgressRule{Http: &ateapi.HttpRule{Hostnames: hostnames, Ports: ports, Effects: effects}})
		case httpsRule:
			rules = append(rules, &ateapi.EgressRule{Https: &ateapi.HttpsRule{Hostnames: hostnames, Ports: ports, Effects: effects}})
		case passthroughRule:
			rules = append(rules, &ateapi.EgressRule{TlsPassthrough: &ateapi.TlsPassthroughRule{Hostnames: hostnames, Ports: ports}})
		}
	}
	return rules, nil
}
