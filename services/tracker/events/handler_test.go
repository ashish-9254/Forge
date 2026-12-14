package events

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"

	eventspb "tracker/gen/go/events"
	identitypb "tracker/gen/go/identity"
	"tracker/store"
)

// savepointRunner stands in for the real transaction runner: each "transaction" is a
// savepoint inside one outer transaction, which the test rolls back at the end.
type savepointRunner struct{ outer pgx.Tx }

func (r savepointRunner) InTx(ctx context.Context, fn func(*store.Store) error) error {
	sp, err := r.outer.Begin(ctx)
	if err != nil {
		return err
	}
	if err := fn(store.New(sp)); err != nil {
		_ = sp.Rollback(ctx)
		return err
	}
	return sp.Commit(ctx)
}

// newTestEnv needs tracker-db running and migrated (docker compose up -d, then go run . once).
func newTestEnv(t *testing.T) (*MemberHandler, pgx.Tx) {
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
	outer, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("cannot reach tracker-db (is docker compose up?): %v", err)
	}
	t.Cleanup(func() { _ = outer.Rollback(ctx) }) // runs before pool.Close
	return NewMemberHandler(savepointRunner{outer}), outer
}

func member(id, name string, version int64) *identitypb.MemberSummary {
	return &identitypb.MemberSummary{
		Id: id, DisplayName: name, Active: true,
		Kind: identitypb.MemberKind_MEMBER_KIND_HUMAN, Version: version,
	}
}

func memberEvent(t *testing.T, eventID, eventType string, m *identitypb.MemberSummary) []byte {
	t.Helper()
	env := &eventspb.EventEnvelope{EventId: eventID, Type: eventType, Producer: "identity"}
	switch eventType {
	case "member.created":
		env.Payload = &eventspb.EventEnvelope_MemberCreated{MemberCreated: &eventspb.MemberCreated{Member: m}}
	case "member.updated":
		env.Payload = &eventspb.EventEnvelope_MemberUpdated{MemberUpdated: &eventspb.MemberUpdated{Member: m}}
	case "member.deactivated":
		env.Payload = &eventspb.EventEnvelope_MemberDeactivated{MemberDeactivated: &eventspb.MemberDeactivated{Member: m}}
	default:
		t.Fatalf("test helper does not know event type %q", eventType)
	}
	b, err := proto.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func mustHandle(t *testing.T, h *MemberHandler, body []byte) {
	t.Helper()
	if err := h.Handle(context.Background(), body); err != nil {
		t.Fatalf("handle: %v", err)
	}
}

func cachedMember(t *testing.T, db pgx.Tx, id string) *identitypb.MemberSummary {
	t.Helper()
	found, err := store.New(db).GetMembers(context.Background(), []string{id})
	if err != nil {
		t.Fatal(err)
	}
	return found[id]
}

func processedCount(t *testing.T, db pgx.Tx, eventID string) int {
	t.Helper()
	var n int
	err := db.QueryRow(context.Background(),
		"select count(*) from processed_events where event_id = $1", eventID).Scan(&n)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestMemberCreatedFillsTheCache(t *testing.T) {
	h, db := newTestEnv(t)
	id, eventID := uuid.NewString(), uuid.NewString()

	mustHandle(t, h, memberEvent(t, eventID, "member.created", member(id, "Riya", 1)))

	got := cachedMember(t, db, id)
	if got == nil || got.DisplayName != "Riya" || got.Version != 1 || !got.Active {
		t.Fatalf("expected Riya version 1 in the cache, got %v", got)
	}
	if processedCount(t, db, eventID) != 1 {
		t.Fatal("the event should be recorded as processed")
	}
}

func TestReplayedEventIsSkipped(t *testing.T) {
	h, db := newTestEnv(t)
	id, eventID := uuid.NewString(), uuid.NewString()
	body := memberEvent(t, eventID, "member.created", member(id, "Riya", 1))
	mustHandle(t, h, body)

	// Remove the row, then send the very same event again. If the repeat were applied,
	// the row would come back.
	if _, err := db.Exec(context.Background(), "delete from member_cache where member_id = $1::uuid", id); err != nil {
		t.Fatal(err)
	}
	mustHandle(t, h, body)

	if cachedMember(t, db, id) != nil {
		t.Fatal("a repeated event must be skipped, but it was applied again")
	}
	if processedCount(t, db, eventID) != 1 {
		t.Fatal("the event id should be recorded exactly once")
	}
}

func TestStaleEventWithANewIdIsIgnored(t *testing.T) {
	h, db := newTestEnv(t)
	id, newestEvent, lateEvent := uuid.NewString(), uuid.NewString(), uuid.NewString()

	mustHandle(t, h, memberEvent(t, newestEvent, "member.created", member(id, "Newest", 5)))
	mustHandle(t, h, memberEvent(t, lateEvent, "member.updated", member(id, "Old", 3)))

	got := cachedMember(t, db, id)
	if got == nil || got.DisplayName != "Newest" || got.Version != 5 {
		t.Fatalf("the cache should still hold version 5, got %v", got)
	}
	if processedCount(t, db, newestEvent) != 1 || processedCount(t, db, lateEvent) != 1 {
		t.Fatal("both events should be recorded as processed")
	}
}

func TestDeactivationMarksTheMemberInactive(t *testing.T) {
	h, db := newTestEnv(t)
	id := uuid.NewString()
	mustHandle(t, h, memberEvent(t, uuid.NewString(), "member.created", member(id, "Aman", 1)))

	gone := member(id, "Aman", 2)
	gone.Active = false
	mustHandle(t, h, memberEvent(t, uuid.NewString(), "member.deactivated", gone))

	got := cachedMember(t, db, id)
	if got == nil || got.Active || got.Version != 2 {
		t.Fatalf("expected an inactive member at version 2, got %v", got)
	}
}

func TestEventsTrackerDoesNotUseAreIgnored(t *testing.T) {
	h, db := newTestEnv(t)
	eventID := uuid.NewString()
	body, err := proto.Marshal(&eventspb.EventEnvelope{
		EventId: eventID, Type: "task.created",
		Payload: &eventspb.EventEnvelope_TaskCreated{TaskCreated: &eventspb.TaskCreated{TaskId: uuid.NewString(), Key: "CHK-1"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	mustHandle(t, h, body)

	if processedCount(t, db, eventID) != 0 {
		t.Fatal("an ignored event should not be recorded as processed")
	}
}

func TestBadEventsAreRejectedForGood(t *testing.T) {
	h, _ := newTestEnv(t)
	cases := map[string][]byte{
		"not protobuf at all":    {0xff, 0xff, 0xff, 0xff},
		"no event id":            memberEvent(t, "", "member.created", member(uuid.NewString(), "X", 1)),
		"member id not a uuid":   memberEvent(t, uuid.NewString(), "member.created", member("not-a-uuid", "X", 1)),
		"member event no member": memberEvent(t, uuid.NewString(), "member.created", nil),
	}
	for name, body := range cases {
		if err := h.Handle(context.Background(), body); !errors.Is(err, ErrPermanent) {
			t.Errorf("%s: expected a permanent error, got %v", name, err)
		}
	}
}
