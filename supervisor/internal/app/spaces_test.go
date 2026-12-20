package app

import (
	"context"
	"encoding/base64"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/google/uuid"
	vaultapi "github.com/hashicorp/vault/api"
	credprovider "go.ate.dev/substrate/api/credprovider/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/gateway"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/spaces"
)

func init() {
	spacesEvery = 100 * time.Millisecond
}

// declaring returns an installation whose Supervisors follow the Space
// resources of a fake cluster.
func declaring(t *testing.T) (*installation, *dynamicfake.FakeDynamicClient) {
	t.Helper()
	i := install(t)
	client := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{spaces.Resource: "SpaceList", {Version: "v1", Resource: "secrets"}: "SecretList"})
	i.declared = &declared{client: client, namespace: "aviary-system"}
	return i, client
}

// declare creates the Space, with the spec if one is given.
func declare(t *testing.T, client *dynamicfake.FakeDynamicClient, name string, spec ...map[string]any) {
	t.Helper()
	space := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "aviary.io/v1alpha1", "kind": "Space",
		"metadata": map[string]any{"name": name, "namespace": "aviary-system"}, "spec": map[string]any{},
	}}
	if len(spec) > 0 {
		space.Object["spec"] = spec[0]
	}
	if _, err := client.Resource(spaces.Resource).Namespace("aviary-system").Create(context.Background(), space, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
}

// atespaceOf returns the atespace that the Space's status names, if it is
// ready.
func atespaceOf(t *testing.T, client *dynamicfake.FakeDynamicClient, name string) string {
	t.Helper()
	read, err := client.Resource(spaces.Resource).Namespace("aviary-system").Get(context.Background(), name, metav1.GetOptions{})
	if err != nil {
		return ""
	}
	conditions, _, _ := unstructured.NestedSlice(read.Object, "status", "conditions")
	for _, condition := range conditions {
		if fields, _ := condition.(map[string]any); fields["type"] == "Ready" && fields["status"] == "True" {
			atespace, _, _ := unstructured.NestedString(read.Object, "status", "atespace")
			return atespace
		}
	}
	return ""
}

