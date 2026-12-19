package auth

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// run sends one call, with the given request metadata, through the interceptor.
func run(v *Verifier, md metadata.MD) (handlerCtx context.Context, called bool, err error) {
	handler := func(ctx context.Context, req any) (any, error) {
		handlerCtx, called = ctx, true
		return "ok", nil
	}
	ctx := metadata.NewIncomingContext(context.Background(), md)
	info := &grpc.UnaryServerInfo{FullMethod: "/tracker.TrackerService/GetTask"}
	_, err = UnaryInterceptor(v, testGatewaySecret)(ctx, nil, info, handler)
	return handlerCtx, called, err
}

func TestValidTokenReachesTheHandlerWithTheCaller(t *testing.T) {
	a, _ := testKeys()
	v := newVerifierWith(t, "k1", a)
	bearer := "Bearer " + signToken(t, a, "k1", validClaims("member-1", "mentor"))

	ctx, called, err := run(v, metadata.Pairs("authorization", bearer, "x-correlation-id", "demo-42"))

	if err != nil || !called {
		t.Fatalf("expected the handler to run, got called=%v err=%v", called, err)
	}
	caller, ok := CallerFrom(ctx)
	if !ok || caller.MemberID != "member-1" || !caller.HasRole("mentor") {
		t.Fatalf("unexpected caller %+v (found=%v)", caller, ok)
	}
	if CorrelationID(ctx) != "demo-42" {
		t.Fatalf("expected the caller's correlation id, got %q", CorrelationID(ctx))
	}
	md, _ := metadata.FromIncomingContext(ctx)
	if md.Get("x-correlation-id")[0] != "demo-42" || md.Get("authorization")[0] != bearer {
		t.Fatalf("token and correlation id must stay in the metadata, so they can be forwarded: %v", md)
	}
}

func TestBearerPrefixIsCaseInsensitive(t *testing.T) {
	a, _ := testKeys()
	v := newVerifierWith(t, "k1", a)

	_, called, err := run(v, metadata.Pairs("authorization", "bearer "+signToken(t, a, "k1", validClaims("m"))))

	if err != nil || !called {
		t.Fatalf("expected the call to pass, got called=%v err=%v", called, err)
	}
}

func TestMissingCorrelationIdIsGenerated(t *testing.T) {
	a, _ := testKeys()
	v := newVerifierWith(t, "k1", a)

	ctx, _, err := run(v, metadata.Pairs("authorization", "Bearer "+signToken(t, a, "k1", validClaims("m"))))

	if err != nil {
		t.Fatal(err)
	}
	id := CorrelationID(ctx)
	if _, perr := uuid.Parse(id); perr != nil {
		t.Fatalf("expected a generated UUID, got %q", id)
	}
	md, _ := metadata.FromIncomingContext(ctx)
	if md.Get("x-correlation-id")[0] != id {
		t.Fatal("the generated id must also be in the metadata that gets forwarded")
	}
}

func TestUnsafeCorrelationIdIsReplaced(t *testing.T) {
	a, _ := testKeys()
	v := newVerifierWith(t, "k1", a)

	ctx, _, err := run(v, metadata.Pairs(
		"authorization", "Bearer "+signToken(t, a, "k1", validClaims("m")),
		"x-correlation-id", "bad id\nwith a newline"))

	if err != nil {
		t.Fatal(err)
	}
	if _, perr := uuid.Parse(CorrelationID(ctx)); perr != nil {
		t.Fatalf("an unsafe id must be replaced, got %q", CorrelationID(ctx))
	}
}

func TestCallsWithoutAGoodTokenNeverReachTheHandler(t *testing.T) {
	a, _ := testKeys()
	v := newVerifierWith(t, "k1", a)
	expired := validClaims("m")
	expired.ExpiresAt = jwt.NewNumericDate(time.Now().Add(-time.Minute))

	cases := map[string]metadata.MD{
		"no header":      metadata.MD{},
		"basic auth":     metadata.Pairs("authorization", "Basic abc"),
		"empty bearer":   metadata.Pairs("authorization", "Bearer "),
		"garbage bearer": metadata.Pairs("authorization", "Bearer garbage"),
		"expired token":  metadata.Pairs("authorization", "Bearer "+signToken(t, a, "k1", expired)),
	}
	for name, md := range cases {
		_, called, err := run(v, md)
		if called {
			t.Errorf("%s: the handler must not run", name)
		}
		if status.Code(err) != codes.Unauthenticated {
			t.Errorf("%s: expected Unauthenticated, got %v", name, err)
		}
	}
}

func TestRejectionDoesNotRevealTheReason(t *testing.T) {
	a, _ := testKeys()
	v := newVerifierWith(t, "k1", a)

	_, _, err := run(v, metadata.Pairs("authorization", "Bearer garbage"))

	if status.Convert(err).Message() != "invalid or expired token" {
		t.Fatalf("the caller should only learn that the token is no good, got %q", status.Convert(err).Message())
	}
}

func TestVerifyingIsImpossibleGivesUnavailable(t *testing.T) {
	a, _ := testKeys()
	k := newKeys(t, &fakeSource{err: errors.New("connection refused")})
	k.Load(context.Background())

	_, called, err := run(NewVerifier(k), metadata.Pairs("authorization", "Bearer "+signToken(t, a, "k1", validClaims("m"))))

	if called || status.Code(err) != codes.Unavailable {
		t.Fatalf("expected Unavailable and no handler call, got called=%v err=%v", called, err)
	}
}
