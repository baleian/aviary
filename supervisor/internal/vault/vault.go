// Package vault reads the values that a space keeps in its secret store: a
// Vault or OpenBao server whose KV version 2 secrets engine holds them, as the
// keys of a secret at a path that the space declares.
package vault

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/hashicorp/vault/api"
)

// Store is a space's secret store, as the space declares it.
type Store struct {
	Address string `json:"address"`
	// Mount is the mount path of the KV version 2 secrets engine, "secret"
	// if it is empty.
	Mount string `json:"mount,omitempty"`
	// Path is the path of the secret, below the mount, whose keys hold the
	// space's values.
	Path  string `json:"path"`
	Token Token  `json:"token"`
}

// Token is the token with which the Supervisors read the store: from a
// Kubernetes Secret in the installation's namespace, or in plain text.
type Token struct {
	SecretRef *SecretRef `json:"secretRef,omitempty"`
	Value     string     `json:"value,omitempty"`
}

// SecretRef names a key of a Kubernetes Secret.
type SecretRef struct {
	Name string `json:"name"`
	Key  string `json:"key"`
}

// Secrets reads the Kubernetes Secrets of the installation's namespace.
type Secrets interface {
	Secret(ctx context.Context, name, key string) (string, error)
}

// DefaultMount is the mount path of a store's secrets engine that the store
// does not name.
const DefaultMount = "secret"

// ErrNoKey means that the store's secret has no value under a key.
var ErrNoKey = errors.New("the secret store has no such key")

// Reader reads the values of stores, and keeps what it read for a while, so
// that the requests of a turn do not each ask the store.
type Reader struct {
	secrets Secrets
	keep    time.Duration
	mu      sync.Mutex
	read    map[string]read
}

type read struct {
	values map[string]string
	at     time.Time
}

// NewReader returns a reader that keeps what it reads for keep, and reads
// the stores' tokens from secrets, or from none if it is nil.
func NewReader(secrets Secrets, keep time.Duration) *Reader {
	return &Reader{secrets: secrets, keep: keep, read: map[string]read{}}
}

// Value returns the value of the key in the store. A value that the store no
// longer has, or has changed, is read anew within the time that the reader
// keeps values.
func (r *Reader) Value(ctx context.Context, store Store, key string) (string, error) {
	values, err := r.Values(ctx, store)
	if err != nil {
		return "", err
	}
	value, found := values[key]
	if !found {
		return "", fmt.Errorf("%w: %q", ErrNoKey, key)
	}
	return value, nil
}

// Values returns the values of the store's secret, by their keys.
func (r *Reader) Values(ctx context.Context, store Store) (map[string]string, error) {
	r.mu.Lock()
	kept, found := r.read[r.name(store)]
	r.mu.Unlock()
	if found && time.Since(kept.at) < r.keep {
		return kept.values, nil
	}
	return r.Read(ctx, store)
}

// Read reads the values of the store's secret anew, by their keys, and keeps
// them for Values.
func (r *Reader) Read(ctx context.Context, store Store) (map[string]string, error) {
	token, err := r.token(ctx, store.Token)
	if err != nil {
		return nil, err
	}
	config := api.DefaultConfig()
	config.Address, config.Timeout = store.Address, 10*time.Second
	client, err := api.NewClient(config)
	if err != nil {
		return nil, err
	}
	client.SetToken(token)
	mount := store.Mount
	if mount == "" {
		mount = DefaultMount
	}
	secret, err := client.KVv2(mount).Get(ctx, store.Path)
	if err != nil {
		return nil, fmt.Errorf("read %s/%s of %s: %w", mount, store.Path, store.Address, err)
	}
	values := map[string]string{}
	for key, value := range secret.Data {
		if text, ok := value.(string); ok {
			values[key] = text
		}
	}
	r.mu.Lock()
	r.read[r.name(store)] = read{values: values, at: time.Now()}
	r.mu.Unlock()
	return values, nil
}

// token returns the token with which to read a store.
func (r *Reader) token(ctx context.Context, token Token) (string, error) {
	switch {
	case token.SecretRef != nil && r.secrets != nil:
		return r.secrets.Secret(ctx, token.SecretRef.Name, token.SecretRef.Key)
	case token.SecretRef != nil:
		return "", errors.New("the store's token is in a Kubernetes Secret, which the Supervisor cannot read here")
	case token.Value == "":
		return "", errors.New("the store has no token")
	}
	return token.Value, nil
}

// name names what the reader read from the store, by all that the store's
// declaration says, so that a changed declaration is read anew.
func (r *Reader) name(store Store) string {
	sum := sha256.New()
	for _, part := range []string{store.Address, store.Mount, store.Path, store.Token.Value} {
		sum.Write([]byte(part))
		sum.Write([]byte{0})
	}
	if ref := store.Token.SecretRef; ref != nil {
		sum.Write([]byte(ref.Name + "\x00" + ref.Key))
	}
	return hex.EncodeToString(sum.Sum(nil))
}

// ErrNoStore means that a space has no secret store.
var ErrNoStore = errors.New("the space declares no secret store")

// Stores reads the values of the spaces' secret stores, by the spaces'
// names. A nil *Stores has none.
type Stores struct {
	reader *Reader
	of     func(space string) (Store, bool)
}

// NewStores returns the stores that of tells, which the reader reads.
func NewStores(reader *Reader, of func(space string) (Store, bool)) *Stores {
	return &Stores{reader: reader, of: of}
}

// Of returns the secret store of the space, as the space declares it, if it
// has one.
func (s *Stores) Of(space string) (Store, bool) {
	if s == nil {
		return Store{}, false
	}
	return s.of(space)
}

// Has reports whether the space has a secret store.
func (s *Stores) Has(space string) bool {
	if s == nil {
		return false
	}
	_, found := s.of(space)
	return found
}

// Value returns the value of the key in the space's secret store.
func (s *Stores) Value(ctx context.Context, space, key string) (string, error) {
	if s == nil {
		return "", ErrNoStore
	}
	store, found := s.of(space)
	if !found {
		return "", ErrNoStore
	}
	return s.reader.Value(ctx, store, key)
}

// Keys reads the space's secret store anew, and returns the keys that it has
// values under, without the values.
func (s *Stores) Keys(ctx context.Context, space string) (map[string]bool, error) {
	if s == nil {
		return nil, ErrNoStore
	}
	store, found := s.of(space)
	if !found {
		return nil, ErrNoStore
	}
	values, err := s.reader.Read(ctx, store)
	if err != nil {
		return nil, err
	}
	keys := make(map[string]bool, len(values))
	for key := range values {
		keys[key] = true
	}
	return keys, nil
}