// A Space makes a space with an atespace of its own, in which the sessions
// of the space's agents have their sandboxes. Once the Space is gone, so is
// the space with all that is in it. The default space stays.
func TestSpacesFollowTheirDeclarations(t *testing.T) {
	t.Parallel()
	i, client := declaring(t)
	s := i.supervisor()
	declare(t, client, "team-a")
	declare(t, client, spaces.DefaultName)
	var atespace string
	eventually(t, "team-a is ready", func() bool {
		atespace = atespaceOf(t, client, "team-a")
		return atespace != ""
	})
	if !strings.HasPrefix(atespace, "team-a-") || !i.service.Atespace(atespace) {
		t.Errorf("the atespace of team-a = %q, want team-a- and a suffix, and to exist", atespace)
	}
	eventually(t, "the default Space is ready", func() bool { return atespaceOf(t, client, spaces.DefaultName) == "aviary" })
	var listed v1.Spaces
	if s.request("GET", "/v1/spaces", "", &listed); len(listed.Spaces) != 2 || listed.Spaces[1].Name != "team-a" {
		t.Errorf("spaces = %+v, want default and team-a", listed)
	}

	provider := s.create("/v1/providers", `{"space": "team-a", "name": "models", "url": "https://models.example.com/v1", "api_key": {"secret": {"value": "sk-a-key"}}}`)
	elsewhere := s.create("/v1/providers", `{"name": "models", "url": "https://models.example.com/v1"}`)
	if code := s.refused(http.StatusBadRequest, "POST", "/v1/agents", `{"space": "team-a", "name": "an agent", "harness": "opencode", "model": "a-model", "provider": "`+elsewhere+`"}`); code != "invalid_request" {
		t.Errorf("an agent with a provider of another space: %s, want invalid_request", code)
	}
	agent := s.create("/v1/agents", `{"space": "team-a", "name": "an agent", "harness": "opencode", "model": "a-model", "provider": "`+provider+`"}`)
	remote := s.remote(agent, a2a.TransportProtocolHTTPJSON)
	sent := tell(t, remote, saying("", "hello"))
	given := s.service.TurnWith(t, string(sent.ID))
	if !strings.HasPrefix(given.Sandbox, atespace+"/session-") {
		t.Errorf("the sandbox = %s, want it in %s", given.Sandbox, atespace)
	}
	given.Tell("started", started)

	// The egress gateway gives the provider's key to the sandbox in the
	// space's atespace, and to no sandbox of that name elsewhere.
	host, err := sandbox.HostOf("https://models.example.com/v1")
	if err != nil {
		t.Fatal(err)
	}
	key := gateway.ProviderKey(uuid.MustParse(provider), host)
	answer, err := s.gateway.FetchSecret(context.Background(), &credprovider.FetchSecretRequest{
		Uri: key, ActorSpiffeId: "spiffe://substrate-actor.local/actor/" + given.Sandbox,
	})
	if err != nil || string(answer.GetOpaqueBytes()) != "sk-a-key" {
		t.Errorf("FetchSecret for the space's sandbox = %v, %v", answer, err)
	}
	if _, err := s.gateway.FetchSecret(context.Background(), &credprovider.FetchSecretRequest{
		Uri: key, ActorSpiffeId: "spiffe://substrate-actor.local/actor/aviary/" + strings.TrimPrefix(given.Sandbox, atespace+"/"),
	}); status.Code(err) != codes.PermissionDenied {
		t.Errorf("FetchSecret for a sandbox of that name in another atespace: %v, want PermissionDenied", err)
	}

	if err := client.Resource(spaces.Resource).Namespace("aviary-system").Delete(context.Background(), "team-a", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	given.Stopped(t)
	if !i.service.Atespace(atespace) {
		t.Fatal("space removed before its running turn stopped")
	}
	given.Tell("finished", map[string]string{"stop_reason": "cancelled"})
	eventually(t, "team-a is emptied", func() bool { return !i.service.Atespace(atespace) })
	if status := s.request("GET", "/v1/agents/"+agent, "", nil); status != http.StatusNotFound {
		t.Errorf("GET the agent of the deleted space: status %d, want 404", status)
	}
	var session v1.Session
	if s.request("GET", "/v1/sessions/"+sent.ContextID, "", &session); session.EndedAt == nil {
		t.Errorf("the session of the deleted space = %+v, want it ended", session)
	}
	if status := s.request("GET", "/v1/providers/"+provider, "", nil); status != http.StatusNotFound {
		t.Errorf("GET the provider of the deleted space: status %d, want 404", status)
	}
	if s.request("GET", "/v1/spaces", "", &listed); len(listed.Spaces) != 1 || listed.Spaces[0].Name != spaces.DefaultName {
		t.Errorf("spaces after team-a is deleted = %+v, want only the default space", listed)
	}

	// A space of the same name later has an atespace of a new name.
	declare(t, client, "team-a")
	eventually(t, "team-a is ready again", func() bool {
		again := atespaceOf(t, client, "team-a")
		return again != "" && again != atespace
	})
}

// openbao returns the address of the OpenBao of the tests, whose root token
// is "test", with the values put into the secret at path.
func openbao(t *testing.T, path string, values map[string]any) string {
	t.Helper()
	address := os.Getenv("AVIARY_TEST_OPENBAO_URL")
	if address == "" {
		t.Skip("AVIARY_TEST_OPENBAO_URL is not set: run the tests with `make test-supervisor`")
	}
	config := vaultapi.DefaultConfig()
	config.Address = address
	client, err := vaultapi.NewClient(config)
	if err != nil {
		t.Fatal(err)
	}
	client.SetToken("test")
	if _, err := client.KVv2("secret").Put(context.Background(), path, values); err != nil {
		t.Fatal(err)
	}
	return address
}

// condition returns the status of the Space's condition of the type, and
// its message.
func condition(t *testing.T, client *dynamicfake.FakeDynamicClient, name, kind string) (string, string) {
	t.Helper()
	read, err := client.Resource(spaces.Resource).Namespace("aviary-system").Get(context.Background(), name, metav1.GetOptions{})
	if err != nil {
		return "", ""
	}
	conditions, _, _ := unstructured.NestedSlice(read.Object, "status", "conditions")
	for _, each := range conditions {
		if fields, _ := each.(map[string]any); fields["type"] == kind {
			status, _ := fields["status"].(string)
			message, _ := fields["message"].(string)
			return status, message
		}
	}
	return "", ""
}

// A Space's secret store, with its token in a Secret, gives the values of its
// space by their keys: the API takes a key of the store that has a value, and
// the egress gateway puts the value into the requests. The Space reports
// whether the Supervisors read the store, and a check tells which keys that
// the space's values name it has.
func TestSecretStoresOfSpaces(t *testing.T) {
	t.Parallel()
	i, client := declaring(t)
	path := "team-" + uuid.NewString()
	address := openbao(t, path, map[string]any{"openai": "sk-from-the-store"})
	s := i.supervisor()
	token := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Secret", "metadata": map[string]any{"name": "store-token", "namespace": "aviary-system"},
		"data": map[string]any{"token": base64.StdEncoding.EncodeToString([]byte("test"))},
	}}
	if _, err := client.Resource(schema.GroupVersionResource{Version: "v1", Resource: "secrets"}).Namespace("aviary-system").
		Create(context.Background(), token, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	store := func(token map[string]any) map[string]any {
		return map[string]any{"secretProvider": map[string]any{"vault": map[string]any{"address": address, "path": path, "token": token}}}
	}
	declare(t, client, "team-a", store(map[string]any{"secretRef": map[string]any{"name": "store-token", "key": "token"}}))
	declare(t, client, "team-b", store(map[string]any{"value": "a-wrong-token"}))
	eventually(t, "team-a reads its store", func() bool {
		status, _ := condition(t, client, "team-a", "SecretProviderReady")
		return status == "True"
	})
	eventually(t, "team-b reports that it cannot read its store", func() bool {
		status, message := condition(t, client, "team-b", "SecretProviderReady")
		return status == "False" && message != ""
	})

	for _, body := range []string{
		`{"space": "team-a", "name": "models", "url": "https://models.example.com/v1", "api_key": {"secret": {"key": "none"}}}`,
		`{"space": "team-b", "name": "models", "url": "https://models.example.com/v1", "api_key": {"secret": {"key": "openai"}}}`,
		`{"name": "models", "url": "https://models.example.com/v1", "api_key": {"secret": {"key": "openai"}}}`,
		`{"space": "team-a", "name": "models", "url": "https://models.example.com/v1", "api_key": {"secret": {"key": "openai", "value": "sk"}}}`,
	} {
		if code := s.refused(http.StatusBadRequest, "POST", "/v1/providers", body); code != "invalid_request" {
			t.Errorf("%s: %s, want invalid_request", body, code)
		}
	}
	var listed v1.Spaces
	s.request("GET", "/v1/spaces", "", &listed)
	vaultOf := func(name string) *v1.VaultSecret {
		for _, space := range listed.Spaces {
			if space.Name == name && space.SecretProvider != nil {
				return space.SecretProvider.Vault
			}
		}
		return nil
	}
	for _, name := range []string{"team-a", "team-b"} {
		if store := vaultOf(name); store == nil || *store != (v1.VaultSecret{Address: address, Mount: "secret", Path: path}) {
			t.Errorf("the secret store of %s = %+v", name, store)
		}
	}
	if store := vaultOf("default"); store != nil {
		t.Errorf("the default space has a secret store: %+v", store)
	}
	provider := s.create("/v1/providers", `{"space": "team-a", "name": "models", "url": "https://models.example.com/v1",
		"api_key": {"secret": {"key": "openai"}}}`)
	var shown v1.Provider
	if s.request("GET", "/v1/providers/"+provider, "", &shown); shown.APIKey == nil || shown.APIKey.Secret == nil || shown.APIKey.Secret.Key != "openai" {
		t.Errorf("the provider = %+v, want its key named in the store", shown)
	}
	agent := s.create("/v1/agents", `{"space": "team-a", "name": "an agent", "harness": "opencode", "model": "a-model", "provider": "`+provider+`"}`)
	sent := tell(t, s.remote(agent, a2a.TransportProtocolHTTPJSON), saying("", "hello"))
	given := s.service.TurnWith(t, string(sent.ID))
	given.Tell("started", started)
	host, err := sandbox.HostOf("https://models.example.com/v1")
	if err != nil {
		t.Fatal(err)
	}
	answer, err := s.gateway.FetchSecret(context.Background(), &credprovider.FetchSecretRequest{
		Uri: gateway.ProviderKey(uuid.MustParse(provider), host), ActorSpiffeId: "spiffe://substrate-actor.local/actor/" + given.Sandbox,
	})
	if err != nil || string(answer.GetOpaqueBytes()) != "sk-from-the-store" {
		t.Errorf("FetchSecret = %q, %v, want the value in the store", answer.GetOpaqueBytes(), err)
	}

	check := func(space string, reached bool, keys ...v1.SecretKey) {
		t.Helper()
		var checked v1.SecretStoreCheck
		if status := s.request("POST", "/v1/spaces/"+space+"/secret-store/check", "", &checked); status != http.StatusOK ||
			checked.Reached != reached || (checked.Reason == "") != reached || !slices.Equal(checked.Keys, keys) {
			t.Errorf("the check of the store of %s = %d %+v, want reached %t and keys %+v", space, status, checked, reached, keys)
		}
	}
	check("team-a", true, v1.SecretKey{Key: "openai", Present: true})
	// The check reads the store anew.
	openbao(t, path, map[string]any{"other": "sk-other"})
	check("team-a", true, v1.SecretKey{Key: "openai"})
	check("team-b", false)
	if code := s.refused(http.StatusNotFound, "POST", "/v1/spaces/default/secret-store/check", ""); code != "not_found" {
		t.Errorf("check the store of a space without one: %s, want not_found", code)
	}
}
