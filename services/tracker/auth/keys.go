// Package auth verifies access tokens locally, with public keys fetched from
// Identity, so Tracker keeps checking tokens while Identity is stopped.
package auth

import (
	"context"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	identitypb "tracker/gen/go/identity"
)

var (
	// ErrUnknownKey means the token names a key Identity does not have: the token is not valid.
	ErrUnknownKey = errors.New("unknown signing key")
	// ErrKeysUnavailable means the key is not known here and Identity cannot be asked right now.
	ErrKeysUnavailable = errors.New("signing keys unavailable")
)

// minRefreshGap limits how often an unknown key id may cause a call to Identity,
// so a caller sending junk tokens cannot turn Tracker into a way to hammer Identity.
const minRefreshGap = 10 * time.Second

// KeySource is where public keys come from (*members.IdentityClient fits).
type KeySource interface {
	SigningKeys(ctx context.Context) ([]*identitypb.SigningKey, error)
}

// Keys holds Identity's public keys in memory, backed by a saved copy on disk.
type Keys struct {
	source KeySource
	file   string
	minGap time.Duration
	now    func() time.Time

	mu   sync.RWMutex
	keys map[string]*rsa.PublicKey

	refreshMu   sync.Mutex
	lastAttempt time.Time
	lastErr     error
}

func NewKeys(source KeySource, file string) *Keys {
	return &Keys{
		source: source,
		file:   file,
		minGap: minRefreshGap,
		now:    time.Now,
		keys:   map[string]*rsa.PublicKey{},
	}
}

// Load fills the key set at startup: from Identity if it answers, otherwise from the
// copy saved on an earlier run. It never fails; with no keys at all, Tracker still
// starts and keeps trying whenever it meets a key id it does not know.
func (k *Keys) Load(ctx context.Context) {
	err := k.refreshIfAllowed(ctx)
	if err == nil {
		slog.Info("signing keys loaded from Identity", "keys", k.count())
		return
	}
	slog.Warn("could not fetch signing keys from Identity; trying the saved copy", "error", err)

	entries, readErr := readFile(k.file)
	if readErr == nil {
		var keys map[string]*rsa.PublicKey
		if keys, readErr = parseKeys(entries); readErr == nil {
			k.set(keys)
			slog.Info("signing keys loaded from the saved copy", "file", k.file, "keys", len(keys))
			return
		}
	}
	slog.Warn("no saved signing keys either; tokens cannot be verified until Identity is reachable",
		"file", k.file, "error", readErr)
}

// Key returns the public key with the given id. An id it does not know triggers one
// refresh from Identity (at most once per minRefreshGap).
func (k *Keys) Key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	if key := k.lookup(kid); key != nil {
		return key, nil
	}
	err := k.refreshIfAllowed(ctx)
	if key := k.lookup(kid); key != nil {
		return key, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrKeysUnavailable, err)
	}
	return nil, ErrUnknownKey
}

// refreshIfAllowed fetches keys from Identity unless it did so less than minGap ago, in
// which case it returns the outcome of that last attempt. Callers that miss at the same
// time wait here for one shared attempt.
func (k *Keys) refreshIfAllowed(ctx context.Context) error {
	k.refreshMu.Lock()
	defer k.refreshMu.Unlock()

	if !k.lastAttempt.IsZero() && k.now().Sub(k.lastAttempt) < k.minGap {
		return k.lastErr
	}
	k.lastAttempt = k.now()
	k.lastErr = k.fetch(ctx)
	return k.lastErr
}

func (k *Keys) fetch(ctx context.Context) error {
	list, err := k.source.SigningKeys(ctx)
	if err != nil {
		return err
	}
	entries := make([]savedKey, 0, len(list))
	for _, key := range list {
		entries = append(entries, savedKey{Kid: key.GetKid(), PublicKey: key.GetPublicKey()})
	}
	keys, err := parseKeys(entries)
	if err != nil {
		return err
	}
	k.set(keys)
	if err := writeFile(k.file, entries); err != nil {
		slog.Warn("could not save a copy of the signing keys", "file", k.file, "error", err)
	}
	return nil
}

func (k *Keys) lookup(kid string) *rsa.PublicKey {
	k.mu.RLock()
	defer k.mu.RUnlock()
	return k.keys[kid]
}

func (k *Keys) set(keys map[string]*rsa.PublicKey) {
	k.mu.Lock()
	k.keys = keys
	k.mu.Unlock()
}

func (k *Keys) count() int {
	k.mu.RLock()
	defer k.mu.RUnlock()
	return len(k.keys)
}

// ---- the saved copy ----

type savedKey struct {
	Kid       string `json:"kid"`
	PublicKey string `json:"public_key"`
}

type savedFile struct {
	Keys []savedKey `json:"keys"`
}

func parseKeys(entries []savedKey) (map[string]*rsa.PublicKey, error) {
	keys := make(map[string]*rsa.PublicKey, len(entries))
	for _, e := range entries {
		key, err := parsePublicKey(e.PublicKey)
		if err != nil {
			slog.Warn("skipping a signing key that cannot be read", "kid", e.Kid, "error", err)
			continue
		}
		keys[e.Kid] = key
	}
	if len(keys) == 0 {
		return nil, errors.New("no usable signing keys")
	}
	return keys, nil
}

func parsePublicKey(text string) (*rsa.PublicKey, error) {
	block, _ := pem.Decode([]byte(text))
	if block == nil {
		return nil, errors.New("not PEM text")
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	key, ok := parsed.(*rsa.PublicKey)
	if !ok {
		return nil, errors.New("not an RSA key")
	}
	return key, nil
}

func readFile(path string) ([]savedKey, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var saved savedFile
	if err := json.Unmarshal(data, &saved); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return saved.Keys, nil
}

// writeFile saves the keys through a temporary file, so a crash cannot leave half a file.
func writeFile(path string, entries []savedKey) error {
	data, err := json.MarshalIndent(savedFile{Keys: entries}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
