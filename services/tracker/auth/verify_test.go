package auth

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestValidTokenGivesTheCaller(t *testing.T) {
	a, _ := testKeys()
	v := newVerifierWith(t, "k1", a)

	got, err := v.Verify(context.Background(), signToken(t, a, "k1", validClaims("member-1", "admin", "mentor")))

	if err != nil {
		t.Fatal(err)
	}
	if got.MemberID != "member-1" || !slices.Equal(got.Roles, []string{"admin", "mentor"}) {
		t.Fatalf("unexpected caller %+v", got)
	}
	if !got.IsAdmin() || !got.HasRole("mentor") || got.HasRole("developer") {
		t.Fatalf("role checks are wrong for %+v", got)
	}
}

func TestInvalidTokensAreRejected(t *testing.T) {
	a, b := testKeys()
	v := newVerifierWith(t, "k1", a)

	expired := validClaims("m")
	expired.ExpiresAt = jwt.NewNumericDate(time.Now().Add(-time.Minute))
	wrongIssuer := validClaims("m")
	wrongIssuer.Issuer = "someone-else"
	noExpiry := validClaims("m")
	noExpiry.ExpiresAt = nil
	noSubject := validClaims("m")
	noSubject.Subject = ""

	// The classic attack: sign with HMAC, using the public key text as the secret.
	hs := jwt.NewWithClaims(jwt.SigningMethodHS256, validClaims("m", "admin"))
	hs.Header["kid"] = "k1"
	hsToken, err := hs.SignedString([]byte(publicPEM(a)))
	if err != nil {
		t.Fatal(err)
	}
	none := jwt.NewWithClaims(jwt.SigningMethodNone, validClaims("m", "admin"))
	none.Header["kid"] = "k1"
	noneToken, err := none.SignedString(jwt.UnsafeAllowNoneSignatureType)
	if err != nil {
		t.Fatal(err)
	}

	cases := map[string]string{
		"expired":                          signToken(t, a, "k1", expired),
		"signed by a different key":        signToken(t, b, "k1", validClaims("m")),
		"wrong issuer":                     signToken(t, a, "k1", wrongIssuer),
		"no expiry":                        signToken(t, a, "k1", noExpiry),
		"no subject":                       signToken(t, a, "k1", noSubject),
		"unknown key id":                   signToken(t, a, "k9", validClaims("m")),
		"no key id":                        signToken(t, a, "", validClaims("m")),
		"HS256 signed with the public key": hsToken,
		"algorithm none":                   noneToken,
		"garbage":                          "not.a.token",
		"empty":                            "",
	}
	for name, raw := range cases {
		if _, err := v.Verify(context.Background(), raw); !errors.Is(err, ErrInvalidToken) {
			t.Errorf("%s: expected ErrInvalidToken, got %v", name, err)
		}
	}
}

func TestKeysUnavailableIsNotTheSameAsInvalid(t *testing.T) {
	a, _ := testKeys()
	k := newKeys(t, &fakeSource{err: errors.New("connection refused")})
	k.Load(context.Background())

	_, err := NewVerifier(k).Verify(context.Background(), signToken(t, a, "k1", validClaims("m")))

	if !errors.Is(err, ErrKeysUnavailable) {
		t.Fatalf("expected ErrKeysUnavailable, got %v", err)
	}
	if errors.Is(err, ErrInvalidToken) {
		t.Fatal("a token must not be called invalid just because the keys cannot be checked")
	}
}

func TestScopes(t *testing.T) {
	a, _ := testKeys()
	v := newVerifierWith(t, "k1", a)

	login, err := v.Verify(context.Background(), signToken(t, a, "k1", validClaims("m", "mentor")))
	if err != nil {
		t.Fatal(err)
	}
	if !login.HasScope("tasks:write") {
		t.Fatal("a normal login token has no scope limit")
	}

	limited := validClaims("m", "mentor")
	limited.Scopes = []string{"tasks:read"}
	got, err := v.Verify(context.Background(), signToken(t, a, "k1", limited))
	if err != nil {
		t.Fatal(err)
	}
	if !got.HasScope("tasks:read") || got.HasScope("tasks:write") {
		t.Fatalf("a token limited to tasks:read must not allow tasks:write: %+v", got)
	}
}
