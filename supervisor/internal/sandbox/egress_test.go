package sandbox

import (
	"strings"
	"testing"

	ateapi "go.ate.dev/substrate/api/ateapi/v1"
	"google.golang.org/protobuf/proto"
)

func TestHostOf(t *testing.T) {
	for address, want := range map[string]Host{
		"https://api.example.com/v1":         {TLS: true, Name: "api.example.com", Port: 443},
		"http://Model.Example.com:8000/v1":   {Name: "model.example.com", Port: 8000},
		"http://keycloak.localhost:8081/x":   {Name: "keycloak.localhost", Port: 8081},
		"https://*":                          {TLS: true, Name: "*", Port: 443},
		"https://*.example.com:8443/ignored": {TLS: true, Name: "*.example.com", Port: 8443},
	} {
		if got, err := HostOf(address); err != nil || got != want {
			t.Errorf("HostOf(%q) = %+v, %v; want %+v", address, got, err, want)
		}
	}
	for _, wrong := range []string{
		"ftp://example.com",
		"example.com",
		"https://",
		"https://10.0.0.1/v1",
		"http://[::1]:8000",
		"http://localhost:11434/v1",
		"https://a_b.example.com",
		"https://example.com:0",
		"https://example.com:70000",
		"https://*a.example.com",
		"https://a.*.example.com",
	} {
		if got, err := HostOf(wrong); err == nil {
			t.Errorf("HostOf(%q) = %+v, want an error", wrong, got)
		}
	}
	// A rule for every host reaches an IP address, but no rule names one.
	if _, err := HostOf("https://10.0.0.1/v1"); err == nil || err.Error() != "https://10.0.0.1/v1 has an IP address in place of a host name, which an egress policy cannot name" {
		t.Errorf("HostOf of an IP address: %v", err)
	}
}

func TestEgressRules(t *testing.T) {
	api := Host{TLS: true, Name: "api.example.com", Port: 443}
	model := Host{Name: "model.example.com", Port: 8000}
	tools := Host{TLS: true, Name: "tools.example.com", Port: 443}
	supervisor := Host{Name: "aviary-supervisor.aviary.svc.cluster.local", Port: 80}
	const audience = "http://aviary-supervisor.aviary.svc.cluster.local"
	const key, team, token = "ate-secret://aviary.io/default/providers/1/key", "ate-secret://aviary.io/default/providers/1/headers/x-team", "ate-secret://aviary.io/default/providers/2/headers/x-token"
	egress := Egress{
		Hosts: []Host{AnyHTTP, {Name: "pypi.example.com", Port: 80}, {TLS: true, Name: "*", Port: 443}, api, model, tools},
		Secrets: []Secret{
			{Host: api, Header: "X-Team", URI: team},
			{Host: api, Header: "authorization", Prefix: "Bearer ", URI: key},
			{Host: model, Header: "x-token", URI: token},
			{Host: supervisor, Header: "Authorization", Prefix: "Bearer ", Audience: audience},
		},
		Read: []Host{tools, {Name: "mcp.example.com", Port: 8080}, api},
	}
	rules, err := egress.rules()
	if err != nil {
		t.Fatal(err)
	}
	// Each name and port has a rule, in the order of the names. TLS passes
	// through unless secrets go into the requests or the gateway reads them
	// for the Supervisor.
	on := func(port int32) *ateapi.Ports { return &ateapi.Ports{Numbers: []int32{port}} }
	want := []*ateapi.EgressRule{
		{Http: &ateapi.HttpRule{Hostnames: []string{"*"}, Ports: &ateapi.Ports{All: &ateapi.AllPorts{}}}},
		{TlsPassthrough: &ateapi.TlsPassthroughRule{Hostnames: []string{"*"}, Ports: on(443)}},
		{Https: &ateapi.HttpsRule{Hostnames: []string{"api.example.com"}, Ports: on(443), Effects: &ateapi.HttpRuleEffects{ReplaceHeaders: []*ateapi.CredentialHeader{
			{Header: "authorization", Prefix: "Bearer ", CredentialUri: key},
			{Header: "x-team", CredentialUri: team},
		}}}},
		{Http: &ateapi.HttpRule{Hostnames: []string{supervisor.Name}, Ports: on(80), Effects: &ateapi.HttpRuleEffects{ReplaceHeaders: []*ateapi.CredentialHeader{
			{Header: "authorization", Prefix: "Bearer ", ActorJwt: &ateapi.ActorJwtSource{Audiences: []string{audience}, ExpirationSeconds: 900}},
		}}}},
		{Http: &ateapi.HttpRule{Hostnames: []string{"mcp.example.com"}, Ports: on(8080)}},
		{Http: &ateapi.HttpRule{Hostnames: []string{"model.example.com"}, Ports: on(8000), Effects: &ateapi.HttpRuleEffects{ReplaceHeaders: []*ateapi.CredentialHeader{
			{Header: "x-token", CredentialUri: token},
		}}}},
		{Http: &ateapi.HttpRule{Hostnames: []string{"pypi.example.com"}, Ports: on(80)}},
		{Https: &ateapi.HttpsRule{Hostnames: []string{"tools.example.com"}, Ports: on(443)}},
	}
	if len(rules) != len(want) {
		t.Fatalf("rules = %v, want %v", rules, want)
	}
	for i := range want {
		if !proto.Equal(rules[i], want[i]) {
			t.Errorf("rule %d = %v, want %v", i, rules[i], want[i])
		}
	}

	// A header of a host takes one secret.
	egress.Secrets = append(egress.Secrets, Secret{Host: api, Header: "Authorization", URI: team})
	if _, err := egress.rules(); err == nil || !strings.Contains(err.Error(), "authorization") {
		t.Errorf("two secrets for a header: %v, want an error", err)
	}
}

// A pattern matches a host name of one more label than its own, and only on
// its scheme and port.
func TestHostsMatch(t *testing.T) {
	t.Parallel()
	pattern := Host{TLS: true, Name: "*.example.com", Port: 443}
	for host, want := range map[Host]bool{
		{TLS: true, Name: "api.example.com", Port: 443}:   true,
		{TLS: true, Name: "example.com", Port: 443}:       false,
		{TLS: true, Name: "a.api.example.com", Port: 443}: false,
		{TLS: false, Name: "api.example.com", Port: 443}:  false,
		{TLS: true, Name: "api.example.com", Port: 8443}:  false,
	} {
		if got := pattern.Matches(host); got != want {
			t.Errorf("%+v matches %+v: %t, want %t", pattern, host, got, want)
		}
	}
	if !(Host{TLS: true, Name: "*", Port: 443}).Matches(Host{TLS: true, Name: "any.example.org", Port: 443}) {
		t.Error("* does not match a host name")
	}
	if (Host{TLS: true, Name: "api.example.com", Port: 443}).Matches(Host{TLS: true, Name: "web.example.com", Port: 443}) {
		t.Error("a host name matches another")
	}
	if !AnyHTTP.Matches(Host{Name: "host.example.com", Port: 8188}) || AnyHTTP.Matches(Host{TLS: true, Name: "host.example.com", Port: 8443}) {
		t.Error("AnyHTTP is not every port without TLS alone")
	}
}
