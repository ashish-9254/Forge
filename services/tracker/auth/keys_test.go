package auth

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	identitypb "tracker/gen/go/identity"
)

func TestLoadFetchesFromIdentityAndSavesAFile(t *testing.T) {
	ctx := context.Background()
	a, _ := testKeys()
	src := &fakeSource{keys: []*identitypb.SigningKey{signingKey("k1", a)}}
	file := filepath.Join(t.TempDir(), "keys.json")
	k := NewKeys(src, file)

	k.Load(ctx)

	if _, err := k.Key(ctx, "k1"); err != nil {
		t.Fatalf("expected key k1: %v", err)
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("expected a saved copy of the keys: %v", err)
	}
	if src.callCount() != 1 {
		t.Fatalf("expected one call to Identity, got %d", src.callCount())
	}
}

func TestLoadFallsBackToTheSavedCopyWhenIdentityIsDown(t *testing.T) {
	ctx := context.Background()
	a, _ := testKeys()
	file := filepath.Join(t.TempDir(), "keys.json")
	NewKeys(&fakeSource{keys: []*identitypb.SigningKey{signingKey("k1", a)}}, file).Load(ctx) // an earlier run saves it

	k := NewKeys(&fakeSource{err: errors.New("connection refused")}, file) // a restart while Identity is down
	k.Load(ctx)

	if _, err := k.Key(ctx, "k1"); err != nil {
		t.Fatalf("a restart while Identity is down must still verify with the saved key: %v", err)
	}
}

func TestAnUnknownKeyTriggersARefreshAndFindsARotatedKey(t *testing.T) {
	ctx := context.Background()
	a, b := testKeys()
	src := &fakeSource{keys: []*identitypb.SigningKey{signingKey("k1", a)}}
	k := newKeys(t, src)
	clock := time.Now()
	k.now = func() time.Time { return clock }
	k.Load(ctx)

	src.set([]*identitypb.SigningKey{signingKey("k1", a), signingKey("k2", b)}, nil) // Identity rotates its key
	clock = clock.Add(time.Minute)

	if _, err := k.Key(ctx, "k2"); err != nil {
		t.Fatalf("the rotated key should be found after a refresh: %v", err)
	}
	if src.callCount() != 2 {
		t.Fatalf("expected two calls to Identity in total, got %d", src.callCount())
	}
}

func TestRepeatedUnknownKeysDoNotHammerIdentity(t *testing.T) {
	ctx := context.Background()
	a, _ := testKeys()
	src := &fakeSource{keys: []*identitypb.SigningKey{signingKey("k1", a)}}
	k := newKeys(t, src)
	clock := time.Now()
	k.now = func() time.Time { return clock }
	k.Load(ctx)

	for i := 0; i < 5; i++ {
		if _, err := k.Key(ctx, "nope"); !errors.Is(err, ErrUnknownKey) {
			t.Fatalf("expected ErrUnknownKey, got %v", err)
		}
	}
	if src.callCount() != 1 {
		t.Fatalf("junk key ids must not cause calls to Identity; got %d calls", src.callCount())
	}

	clock = clock.Add(time.Minute)
	_, _ = k.Key(ctx, "nope")
	if src.callCount() != 2 {
		t.Fatalf("after the waiting period one more refresh is allowed; got %d calls", src.callCount())
	}
}

func TestUnknownKeyWhileIdentityIsDownIsUnavailableNotInvalid(t *testing.T) {
	ctx := context.Background()
	k := newKeys(t, &fakeSource{err: errors.New("connection refused")})
	k.Load(ctx)

	_, err := k.Key(ctx, "k1")

	if !errors.Is(err, ErrKeysUnavailable) {
		t.Fatalf("expected ErrKeysUnavailable, got %v", err)
	}
	if errors.Is(err, ErrUnknownKey) {
		t.Fatal("being unable to ask must not look like an unknown key")
	}
}
