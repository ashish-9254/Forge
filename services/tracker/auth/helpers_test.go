package auth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	identitypb "tracker/gen/go/identity"
)

// fakeSource stands in for Identity: it hands out the keys it is given, or an error.
type fakeSource struct {
	mu    sync.Mutex
	keys  []*identitypb.SigningKey
	err   error
	calls int
}

func (f *fakeSource) SigningKeys(context.Context) ([]*identitypb.SigningKey, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	return f.keys, nil
}

func (f *fakeSource) set(keys []*identitypb.SigningKey, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys, f.err = keys, err
}

func (f *fakeSource) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

var (
	keyOnce    sync.Once
	keyA, keyB *rsa.PrivateKey
)

// testKeys returns two RSA key pairs, generated once for the whole test run.
func testKeys() (*rsa.PrivateKey, *rsa.PrivateKey) {
	keyOnce.Do(func() {
		var err error
		if keyA, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
			panic(err)
		}
		if keyB, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
			panic(err)
		}
	})
	return keyA, keyB
}

func publicPEM(priv *rsa.PrivateKey) string {
	der, err := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	if err != nil {
		panic(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
}

func signingKey(kid string, priv *rsa.PrivateKey) *identitypb.SigningKey {
	return &identitypb.SigningKey{Kid: kid, PublicKey: publicPEM(priv)}
}

// newKeys returns Keys backed by a file in a temporary folder.
func newKeys(t *testing.T, source KeySource) *Keys {
	t.Helper()
	return NewKeys(source, filepath.Join(t.TempDir(), "keys.json"))
}

// signToken signs claims with priv, naming kid in the header (no kid header if empty).
func signToken(t *testing.T, priv *rsa.PrivateKey, kid string, claims jwt.Claims) string {
	t.Helper()
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	if kid != "" {
		tok.Header["kid"] = kid
	}
	signed, err := tok.SignedString(priv)
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

func validClaims(sub string, roles ...string) tokenClaims {
	return tokenClaims{
		Roles: roles,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    issuer,
			Subject:   sub,
			IssuedAt:  jwt.NewNumericDate(time.Now()),
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(15 * time.Minute)),
		},
	}
}

// newVerifierWith returns a Verifier that trusts one key.
func newVerifierWith(t *testing.T, kid string, priv *rsa.PrivateKey) *Verifier {
	t.Helper()
	k := newKeys(t, &fakeSource{keys: []*identitypb.SigningKey{signingKey(kid, priv)}})
	k.Load(context.Background())
	return NewVerifier(k)
}
