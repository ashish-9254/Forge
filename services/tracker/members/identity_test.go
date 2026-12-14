package members

import (
	"context"
	"os"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	identitypb "tracker/gen/go/identity"
)

// A dead address must fail quickly with an error, never hang the caller.
func TestUnreachableIdentityFailsFast(t *testing.T) {
	c, err := NewIdentityClient("localhost:1", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	start := time.Now()
	_, err = c.Summaries(context.Background(), []string{"05aa9b56-c654-4fd0-9aef-2249598a9815"})

	if err == nil {
		t.Fatal("expected an error when Identity is unreachable")
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("the call took %v; it should give up after about a second", elapsed)
	}
	if code := status.Code(err); code != codes.Unavailable && code != codes.DeadlineExceeded {
		t.Fatalf("expected Unavailable or DeadlineExceeded, got %v", code)
	}
}

// Needs Identity running (default localhost:9001) with the dev admin from the
// bootstrap. Skipped when Identity is not reachable.
func TestForwardsTheCallersTokenToIdentity(t *testing.T) {
	addr := os.Getenv("IDENTITY_ADDR")
	if addr == "" {
		addr = "localhost:9001"
	}
	c, err := NewIdentityClient(addr, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	session, err := c.client.Login(ctx, &identitypb.LoginRequest{Email: "admin@forge.local", Password: "admin12345"})
	if err != nil {
		t.Skipf("Identity is not reachable, or the dev admin login failed: %v", err)
	}
	adminID := session.GetMember().GetId()

	// With the token in the incoming request, as a real request would carry it, the lookup works.
	in := metadata.NewIncomingContext(context.Background(), metadata.Pairs(
		"authorization", "Bearer "+session.GetAccessToken(),
		"x-correlation-id", "tracker-test-1"))
	got, err := c.Summaries(in, []string{adminID})
	if err != nil {
		t.Fatalf("lookup with a valid token failed: %v", err)
	}
	if len(got) != 1 || got[0].GetId() != adminID || got[0].GetDisplayName() == "" {
		t.Fatalf("expected the admin's summary, got %v", got)
	}

	// Without a token Identity refuses.
	_, err = c.Summaries(context.Background(), []string{adminID})
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("expected Unauthenticated without a token, got %v", err)
	}
}
