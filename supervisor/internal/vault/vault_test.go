package vault_test

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/hashicorp/vault/api"

	"aviary/supervisor/internal/vault"
)

// openbao returns the address of the OpenBao of the tests, whose root token
// is "test".
func openbao(t *testing.T) string {
	t.Helper()
	address := os.Getenv("AVIARY_TEST_OPENBAO_URL")
	if address == "" {
		t.Skip("AVIARY_TEST_OPENBAO_URL is not set: run the tests with `make test-supervisor`")
	}
	return address
}

// put puts the values into the secret at path, with the root token.
func put(t *testing.T, address, path string, values map[string]any) {
	t.Helper()
	config := api.DefaultConfig()
	config.Address = address
	client, err := api.NewClient(config)
	if err != nil {
		t.Fatal(err)
	}
	client.SetToken("test")
	if _, err := client.KVv2("secret").Put(context.Background(), path, values); err != nil {
		t.Fatal(err)
	}
}

// secrets holds a Kubernetes Secret's keys, as a fake of the cluster.
type secrets map[string]string

func (s secrets) Secret(_ context.Context, name, key string) (string, error) {
	value, found := s[name+"/"+key]
	if !found {
		return "", errors.New("no such Secret")
	}
	return value, nil
}

// A store's values are read with its token, from a Secret or in plain text,
// and kept for a while: a change shows once that while is over.
func TestReader(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	address := openbao(t)
	path := "team-" + uuid.NewString()
	put(t, address, path, map[string]any{"openai": "sk-1", "count": 1})
	reader := vault.NewReader(secrets{"store/token": "test"}, 500*time.Millisecond)
	store := vault.Store{Address: address, Path: path, Token: vault.Token{SecretRef: &vault.SecretRef{Name: "store", Key: "token"}}}

	if value, err := reader.Value(ctx, store, "openai"); err != nil || value != "sk-1" {
		t.Errorf("Value = %q, %v", value, err)
	}
	if _, err := reader.Value(ctx, store, "count"); !errors.Is(err, vault.ErrNoKey) {
		t.Errorf("the value of a key that is not text: %v, want ErrNoKey", err)
	}
	if _, err := reader.Value(ctx, store, "none"); !errors.Is(err, vault.ErrNoKey) {
		t.Errorf("the value of a key that the store does not have: %v, want ErrNoKey", err)
	}
	put(t, address, path, map[string]any{"openai": "sk-2"})
	if value, err := reader.Value(ctx, store, "openai"); err != nil || value != "sk-1" {
		t.Errorf("Value right after a change = %q, %v, want the kept sk-1", value, err)
	}
	time.Sleep(time.Second)
	if value, err := reader.Value(ctx, store, "openai"); err != nil || value != "sk-2" {
		t.Errorf("Value a while after a change = %q, %v, want sk-2", value, err)
	}

	plain := store
	plain.Token = vault.Token{Value: "test"}
	if value, err := reader.Value(ctx, plain, "openai"); err != nil || value != "sk-2" {
		t.Errorf("Value with a token in plain text = %q, %v", value, err)
	}
	for name, failing := range map[string]vault.Store{
		"a wrong token":           {Address: address, Path: path, Token: vault.Token{Value: "wrong"}},
		"a Secret that is not":    {Address: address, Path: path, Token: vault.Token{SecretRef: &vault.SecretRef{Name: "none", Key: "token"}}},
		"a path that has nothing": {Address: address, Path: "nothing-" + uuid.NewString(), Token: vault.Token{Value: "test"}},
	} {
		if _, err := reader.Values(ctx, failing); err == nil {
			t.Errorf("%s: read the store", name)
		}
	}
}
