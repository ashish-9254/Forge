package auth

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/golang-jwt/jwt/v5"
)

const issuer = "forge-identity"

// ErrInvalidToken means the token is malformed, forged, expired, or otherwise not acceptable.
var ErrInvalidToken = errors.New("invalid token")

// Caller is who is making a request, taken from a verified token.
type Caller struct {
	MemberID string
	Roles    []string // platform roles: admin, mentor, developer
	// Scopes is nil for a normal login token, which has no scope limit. A token
	// exchanged for a personal access token lists the scopes it may use.
	Scopes []string
}

func (c Caller) HasRole(role string) bool { return slices.Contains(c.Roles, role) }

func (c Caller) IsAdmin() bool { return c.HasRole("admin") }

func (c Caller) HasScope(scope string) bool {
	return c.Scopes == nil || slices.Contains(c.Scopes, scope)
}

type tokenClaims struct {
	Roles  []string `json:"roles"`
	Scopes []string `json:"scopes,omitempty"`
	jwt.RegisteredClaims
}

// Verifier checks access tokens using the locally held public keys.
type Verifier struct {
	keys   *Keys
	parser *jwt.Parser
}

func NewVerifier(keys *Keys) *Verifier {
	return &Verifier{
		keys: keys,
		parser: jwt.NewParser(
			jwt.WithValidMethods([]string{"RS256"}), // rejects "none" and the HMAC-with-public-key trick
			jwt.WithIssuer(issuer),
			jwt.WithExpirationRequired(),
		),
	}
}

// Verify checks signature, algorithm, issuer and expiry. It returns ErrInvalidToken for
// a token that is not acceptable, and ErrKeysUnavailable when it cannot tell because
// the key is not known and Identity cannot be asked.
func (v *Verifier) Verify(ctx context.Context, raw string) (Caller, error) {
	var keyErr error
	claims := &tokenClaims{}
	_, err := v.parser.ParseWithClaims(raw, claims, func(t *jwt.Token) (any, error) {
		kid, _ := t.Header["kid"].(string)
		if kid == "" {
			return nil, errors.New("token has no key id")
		}
		key, err := v.keys.Key(ctx, kid)
		if err != nil {
			keyErr = err
			return nil, err
		}
		return key, nil
	})
	if errors.Is(keyErr, ErrKeysUnavailable) {
		return Caller{}, keyErr
	}
	if err != nil {
		return Caller{}, fmt.Errorf("%w: %v", ErrInvalidToken, err)
	}
	if claims.Subject == "" {
		return Caller{}, fmt.Errorf("%w: no subject", ErrInvalidToken)
	}
	return Caller{MemberID: claims.Subject, Roles: claims.Roles, Scopes: claims.Scopes}, nil
}
