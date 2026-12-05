// Package secrettest makes encryption keys for tests.
package secrettest

import (
	"crypto/rand"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"aviary/supervisor/internal/secret"
	"aviary/supervisor/internal/store"
)

// Keys returns the keys of a new directory, which has a key k1, the current
// one.
func Keys(t testing.TB) *secret.Keys {
	t.Helper()
	dir := t.TempDir()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "k1"), []byte(base64.StdEncoding.EncodeToString(key)), 0o600); err != nil {
		t.Fatal(err)
	}
	keys, err := secret.Load(dir, "k1")
	if err != nil {
		t.Fatal(err)
	}
	return keys
}

// Sealed returns the value sealed for the place, as the store keeps it.
func Sealed(t testing.TB, keys *secret.Keys, value, place string) store.Credential {
	t.Helper()
	sealed, err := keys.Seal(value, place)
	if err != nil {
		t.Fatal(err)
	}
	return store.Credential{Sealed: sealed}
}
