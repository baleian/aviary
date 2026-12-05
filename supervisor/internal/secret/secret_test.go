package secret_test

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"aviary/supervisor/internal/secret"
)

// write writes a new key named name into dir.
func write(t *testing.T, dir, name string) {
	t.Helper()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(base64.StdEncoding.EncodeToString(key)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A sealed value opens for its place only, also after the current key
// changes, and a Supervisor that started before a key was added opens what
// another sealed with it.
func TestKeys(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, dir, "k1")
	if err := os.Mkdir(filepath.Join(dir, "..data"), 0o700); err != nil {
		t.Fatal(err)
	}
	keys, err := secret.Load(dir, "k1")
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := keys.Seal("sk-a-key", "providers/1/api_key")
	if err != nil {
		t.Fatal(err)
	}
	if opened, err := keys.Open(sealed, "providers/1/api_key"); err != nil || opened != "sk-a-key" {
		t.Errorf("Open = %q, %v", opened, err)
	}
	if _, err := keys.Open(sealed, "providers/2/api_key"); !errors.Is(err, secret.ErrSealed) {
		t.Errorf("Open for another place: %v, want ErrSealed", err)
	}
	changed := append([]byte{}, sealed...)
	changed[len(changed)-1] ^= 1
	if _, err := keys.Open(changed, "providers/1/api_key"); !errors.Is(err, secret.ErrSealed) {
		t.Errorf("Open of a changed value: %v, want ErrSealed", err)
	}

	write(t, dir, "k2")
	rotated, err := secret.Load(dir, "k2")
	if err != nil {
		t.Fatal(err)
	}
	newer, err := rotated.Seal("sk-another-key", "providers/1/api_key")
	if err != nil {
		t.Fatal(err)
	}
	if opened, err := keys.Open(newer, "providers/1/api_key"); err != nil || opened != "sk-another-key" {
		t.Errorf("Open with a key added since Load = %q, %v", opened, err)
	}
	if opened, err := rotated.Open(sealed, "providers/1/api_key"); err != nil || opened != "sk-a-key" {
		t.Errorf("Open with the key before = %q, %v", opened, err)
	}
	if err := os.Remove(filepath.Join(dir, "k1")); err != nil {
		t.Fatal(err)
	}
	if _, err := secret.Load(dir, "k1"); err == nil {
		t.Error("Load with a current key that is gone succeeded")
	}
}

// Every entry of the directory must be a key.
func TestKeysAreChecked(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "k1"), []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := secret.Load(dir, "k1"); err == nil {
		t.Error("Load took a key that is not 32 bytes")
	}
	if _, err := secret.Load(filepath.Join(dir, "none"), "k1"); err == nil {
		t.Error("Load took a directory that does not exist")
	}
}
