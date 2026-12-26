// Package chart tests the objects that the chart renders. `make test-chart`
// renders the chart with several sets of values, among them the files in
// this directory, and sets AVIARY_TEST_RENDERED to the output's directory.
package chart

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// chart returns the objects rendered from the named values.
func chart(t *testing.T, values string) []map[string]any {
	t.Helper()
	directory := os.Getenv("AVIARY_TEST_RENDERED")
	if directory == "" {
		t.Fatal("AVIARY_TEST_RENDERED is not set: run the tests with `make test-chart`")
	}
	file, err := os.Open(filepath.Join(directory, values+".yaml"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var objects []map[string]any
	documents := yaml.NewDecoder(file)
	for {
		var object map[string]any
		err := documents.Decode(&object)
		if errors.Is(err, io.EOF) {
			return objects
		}
		if err != nil {
			t.Fatal(err)
		}
		if object != nil {
			objects = append(objects, object)
		}
	}
}

// release is the namespace of the release that make test-chart renders. An
// object without a namespace is in it.
const release = "aviary-system"

// find returns the object with the kind and name, in the namespace if one is
// given, or nil.
func find(objects []map[string]any, kind, name string, namespace ...string) map[string]any {
	for _, object := range objects {
		in, _ := at(object, "metadata", "namespace").(string)
		if in == "" {
			in = release
		}
		if object["kind"] == kind && at(object, "metadata", "name") == name && (len(namespace) == 0 || in == namespace[0]) {
			return object
		}
	}
	return nil
}

// at returns the value at path, which is made of field names and list
// indexes, or nil if there is none.
func at(value any, path ...any) any {
	for _, step := range path {
		switch step := step.(type) {
		case string:
			fields, _ := value.(map[string]any)
			value = fields[step]
		case int:
			items, _ := value.([]any)
			if step >= len(items) {
				return nil
			}
			value = items[step]
		}
	}
	return value
}

// named returns the item of list whose name field is name, or nil.
func named(list any, name string) any {
	items, _ := list.([]any)
	for _, item := range items {
		if at(item, "name") == name {
			return item
		}
	}
	return nil
}

// container returns the container or init container of a workload by name.
func container(workload map[string]any, name string) any {
	pod := at(workload, "spec", "template", "spec")
	if found := named(at(pod, "containers"), name); found != nil {
		return found
	}
	return named(at(pod, "initContainers"), name)
}

func args(container any) []string {
	var list []string
	items, _ := at(container, "args").([]any)
	for _, arg := range items {
		list = append(list, arg.(string))
	}
	return list
}

// variables returns the environment of a container: a value, or the Secret
// and key that it comes from.
func variables(container any) map[string]string {
	list := map[string]string{}
	items, _ := at(container, "env").([]any)
	for _, variable := range items {
		name := at(variable, "name").(string)
		if value, ok := at(variable, "value").(string); ok {
			list[name] = value
		} else if secret := at(variable, "valueFrom", "secretKeyRef"); secret != nil {
			list[name] = "secret " + at(secret, "name").(string) + " " + at(secret, "key").(string)
		}
	}
	return list
}

func TestSupervisorAvailability(t *testing.T) {
	for _, values := range []string{"default", "set"} {
		objects := chart(t, values)
		deployment := find(objects, "Deployment", "aviary-supervisor")
		pod := at(deployment, "spec", "template", "spec")
		supervisor := container(deployment, "supervisor")
		for probe, path := range map[string]string{"startupProbe": "/healthz", "readinessProbe": "/readyz", "livenessProbe": "/healthz"} {
			get := at(supervisor, probe, "httpGet")
			if at(get, "path") != path || at(get, "port") != "http" {
				t.Errorf("%s: %s = %v", values, probe, get)
			}
		}
		roll := at(deployment, "spec", "strategy", "rollingUpdate")
		if at(roll, "maxUnavailable") != 0 || at(roll, "maxSurge") != 1 {
			t.Errorf("%s: rolling update = %v", values, roll)
		}
		budget := find(objects, "PodDisruptionBudget", "aviary-supervisor")
		spread := at(pod, "topologySpreadConstraints", 0)
		if values == "default" {
			if budget != nil || spread != nil {
				t.Error("a single Supervisor has a disruption budget or spread constraints")
			}
			continue
		}
		selector := at(deployment, "spec", "selector")
		if at(budget, "spec", "maxUnavailable") != 1 || !reflect.DeepEqual(at(budget, "spec", "selector"), selector) {
			t.Errorf("Supervisor disruption budget = %v", budget)
		}
		if at(spread, "topologyKey") != "kubernetes.io/hostname" || at(spread, "maxSkew") != 1 ||
			at(spread, "matchLabelKeys", 0) != "pod-template-hash" ||
			at(spread, "whenUnsatisfiable") != "ScheduleAnyway" || !reflect.DeepEqual(at(spread, "labelSelector"), selector) {
			t.Errorf("Supervisor spread = %v", spread)
		}
	}
}

func TestSupervisorSettings(t *testing.T) {
	for _, test := range []struct {
		values string
		want   map[string]string
	}{
		{values: "default", want: map[string]string{
			"AVIARY_DATABASE_URL":                   "secret aviary-database aviary",
			"AVIARY_EVENTS_URL":                     "secret aviary-events uri",
			"AVIARY_EVENTS_RETENTION_SECONDS":       "3600",
			"AVIARY_API_URL":                        "",
			"AVIARY_AUTH_ISSUERS":                   "[]",
			"AVIARY_AUTH_ADMINS":                    "[]",
			"AVIARY_DEFAULT_SPACE":                  `{"editors":[],"members":[]}`,
			"AVIARY_AUTH_NAME_CLAIM":                "preferred_username",
			"AVIARY_AUTH_USER_TOKEN_HOSTS":          "[]",
			"AVIARY_AUTH_CLI":                       `{"clientId":"","issuer":"","scopes":["openid","offline_access"]}`,
			"AVIARY_HARNESSES":                      "{}",
			"AVIARY_RUNNER_IMAGE":                   "",
			"AVIARY_RUNNER_BATCH_MILLISECONDS":      "50",
			"AVIARY_SANDBOX_ATESPACE":               "aviary",
			"AVIARY_SANDBOX_POOL":                   `{"aviary.io/pool":"aviary-system"}`,
			"AVIARY_SANDBOX_IDLE_SECONDS":           "300",
			"AVIARY_SANDBOX_RETENTION_SECONDS":      "0",
			"AVIARY_SANDBOX_HOSTS":                  `["https://*","http://*"]`,
			"AVIARY_SANDBOX_ANY_HTTP_PORT":          "false",
			"AVIARY_SANDBOX_LOCALHOST":              "",
			"AVIARY_MAX_QUEUED_TURNS":               "500",
			"AVIARY_MAX_QUEUED_TURNS_PER_SENDER":    "100",
			"AVIARY_MAX_ACTIVE_SESSIONS_PER_SENDER": "10",
			"AVIARY_STORAGE_ACTIONS_PER_MINUTE":     "1024",
			"AVIARY_STORAGE_BYTES_PER_MINUTE":       "1073741824",
			"AVIARY_MAX_RECORD_BYTES_PER_SENDER":    "0",
			"AVIARY_MAX_FILE_BYTES_PER_SENDER":      "0",
			"AVIARY_MAX_QUEUE_WAIT_SECONDS":         "3600",
			"AVIARY_MAX_STARTUP_SECONDS":            "120",
			"AVIARY_MAX_TURN_SECONDS":               "1800",
			"AVIARY_MAX_STALL_SECONDS":              "3600",
			"AVIARY_MAX_MESSAGE_BYTES":              "8388608",
			"AVIARY_MAX_FILE_BYTES":                 "536870912",
			"AVIARY_UNNAMED_FILE_SECONDS":           "86400",
			"AVIARY_SUBSTRATE_EGRESS_GATEWAY":       "spiffe://cluster.local/ns/ate-system/sa/atenet-egress",
		}},
		{values: "set", want: map[string]string{
			"AVIARY_EVENTS_RETENTION_SECONDS": "1",
			"AVIARY_API_URL":                  "https://api.aviary.example.com",
			"AVIARY_AUTH_ISSUERS":             `[{"audiences":["aviary"],"url":"https://idp.example.com/realms/company"},{"url":"https://other.example.com"}]`,
			"AVIARY_AUTH_ADMINS":              `[{"claim":"groups","values":["aviary-admins"]}]`,
			"AVIARY_DEFAULT_SPACE": `{"editors":[],"members":[{"claim":"realm_access.roles","values":["engineer","lead"]}],` +
				`"secretProvider":{"vault":{"address":"https://vault.example.com","path":"platform/aviary","token":{"secretRef":{"key":"token","name":"vault-token"}}}}}`,
			"AVIARY_ENCRYPTION_KEYS":       "/var/run/aviary/encryption",
			"AVIARY_AUTH_USER_TOKEN_HOSTS": `["https://ai-gateway.example.com"]`,
			"AVIARY_AUTH_CLI":              `{"clientId":"aviary-cli","issuer":"https://idp.example.com/realms/company","scopes":["openid","offline_access"]}`,
			"AVIARY_AUTH_NAME_CLAIM":       "email",
			"AVIARY_ENCRYPTION_KEY":        "k2",
			// A harness without resources has the sandboxes', and one with
			// some has the rest of the sandboxes'.
			"AVIARY_HARNESSES": `{"codex":{"image":"registry.example.com/aviary-harness-codex@sha256:3333333333333333333333333333333333333333333333333333333333333333",` +
				`"resources":{"limits":{"cpu":"1","memory":"1Gi"}}},` +
				`"opencode":{"image":"registry.example.com/aviary-harness-opencode@sha256:2222222222222222222222222222222222222222222222222222222222222222",` +
				`"resources":{"limits":{"cpu":"1","memory":"8Gi"}}}}`,
			"AVIARY_RUNNER_IMAGE":                   "registry.example.com/aviary-runner@sha256:4444444444444444444444444444444444444444444444444444444444444444",
			"AVIARY_RUNNER_BATCH_MILLISECONDS":      "47",
			"AVIARY_SANDBOX_ATESPACE":               "team-a",
			"AVIARY_SANDBOX_IDLE_SECONDS":           "0",
			"AVIARY_SANDBOX_RETENTION_SECONDS":      "604800",
			"AVIARY_SANDBOX_HOSTS":                  `["https://llm.example.com","https://*.packages.example.com","https://git.example.com:8443"]`,
			"AVIARY_SANDBOX_ANY_HTTP_PORT":          "true",
			"AVIARY_SANDBOX_LOCALHOST":              "host.example.com",
			"AVIARY_MAX_QUEUED_TURNS":               "11",
			"AVIARY_MAX_QUEUED_TURNS_PER_SENDER":    "0",
			"AVIARY_MAX_ACTIVE_SESSIONS_PER_SENDER": "7",
			"AVIARY_STORAGE_ACTIONS_PER_MINUTE":     "0",
			"AVIARY_STORAGE_BYTES_PER_MINUTE":       "211",
			"AVIARY_MAX_RECORD_BYTES_PER_SENDER":    "223",
			"AVIARY_MAX_FILE_BYTES_PER_SENDER":      "227",
			"AVIARY_MAX_QUEUE_WAIT_SECONDS":         "13",
			"AVIARY_MAX_STARTUP_SECONDS":            "17",
			"AVIARY_MAX_TURN_SECONDS":               "0",
			"AVIARY_MAX_STALL_SECONDS":              "19",
			"AVIARY_MAX_MESSAGE_BYTES":              "37",
			"AVIARY_MAX_FILE_BYTES":                 "41",
			"AVIARY_UNNAMED_FILE_SECONDS":           "43",
		}},
		{values: "external", want: map[string]string{
			"AVIARY_DATABASE_URL": "secret database aviary",
			"AVIARY_EVENTS_URL":   "secret events uri",
		}},
	} {
		objects := chart(t, test.values)
		supervisor := find(objects, "Deployment", "aviary-supervisor")
		settings := variables(container(supervisor, "supervisor"))
		for name, value := range test.want {
			if settings[name] != value {
				t.Errorf("%s: Supervisor env %s = %q, want %q", test.values, name, settings[name], value)
			}
		}
		// The schema is migrated before the Supervisor starts.
		migrate := container(supervisor, "migrate")
		if !slices.Equal(args(migrate), []string{"migrate"}) || variables(migrate)["AVIARY_DATABASE_URL"] != settings["AVIARY_DATABASE_URL"] {
			t.Errorf("%s: migrate container = %v", test.values, migrate)
		}
	}

	// Without encryption keys, the Supervisors take no secrets.
	if settings := variables(container(find(chart(t, "default"), "Deployment", "aviary-supervisor"), "supervisor")); settings["AVIARY_ENCRYPTION_KEYS"] != "" {
		t.Errorf("the Supervisors have encryption keys at %s, which the values do not name", settings["AVIARY_ENCRYPTION_KEYS"])
	}
	objects := chart(t, "set")
	if replicas := at(find(objects, "Deployment", "aviary-supervisor"), "spec", "replicas"); replicas != 3 {
		t.Errorf("Supervisor replicas = %v, want 3", replicas)
	}
	supervisor := find(objects, "Deployment", "aviary-supervisor")
	if keys := named(at(supervisor, "spec", "template", "spec", "volumes"), "encryption"); at(keys, "secret", "secretName") != "keys" ||
		at(named(at(container(supervisor, "supervisor"), "volumeMounts"), "encryption"), "mountPath") != "/var/run/aviary/encryption" {
		t.Errorf("the encryption keys = %v, want the Secret keys at /var/run/aviary/encryption", keys)
	}
	if find(objects, "Deployment", "aviary-state-metrics") != nil {
		t.Error("the state metrics are served although the values turn them off")
	}
	pool := find(objects, "WorkerPool", "aviary", "aviary-runtime")
	if at(pool, "spec", "replicas") != 5 || at(pool, "metadata", "labels", "aviary.io/pool") != "aviary-system" ||
		at(pool, "spec", "template", "resources", "limits", "memory") != "64Gi" {
		t.Errorf("worker pool = %v", pool)
	}
}

// Without database.external, the chart installs a PostgreSQL that Substrate
// and the Supervisors share, each with a user and a schema of its own.
// Otherwise it makes the Secrets of the connection strings from the values,
// or uses those that the values name.
func TestDatabase(t *testing.T) {
	objects := chart(t, "default")
	postgres := find(objects, "StatefulSet", "aviary-postgres")
	if postgres == nil {
		t.Fatal("the chart has no PostgreSQL")
	}
	setup := at(find(objects, "ConfigMap", "aviary-postgres-setup"), "data").(map[string]any)
	if !strings.Contains(setup["substrate-setup.sql"].(string), "agent_substrate.setup_schema") ||
		!strings.Contains(setup["aviary-setup.sql"].(string), `CREATE SCHEMA :"aviary_user"`) ||
		!strings.Contains(setup["setup.sh"].(string), "--file=/setup/aviary-setup.sql") {
		t.Errorf("setup of the database = %v", setup)
	}
	connections := map[string]any{
		"substrateOwner":     "postgresql://substrate_owner_user:substrate-owner@aviary-postgres.aviary-system.svc:5432/aviary?sslmode=disable",
		"substrateReadWrite": "postgresql://substrate_readwrite_user:substrate-readwrite@aviary-postgres.aviary-system.svc:5432/aviary?sslmode=disable",
	}
	if got := at(find(objects, "Secret", "aviary-database", "ate-system"), "stringData"); !reflect.DeepEqual(got, connections) {
		t.Errorf("Substrate's connection strings = %v, want %v", got, connections)
	}
	aviary := map[string]any{"aviary": "postgresql://aviary:aviary@aviary-postgres.aviary-system.svc:5432/aviary?sslmode=disable"}
	if got := at(find(objects, "Secret", "aviary-database", release), "stringData"); !reflect.DeepEqual(got, aviary) {
		t.Errorf("Aviary's connection string = %v, want %v", got, aviary)
	}
	api := variables(container(find(objects, "Deployment", "ate-api-server"), "ate-api-server"))
	if api["ATE_API_POSTGRES_OWNER_CONNECTION_STRING"] != "secret aviary-database substrateOwner" ||
		api["ATE_API_POSTGRES_READ_WRITE_CONNECTION_STRING"] != "secret aviary-database substrateReadWrite" {
		t.Errorf("API server env = %v", api)
	}
	// Only the Supervisors, the state metrics and Substrate's API server
	// reach the database.
	from := at(find(objects, "NetworkPolicy", "aviary-postgres"), "spec", "ingress", 0, "from")
	if !reflect.DeepEqual(at(from, 0, "podSelector", "matchExpressions", 1, "values"), []any{"supervisor", "state-metrics"}) ||
		at(from, 1, "namespaceSelector", "matchLabels", "kubernetes.io/metadata.name") != "ate-system" ||
		at(from, 1, "podSelector", "matchLabels", "app") != "ate-api-server" {
		t.Errorf("database reached from %v", from)
	}

	objects = chart(t, "external")
	for _, kind := range []string{"StatefulSet", "Secret"} {
		for _, name := range []string{"aviary-postgres", "aviary-database"} {
			if find(objects, kind, name) != nil {
				t.Errorf("the chart makes the %s %s although the values name a database", kind, name)
			}
		}
	}
	api = variables(container(find(objects, "Deployment", "ate-api-server"), "ate-api-server"))
	if api["ATE_API_POSTGRES_OWNER_CONNECTION_STRING"] != "secret database substrateOwner" {
		t.Errorf("API server env = %v", api)
	}
}

// Without events.external, the chart installs a Valkey that only the
// Supervisors reach.
func TestEvents(t *testing.T) {
	objects := chart(t, "default")
	if uri := at(find(objects, "Secret", "aviary-events"), "stringData", "uri"); uri != "valkey://default:aviary-valkey@aviary-valkey.aviary-system.svc:6379" {
		t.Errorf("event log = %v", uri)
	}
	deployment := find(objects, "Deployment", "aviary-valkey")
	if at(deployment, "spec", "replicas") != 1 || at(deployment, "spec", "strategy", "type") != "Recreate" {
		t.Error("a rollout could expose independent event logs to the Supervisors")
	}
	if at(container(deployment, "valkey"), "resources", "requests", "memory") != "256Mi" {
		t.Error("expected a memory request for the event log")
	}
	if !slices.Contains(args(container(deployment, "valkey")), "aviary-valkey") {
		t.Error("the chart's Valkey takes no password")
	}
	from := at(find(objects, "NetworkPolicy", "aviary-valkey"), "spec", "ingress", 0, "from")
	if count(from) != 1 || at(from, 0, "podSelector", "matchLabels", "app.kubernetes.io/component") != "supervisor" {
		t.Errorf("event log reached from %v", from)
	}
	objects = chart(t, "external")
	if find(objects, "Deployment", "aviary-valkey") != nil || find(objects, "Secret", "aviary-events") != nil {
		t.Error("the chart makes an event log although the values name one")
	}
	objects = chart(t, "set")
	if find(objects, "Deployment", "aviary-valkey") != nil ||
		at(find(objects, "Secret", "aviary-events"), "stringData", "uri") != "valkeys://shared.example.com:6379" {
		t.Error("the replicated installation did not use the external event log URL")
	}
}

// count returns the length of a list, or -1 if value is not a list.
func count(value any) int {
	list, ok := value.([]any)
	if !ok {
		return -1
	}
	return len(list)
}

// Without an object storage location, the chart's store keeps the snapshots
// in a volume, one that it makes or that the values name. Only Substrate and
// the Supervisors reach it.
func TestStore(t *testing.T) {
	for _, test := range []struct {
		values, claim  string
		made, together bool
	}{
		{values: "default", claim: "aviary-store", made: true, together: true},
		{values: "claim", claim: "objects"},
	} {
		objects := chart(t, test.values)
		store := find(objects, "Deployment", "aviary-store")
		pod := at(store, "spec", "template", "spec")
		if at(named(at(pod, "volumes"), "store"), "persistentVolumeClaim", "claimName") != test.claim {
			t.Errorf("%s: store volumes = %v, want the claim %s", test.values, at(pod, "volumes"), test.claim)
		}
		claim := find(objects, "PersistentVolumeClaim", "aviary-store")
		if (claim != nil) != test.made || (test.made && at(claim, "metadata", "annotations", "helm.sh/resource-policy") != "keep") {
			t.Errorf("%s: store claim = %v", test.values, claim)
		}
		if (at(pod, "affinity", "podAffinity") != nil) != test.together {
			t.Errorf("%s: store affinity = %v", test.values, at(pod, "affinity"))
		}
		if find(objects, "Secret", "aviary-store", "ate-system") == nil || find(objects, "Secret", "aviary-store", release) == nil {
			t.Errorf("%s: the store's key is not in both the release's namespace and ate-system", test.values)
		}
		from := at(find(objects, "NetworkPolicy", "aviary-store"), "spec", "ingress", 0, "from")
		if count(from) != 1 || !reflect.DeepEqual(at(from, 0, "podSelector", "matchExpressions", 0, "values"), []any{"ate-api-server", "atelet"}) {
			t.Errorf("%s: store reached from %v, want the API server and atelet", test.values, from)
		}
	}
	for _, values := range []string{"set", "external"} {
		if find(chart(t, values), "Deployment", "aviary-store") != nil {
			t.Errorf("%s: the chart has a store although the values name a location", values)
		}
	}
}

// The Supervisors keep the files of messages in the snapshots' object
// storage, under aviary/, or in one of their own, with its own key.
func TestFiles(t *testing.T) {
	key := func(secret string) map[string]string {
		return map[string]string{
			"AWS_ACCESS_KEY_ID":     "secret " + secret + " accessKeyId",
			"AWS_SECRET_ACCESS_KEY": "secret " + secret + " secretAccessKey",
		}
	}
	for _, test := range []struct {
		values, location, region, endpoint, pathStyle, secret string
		// store reports whether the Supervisors reach the chart's store.
		store bool
	}{
		{"default", "s3://aviary/aviary/", "us-east-1", "http://aviary-store.aviary-system.svc:7070", "true", "aviary-store", true},
		{"set", "s3://bucket/aviary/aviary/", "eu-west-1", "http://s3.example.com:9000", "true", "substrate-object-storage", false},
		{"external", "s3://bucket/aviary/", "us-east-1", "", "false", "object-storage", false},
		{"files", "s3://files/", "ap-northeast-2", "", "false", "aviary-files", false},
	} {
		objects := chart(t, test.values)
		env := variables(container(find(objects, "Deployment", "aviary-supervisor"), "supervisor"))
		want := key(test.secret)
		want["AVIARY_FILES_LOCATION"], want["AWS_REGION"], want["AWS_S3_USE_PATH_STYLE"] = test.location, test.region, test.pathStyle
		if test.endpoint != "" {
			want["AWS_ENDPOINT_URL"] = test.endpoint
		}
		for name, value := range want {
			if env[name] != value {
				t.Errorf("%s: %s = %q, want %q", test.values, name, env[name], value)
			}
		}
		if _, set := env["AWS_ENDPOINT_URL"]; set && test.endpoint == "" {
			t.Errorf("%s: AWS_ENDPOINT_URL = %q, want none", test.values, env["AWS_ENDPOINT_URL"])
		}
		if store := find(objects, "NetworkPolicy", "aviary-store"); store != nil {
			from := at(store, "spec", "ingress", 1, "from")
			reached := count(from) == 1 && at(from, 0, "podSelector", "matchLabels", "app.kubernetes.io/component") == "supervisor"
			if reached != test.store || (!test.store && count(at(store, "spec", "ingress")) != 1) {
				t.Errorf("%s: the store's ingress = %v, want the Supervisors in it: %v", test.values, at(store, "spec", "ingress"), test.store)
			}
		}
	}
	// The keys that the chart makes are where the Supervisors read them.
	set := chart(t, "set")
	if find(set, "Secret", "substrate-object-storage", release) == nil || find(set, "Secret", "substrate-object-storage", "ate-system") == nil {
		t.Error("set: the object storage's key is not in both the release's namespace and ate-system")
	}
	if secret := find(chart(t, "files"), "Secret", "aviary-files", release); at(secret, "stringData", "accessKeyId") != "AKIA1111" ||
		at(secret, "stringData", "secretAccessKey") != "another" {
		t.Errorf("files: the key of their storage = %v", secret)
	}
	account := find(set, "ServiceAccount", "aviary-supervisor")
	if at(account, "metadata", "annotations", "eks.amazonaws.com/role-arn") != "arn:aws:iam::012345678901:role/aviary-supervisor" {
		t.Errorf("set: the Supervisors' service account = %v, want the values' annotations", account)
	}
}

// The chart installs Substrate for the release's Supervisors, with the
// installation's values.
func TestSubstrate(t *testing.T) {
	for _, test := range []struct {
		values, registry, location, upload, detach, storageSecret, gvisor string
		storage                                                           map[string]string
		registryReplacement, credentialProvider                           bool
	}{
		{values: "default", registry: "ghcr.io/agent-substrate/substrate", location: "s3://aviary/", upload: "5m", detach: "30m",
			storageSecret: "aviary-store", gvisor: "gs://gvisor/",
			storage: map[string]string{"AWS_REGION": "us-east-1", "AWS_ENDPOINT_URL": "http://aviary-store.aviary-system.svc:7070", "AWS_S3_USE_PATH_STYLE": "true",
				"AWS_ACCESS_KEY_ID": "secret aviary-store accessKeyId", "AWS_SECRET_ACCESS_KEY": "secret aviary-store secretAccessKey"}},
		{values: "set", registry: "mirror.example.com/substrate", location: "s3://bucket/aviary/", upload: "1m", detach: "2h",
			storageSecret: "substrate-object-storage", gvisor: "s3://bucket/gvisor/",
			storage: map[string]string{"AWS_REGION": "eu-west-1", "AWS_ENDPOINT_URL": "http://s3.example.com:9000", "AWS_S3_USE_PATH_STYLE": "true",
				"AWS_ACCESS_KEY_ID": "secret substrate-object-storage accessKeyId", "AWS_SECRET_ACCESS_KEY": "secret substrate-object-storage secretAccessKey"},
			registryReplacement: true, credentialProvider: true},
	} {
		objects := chart(t, test.values)
		for _, object := range objects {
			if at(object, "metadata", "namespace") != "ate-system" && at(object, "metadata", "namespace") != "podcertificate-controller-system" {
				continue
			}
			switch object["kind"] {
			case "Deployment", "DaemonSet":
				pod := at(object, "spec", "template", "spec")
				for _, list := range []string{"containers", "initContainers"} {
					items, _ := at(pod, list).([]any)
					for _, item := range items {
						image := at(item, "image").(string)
						if !strings.HasPrefix(image, test.registry+"/") || !strings.Contains(image, ":v1.0.1@sha256:") {
							t.Errorf("%s: %v %v runs %s, want an image of the release at %s by digest",
								test.values, object["kind"], at(object, "metadata", "name"), image, test.registry)
						}
					}
				}
			}
		}
		if location := at(find(objects, "ConfigMap", "ate-api-server-envvars"), "data", "ATE_API_SNAPSHOT_LOCATION"); location != test.location {
			t.Errorf("%s: snapshot location = %v, want %s", test.values, location, test.location)
		}
		// atelet downloads the gVisor releases from the location in the
		// values, at their paths in gs://gvisor.
		releases := 0
		for _, version := range at(find(objects, "SandboxConfig", "gvisor-default"), "spec", "versions").([]any) {
			for arch, assets := range at(version, "assets").(map[string]any) {
				releases++
				if url := at(assets, "gvisor", "url").(string); !strings.HasPrefix(url, test.gvisor+"releases/release/") {
					t.Errorf("%s: gVisor release of %s for %s at %s, want one under %s", test.values, at(version, "name"), arch, url, test.gvisor)
				}
			}
		}
		if releases == 0 {
			t.Errorf("%s: SandboxConfig gvisor-default names no release of gVisor", test.values)
		}
		atelet := find(objects, "DaemonSet", "atelet")
		flags := args(container(atelet, "atelet"))
		for _, want := range []string{"--snapshot-upload-delay=" + test.upload, "--snapshot-detach-delay=" + test.detach} {
			if !slices.Contains(flags, want) {
				t.Errorf("%s: atelet args = %v, want %s", test.values, flags, want)
			}
		}
		replaced := slices.Contains(flags, "--localhost-registry-replacement=registry.example.com:5000")
		provided := slices.Contains(flags, "--image-credential-provider-bin-dir=/run/image-credential-provider/bin")
		volume := named(at(atelet, "spec", "template", "spec", "volumes"), "image-credential-provider-config")
		if replaced != test.registryReplacement || provided != test.credentialProvider || (volume != nil) != test.credentialProvider {
			t.Errorf("%s: atelet args = %v, credential provider volume %v", test.values, flags, volume)
		}

		api := find(objects, "Deployment", "ate-api-server")
		for _, workload := range []map[string]any{api, atelet} {
			storage := variables(container(workload, "objectstore-plugin"))
			if storage["ATE_STORAGE_BACKEND"] != "s3" {
				t.Errorf("%s: %v stores snapshots in %q, want s3", test.values, at(workload, "metadata", "name"), storage["ATE_STORAGE_BACKEND"])
			}
			for name, want := range test.storage {
				if storage[name] != want {
					t.Errorf("%s: %v object storage %s = %q, want %q", test.values, at(workload, "metadata", "name"), name, storage[name], want)
				}
			}
		}
		if owners := args(container(api, "ate-api-server")); !slices.Contains(owners,
			"--authz-bootstrap-owners=system:serviceaccount:ate-system:ate-client,system:serviceaccount:aviary-system:aviary-supervisor") {
			t.Errorf("%s: API server args = %v, want the Supervisors as owners", test.values, owners)
		}
		egress := args(container(find(objects, "Deployment", "atenet-egress"), "ext-proc"))
		for _, want := range []string{"--credential-provider-name=aviary.io",
			"--credential-provider-address=aviary-supervisor.aviary-system.svc:50051",
			"--credential-provider-server-name=aviary-supervisor.aviary-system.svc"} {
			if !slices.Contains(egress, want) {
				t.Errorf("%s: egress gateway args = %v, want %s", test.values, egress, want)
			}
		}
		router := args(container(find(objects, "Deployment", "atenet-router"), "atenet-router"))
		if !slices.Contains(router, "--ingress-allowed-spiffe-ids=spiffe://cluster.local/ns/ate-system/sa/atenet-client,spiffe://cluster.local/ns/aviary-system/sa/aviary-supervisor") {
			t.Errorf("%s: router args = %v, want the Supervisors let in", test.values, router)
		}
		// Of the release's namespace, only the Supervisors reach Substrate's
		// API.
		access := at(find(objects, "NetworkPolicy", "aviary-supervisor", "ate-system"), "spec")
		if at(access, "podSelector", "matchLabels", "app") != "ate-api-server" ||
			at(access, "ingress", 0, "from", 0, "namespaceSelector", "matchLabels", "kubernetes.io/metadata.name") != "aviary-system" ||
			at(access, "ingress", 0, "from", 0, "podSelector", "matchLabels", "app.kubernetes.io/component") != "supervisor" {
			t.Errorf("%s: access to Substrate's API = %v", test.values, access)
		}
	}

	objects := chart(t, "set")
	secret := find(objects, "Secret", "substrate-object-storage", "ate-system")
	if !reflect.DeepEqual(at(secret, "stringData"), map[string]any{"accessKeyId": "AKIA0000", "secretAccessKey": "a-secret"}) {
		t.Errorf("object storage Secret = %v", secret)
	}
	authentication := at(find(objects, "ConfigMap", "ate-api-authentication"), "data", "authentication.yaml").(string)
	if !strings.Contains(authentication, "issuer: https://oidc.example.com/id/0123") || strings.Contains(authentication, "discoveryTokenFile:") {
		t.Errorf("authentication = %s, want the issuer of the values, discovered publicly", authentication)
	}
	for _, name := range []string{"ate-api-server", "atelet"} {
		account := find(objects, "ServiceAccount", name)
		if at(account, "metadata", "annotations", "eks.amazonaws.com/role-arn") != "arn:aws:iam::111111111111:role/substrate" {
			t.Errorf("service account %s = %v, want the annotations of the values", name, at(account, "metadata"))
		}
	}
	if at(find(objects, "ConfigMap", "ate-otel-config"), "data", "OTEL_EXPORTER_OTLP_ENDPOINT") != "http://collector.example.com:4317" {
		t.Errorf("telemetry = %v", find(objects, "ConfigMap", "ate-otel-config"))
	}
	if find(chart(t, "external"), "Secret", "substrate-object-storage") != nil {
		t.Error("the chart makes the object storage's Secret although the values name one")
	}
}

// The chart declares the Space resource, whose definition outlives the
// release, and lets the Supervisors read the Spaces of their namespace and
// report their status, and nothing else in the cluster.
func TestSpaces(t *testing.T) {
	objects := chart(t, "default")
	definition := find(objects, "CustomResourceDefinition", "spaces.aviary.io")
	if definition == nil || at(definition, "metadata", "annotations", "helm.sh/resource-policy") != "keep" ||
		at(definition, "spec", "scope") != "Namespaced" {
		t.Fatalf("the definition of Space = %v, want a namespaced one that the release keeps", definition)
	}
	// The roles and the secret store are in the schema, which keeps them from
	// being pruned.
	spec := at(definition, "spec", "versions", 0, "schema", "openAPIV3Schema", "properties", "spec", "properties")
	for _, roles := range []string{"editors", "members"} {
		if at(spec, roles, "items", "properties", "claim") == nil || at(spec, roles, "items", "properties", "values") == nil {
			t.Errorf("the spec of a Space has no %s: %v", roles, spec)
		}
	}
	vault := at(spec, "secretProvider", "properties", "vault", "properties")
	for _, field := range []string{"address", "mount", "path", "token"} {
		if at(vault, field) == nil {
			t.Errorf("the secret store of a Space has no %s: %v", field, vault)
		}
	}
	role := find(objects, "Role", "aviary-supervisor", "aviary-system")
	want := []any{
		map[string]any{"apiGroups": []any{"aviary.io"}, "resources": []any{"spaces"}, "verbs": []any{"get", "list", "watch"}},
		map[string]any{"apiGroups": []any{"aviary.io"}, "resources": []any{"spaces/status"}, "verbs": []any{"get", "patch", "update"}},
		map[string]any{"apiGroups": []any{""}, "resources": []any{"secrets"}, "verbs": []any{"get"}},
	}
	if !reflect.DeepEqual(at(role, "rules"), want) {
		t.Errorf("the Supervisors' rules = %v, want %v", at(role, "rules"), want)
	}
	if bound := find(objects, "RoleBinding", "aviary-supervisor", "aviary-system"); at(bound, "roleRef", "name") != "aviary-supervisor" {
		t.Errorf("the Supervisors' role binding = %v", bound)
	}
	if roles := find(objects, "ClusterRoleBinding", "aviary-supervisor"); roles != nil {
		t.Errorf("the Supervisors have a cluster role: %v", roles)
	}
	supervisor := find(objects, "Deployment", "aviary-supervisor", "aviary-system")
	if at(supervisor, "spec", "template", "spec", "automountServiceAccountToken") != true {
		t.Error("the Supervisors have no token for the cluster's API")
	}
	for _, variable := range at(container(supervisor, "supervisor"), "env").([]any) {
		if at(variable, "name") == "AVIARY_NAMESPACE" && at(variable, "valueFrom", "fieldRef", "fieldPath") != "metadata.namespace" {
			t.Errorf("AVIARY_NAMESPACE = %v, want the pod's namespace", variable)
		}
	}
}
