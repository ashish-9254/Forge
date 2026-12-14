package store

import (
	"context"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	identitypb "tracker/gen/go/identity"
)

// testStore returns a Store inside a transaction that is rolled back when the test
// ends, so tests never leave rows behind. Needs tracker-db running and migrated
// (docker compose up -d, then go run . once).
func testStore(t *testing.T) *Store {
	t.Helper()
	ctx := context.Background()
	url := os.Getenv("DB_URL")
	if url == "" {
		url = "postgres://forge:forge@localhost:5442/tracker"
	}
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatalf("create pool: %v", err)
	}
	t.Cleanup(pool.Close)
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("cannot reach tracker-db (is docker compose up?): %v", err)
	}
	t.Cleanup(func() { _ = tx.Rollback(ctx) }) // runs before pool.Close
	return New(tx)
}

func summary(id, name string, version int64) *identitypb.MemberSummary {
	return &identitypb.MemberSummary{
		Id:          id,
		DisplayName: name,
		Active:      true,
		Kind:        identitypb.MemberKind_MEMBER_KIND_HUMAN,
		Version:     version,
	}
}

func upsert(t *testing.T, s *Store, m *identitypb.MemberSummary) bool {
	t.Helper()
	applied, err := s.UpsertMember(context.Background(), m)
	if err != nil {
		t.Fatalf("upsert: %v", err)
	}
	return applied
}

func get(t *testing.T, s *Store, id string) *identitypb.MemberSummary {
	t.Helper()
	found, err := s.GetMembers(context.Background(), []string{id})
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	m := found[id]
	if m == nil {
		t.Fatalf("member %s is not in the cache", id)
	}
	return m
}

func TestStoresAndReadsBackEveryField(t *testing.T) {
	s := testStore(t)
	id := uuid.NewString()
	bot := summary(id, "Triage Agent", 1)
	bot.Kind = identitypb.MemberKind_MEMBER_KIND_BOT
	bot.AvatarUrl = "https://forge.local/bot.png"

	if !upsert(t, s, bot) {
		t.Fatal("a new member should be stored")
	}
	got := get(t, s, id)
	if got.DisplayName != "Triage Agent" || got.AvatarUrl != "https://forge.local/bot.png" ||
		got.Kind != identitypb.MemberKind_MEMBER_KIND_BOT || !got.Active || got.Version != 1 {
		t.Fatalf("read back a different member: %v", got)
	}

	// A member with no avatar reads back as an empty string.
	id2 := uuid.NewString()
	upsert(t, s, summary(id2, "No Avatar", 1))
	if got := get(t, s, id2); got.AvatarUrl != "" {
		t.Fatalf("avatar should be empty, got %q", got.AvatarUrl)
	}
}

func TestNewerVersionOverwrites(t *testing.T) {
	s := testStore(t)
	id := uuid.NewString()
	upsert(t, s, summary(id, "Riya", 1))

	renamed := summary(id, "Riya Sharma", 2)
	renamed.Active = false
	if !upsert(t, s, renamed) {
		t.Fatal("a newer version should be applied")
	}
	got := get(t, s, id)
	if got.DisplayName != "Riya Sharma" || got.Active || got.Version != 2 {
		t.Fatalf("expected version 2 with the new name and inactive, got %v", got)
	}
}

func TestOlderOrSameVersionIsIgnored(t *testing.T) {
	s := testStore(t)
	id := uuid.NewString()
	upsert(t, s, summary(id, "Newest", 5))

	if upsert(t, s, summary(id, "Late and old", 3)) {
		t.Fatal("an older version must not be applied")
	}
	if upsert(t, s, summary(id, "Replay", 5)) {
		t.Fatal("the same version again must not be applied")
	}
	got := get(t, s, id)
	if got.DisplayName != "Newest" || got.Version != 5 {
		t.Fatalf("the cache should still hold version 5, got %v", got)
	}
}

func TestUnknownIdsAreLeftOut(t *testing.T) {
	s := testStore(t)
	known := uuid.NewString()
	upsert(t, s, summary(known, "Known", 1))

	found, err := s.GetMembers(context.Background(), []string{known, uuid.NewString()})
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 || found[known] == nil {
		t.Fatalf("expected only the known member, got %v", found)
	}
	if empty, err := s.GetMembers(context.Background(), nil); err != nil || len(empty) != 0 {
		t.Fatalf("no ids should give an empty result, got %v, %v", empty, err)
	}
}
