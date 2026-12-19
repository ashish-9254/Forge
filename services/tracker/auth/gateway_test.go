package auth

import (
	"context"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

const testGatewaySecret = "a-long-test-secret"

// runMethod sends one call to the given method through an interceptor configured with secret.
func runMethod(v *Verifier, secret, method string, md metadata.MD) (handlerCtx context.Context, called bool, err error) {
	handler := func(ctx context.Context, req any) (any, error) {
		handlerCtx, called = ctx, true
		return "ok", nil
	}
	ctx := metadata.NewIncomingContext(context.Background(), md)
	_, err = UnaryInterceptor(v, secret)(ctx, nil, &grpc.UnaryServerInfo{FullMethod: method}, handler)
	return handlerCtx, called, err
}

const webhookMethod = "/tracker.TrackerService/RecordGithubEvent"

func TestTheGatewayReachesTheWebhookCallWithItsSecret(t *testing.T) {
	a, _ := testKeys()
	v := newVerifierWith(t, "k1", a)

	ctx, called, err := runMethod(v, testGatewaySecret, webhookMethod,
		metadata.Pairs("x-gateway-secret", testGatewaySecret, "x-correlation-id", "delivery-1"))

	if err != nil || !called {
		t.Fatalf("expected the handler to run, got called=%v err=%v", called, err)
	}
	if !IsGateway(ctx) {
		t.Fatal("the handler must know the call came from the gateway")
	}
	if _, ok := CallerFrom(ctx); ok {
		t.Fatal("the gateway is not a member, so there is no caller")
	}
	if CorrelationID(ctx) != "delivery-1" {
		t.Fatalf("expected the correlation id to be kept, got %q", CorrelationID(ctx))
	}
}

func TestTheWebhookCallRefusesAWrongMissingOrUnsetSecret(t *testing.T) {
	a, _ := testKeys()
	v := newVerifierWith(t, "k1", a)
	cases := []struct {
		name       string
		configured string
		md         metadata.MD
	}{
		{"a wrong secret", testGatewaySecret, metadata.Pairs("x-gateway-secret", "not-the-secret")},
		{"no secret", testGatewaySecret, metadata.MD{}},
		{"a longer secret that starts the same", testGatewaySecret, metadata.Pairs("x-gateway-secret", testGatewaySecret+"x")},
		{"no secret configured, none given", "", metadata.MD{}},
		{"no secret configured, one given", "", metadata.Pairs("x-gateway-secret", testGatewaySecret)},
	}
	for _, c := range cases {
		_, called, err := runMethod(v, c.configured, webhookMethod, c.md)
		if called || status.Code(err) != codes.Unauthenticated {
			t.Errorf("%s: expected Unauthenticated and no handler call, got called=%v err=%v", c.name, called, err)
		}
	}
}

func TestALoginTokenCannotCallTheWebhookMethod(t *testing.T) {
	a, _ := testKeys()
	v := newVerifierWith(t, "k1", a)
	bearer := "Bearer " + signToken(t, a, "k1", validClaims("member-1", "admin"))

	_, called, err := runMethod(v, testGatewaySecret, webhookMethod, metadata.Pairs("authorization", bearer))

	if called || status.Code(err) != codes.Unauthenticated {
		t.Fatalf("a login token must not open the webhook call, got called=%v err=%v", called, err)
	}
}

func TestTheGatewaySecretOpensNothingElse(t *testing.T) {
	a, _ := testKeys()
	v := newVerifierWith(t, "k1", a)
	const other = "/tracker.TrackerService/GetTask"

	_, called, err := runMethod(v, testGatewaySecret, other, metadata.Pairs("x-gateway-secret", testGatewaySecret))
	if called || status.Code(err) != codes.Unauthenticated {
		t.Fatalf("the secret alone must not open another call, got called=%v err=%v", called, err)
	}

	bearer := "Bearer " + signToken(t, a, "k1", validClaims("member-1", "mentor"))
	ctx, called, err := runMethod(v, testGatewaySecret, other, metadata.Pairs("authorization", bearer, "x-gateway-secret", testGatewaySecret))
	if err != nil || !called {
		t.Fatalf("a normal call with a token still works, got called=%v err=%v", called, err)
	}
	if IsGateway(ctx) {
		t.Fatal("sending the secret to another call must not make it a gateway call")
	}
}
