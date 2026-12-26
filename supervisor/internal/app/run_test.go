package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"aviary/supervisor/internal/auth"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
)

// encode returns the value as JSON.
func encode(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

// settings are the settings in the environment that the driver needs.
var settings = map[string]string{
	harnesses:          `{"opencode": {"image": "registry.example.com/opencode@sha256:0123", "resources": {"limits": {"cpu": "2"}}}}`,
	sandboxHosts:       `["https://*", "http://pypi.example.com:8080"]`,
	sandboxAnyHTTPPort: "",
	sandboxLocalhost:   "host.example.com",
	sandboxIdle:        "60",
	sandboxRetention:   "0",
	maxQueueWait:       "3600",
	maxStartup:         "300",
	maxTurn:            "1800",
	maxStall:           "3600",
	maxQueuedTurns:     "500",
	maxSenderQueued:    "100",
	maxSenderSessions:  "10",
	storageActions:     "1024",
	storageBytes:       "1073741824",
	maxSenderRecords:   "0",
	maxSenderFiles:     "4294967296",
	maxMessageBytes:    "1048576",
	maxFileBytes:       "536870912",
	unnamedFile:        "86400",
	maxAgentDepth:      "3",
	sandboxAPI:         "http://aviary-supervisor.aviary.svc.cluster.local/",
}

func setting(t *testing.T, changes map[string]string) {
	for name, value := range settings {
		t.Setenv(name, value)
	}
	for name, value := range changes {
		t.Setenv(name, value)
	}
}

// The client of command-line tools is one of an issuer's.
func TestTheClientOfCommandLineTools(t *testing.T) {
	people, err := auth.NewPeople([]auth.Issuer{{URL: "https://idp.example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	for value, want := range map[string]string{
		"": "",
		`{"issuer": "", "clientId": "", "scopes": ["openid"]}`:              "",
		`{"issuer": "https://idp.example.com", "clientId": "aviary-cli"}`:   "aviary-cli",
		`{"issuer": "https://other.example.com", "clientId": "aviary-cli"}`: "error",
		`{"issuer": "https://idp.example.com"}`:                             "error",
		`{"issuer": "https://idp.example.com", "client_id": "aviary-cli"}`:  "error",
	} {
		t.Setenv(authCLI, value)
		client, err := cliClient(people)
		switch {
		case want == "error" && err == nil:
			t.Errorf("%s: client %+v, want an error", value, client)
		case want != "error" && err != nil:
			t.Errorf("%s: %v", value, err)
		case want != "error" && (client == nil) != (want == ""):
			t.Errorf("%s: client %+v, want %q", value, client, want)
		case client != nil && (client.ClientID != want || client.Issuer != "https://idp.example.com"):
			t.Errorf("%s: client %+v", value, client)
		}
	}
	t.Setenv(authCLI, `{"issuer": "https://idp.example.com", "clientId": "aviary-cli"}`)
	if client, err := cliClient(nil); err == nil {
		t.Errorf("a client where callers do not sign in: %+v", client)
	}
}

func TestTheDriverIsConfiguredFromTheEnvironment(t *testing.T) {
	setting(t, nil)
	config, err := driverConfig()
	if err != nil {
		t.Fatal(err)
	}
	if config.Harnesses["opencode"].Image != "registry.example.com/opencode@sha256:0123" || len(config.Hosts) != 2 ||
		config.Hosts[1] != (sandbox.Host{Name: "pypi.example.com", Port: 8080}) || config.Localhost != "host.example.com" ||
		config.Idle != time.Minute || config.Retention != 0 || config.MaxTurn != 30*time.Minute || config.MaxStall != time.Hour || config.MaxQueueWait != time.Hour ||
		config.MaxQueuedTurns != 500 || config.MaxQueuedTurnsPerSender != 100 || config.MaxActiveSessionsPerSender != 10 ||
		config.Storage != (store.StorageLimits{ActionsPerMinute: 1024, BytesPerMinute: 1 << 30, FileBytes: 4 << 30}) ||
		config.MaxMessageBytes != 1<<20 || config.MaxFileBytes != 512<<20 || config.UnnamedFile != 24*time.Hour ||
		config.MaxAgentDepth != 3 || config.SandboxAPI != "http://aviary-supervisor.aviary.svc.cluster.local" {
		t.Errorf("config = %+v", config)
	}

	for name, value := range map[string]string{
		harnesses:          `{"opencode": {}}`,
		sandboxHosts:       `["ftp://example.com"]`,
		sandboxAnyHTTPPort: "8188",
		sandboxLocalhost:   "localhost",
		sandboxIdle:        "-1",
		maxTurn:            "-1",
		maxStall:           "-1",
		maxMessageBytes:    "a lot",
		maxFileBytes:       "0",
		maxQueuedTurns:     "-1",
		maxSenderQueued:    "-1",
		maxSenderSessions:  "-1",
		storageActions:     "-1",
		storageBytes:       "-1",
		maxSenderRecords:   "-1",
		maxSenderFiles:     "-1",
		unnamedFile:        "0",
		maxAgentDepth:      "-1",
		sandboxAPI:         "http://aviary-supervisor.aviary.svc.cluster.local/a2a",
	} {
		setting(t, map[string]string{name: value})
		if _, err := driverConfig(); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s=%s: %v", name, value, err)
		}
	}
	setting(t, map[string]string{sandboxAnyHTTPPort: "true"})
	if config, err := driverConfig(); err != nil || len(config.Hosts) != 3 || config.Hosts[2] != sandbox.AnyHTTP {
		t.Errorf("with %s: %+v, %v", sandboxAnyHTTPPort, config.Hosts, err)
	}
	setting(t, map[string]string{maxStartup: "0", maxTurn: "0", maxStall: "0"})
	if config, err := driverConfig(); err != nil || config.MaxStartup != 0 || config.MaxTurn != 0 || config.MaxStall != 0 {
		t.Errorf("without limits: %+v, %v", config, err)
	}
	setting(t, map[string]string{maxTurn: ""})
	if _, err := driverConfig(); err == nil || !strings.Contains(err.Error(), maxTurn+" is not set") {
		t.Errorf("without %s: %v", maxTurn, err)
	}
	// Without the URL, sandboxes do not call the API.
	setting(t, map[string]string{sandboxAPI: ""})
	if config, err := driverConfig(); err != nil || config.SandboxAPI != "" {
		t.Errorf("without %s: %+v, %v", sandboxAPI, config, err)
	}
}

func TestTheAPIAddressIsOptional(t *testing.T) {
	for value, want := range map[string]string{"": "", "https://aviary.example.com/": "https://aviary.example.com"} {
		t.Setenv(apiURL, value)
		if address, err := apiAddress(); err != nil || address != want {
			t.Errorf("%q: %q, %v", value, address, err)
		}
	}
	t.Setenv(apiURL, "aviary.example.com")
	if _, err := apiAddress(); err == nil {
		t.Error("an address without a scheme was taken")
	}
}

func TestRunMigrates(t *testing.T) {
	database := storetest.Empty(t)
	t.Setenv(databaseURL, database)
	ctx := context.Background()
	if err := Run(ctx, []string{"migrate"}); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(ctx, database)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	if err := Run(ctx, []string{"migrate", "0"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Open(ctx, database); err == nil {
		t.Error("the store opens a database migrated down to nothing")
	}
	if err := Run(ctx, []string{"migrate", "first"}); err == nil {
		t.Error("migrate took a version that is not a number")
	}
	if err := Run(ctx, []string{"serve"}); err == nil || !strings.Contains(err.Error(), "usage") {
		t.Errorf("an unknown command: %v", err)
	}
	t.Setenv(databaseURL, "")
	if err := Run(ctx, nil); err == nil || !strings.Contains(err.Error(), databaseURL) {
		t.Errorf("without a database: %v", err)
	}

	// A migration waits a while for a database that does not take
	// connections yet.
	patience := databasePatience
	t.Cleanup(func() { databasePatience = patience })
	databasePatience = 100 * time.Millisecond
	t.Setenv(databaseURL, "postgres://aviary@127.0.0.1:1/aviary?connect_timeout=1")
	if err := Run(ctx, []string{"migrate"}); err == nil || !strings.Contains(err.Error(), "connect to database") {
		t.Errorf("migrate an unreachable database: %v", err)
	}
}

func TestEventRetentionOverflow(t *testing.T) {
	t.Setenv(eventsRetention, "18446744075")
	if _, err := duration(eventsRetention, 1, "a positive number of seconds"); err == nil {
		t.Fatal("accepted a lifetime that wraps to a shorter duration")
	}
}
