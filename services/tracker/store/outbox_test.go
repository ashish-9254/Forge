package store

import (
	"context"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/encoding/protojson"

	eventspb "tracker/gen/go/events"
)

func projectCreated(id, key string) *eventspb.EventEnvelope {
	return &eventspb.EventEnvelope{
		EventId: id, Type: "project.created", Producer: "tracker", CorrelationId: "corr-1",
		Payload: &eventspb.EventEnvelope_ProjectCreated{ProjectCreated: &eventspb.ProjectCreated{
			ProjectId: uuid.NewString(), Key: key, Name: "Chakra",
		}},
	}
}

func addEvent(t *testing.T, s *Store, env *eventspb.EventEnvelope) {
	t.Helper()
	if err := s.AddEvent(context.Background(), env); err != nil {
		t.Fatalf("add event: %v", err)
	}
}

func pending(t *testing.T, s *Store) []OutboxEvent {
	t.Helper()
	events, err := s.PendingEvents(context.Background(), 1000)
	if err != nil {
		t.Fatalf("read pending events: %v", err)
	}
	return events
}

func indexOf(events []OutboxEvent, id string) int {
	for i, e := range events {
		if e.ID == id {
			return i
		}
	}
	return -1
}

func TestAddedEventCanBeReadBack(t *testing.T) {
	s := testStore(t)
	id := uuid.NewString()

	addEvent(t, s, projectCreated(id, "CHK"))

	events := pending(t, s)
	i := indexOf(events, id)
	if i < 0 {
		t.Fatal("the event should be pending")
	}
	if events[i].Type != "project.created" || events[i].CorrelationID != "corr-1" {
		t.Fatalf("unexpected row %+v", events[i])
	}
	got := &eventspb.EventEnvelope{}
	if err := protojson.Unmarshal([]byte(events[i].Payload), got); err != nil {
		t.Fatalf("the stored payload should parse back into an envelope: %v", err)
	}
	if got.GetEventId() != id || got.GetProjectCreated().GetKey() != "CHK" {
		t.Fatalf("the payload changed on the way: %v", got)
	}
}

func TestPublishedEventsAreNoLongerPending(t *testing.T) {
	s := testStore(t)
	id := uuid.NewString()
	addEvent(t, s, projectCreated(id, "CHK"))

	if err := s.MarkEventPublished(context.Background(), id); err != nil {
		t.Fatal(err)
	}

	if indexOf(pending(t, s), id) >= 0 {
		t.Fatal("a published event must not be pending any more")
	}
}

func TestEventsComeBackInTheOrderTheyWereWritten(t *testing.T) {
	s := testStore(t)
	// The first id sorts last, so only the write order can put it first.
	first := "ffffffff-ffff-4fff-8fff-ffffffffffff"
	second := "00000000-0000-4000-8000-000000000000"
	addEvent(t, s, projectCreated(first, "AAA"))
	addEvent(t, s, projectCreated(second, "BBB"))

	events := pending(t, s)

	i, j := indexOf(events, first), indexOf(events, second)
	if i < 0 || j < 0 || i > j {
		t.Fatalf("expected the first event before the second, got positions %d and %d", i, j)
	}
}

func TestEventsCannotBeWrittenOutsideATransaction(t *testing.T) {
	pool, err := pgxpool.New(context.Background(), testURL()) // connects lazily, so no database is needed here
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	err = New(pool).AddEvent(context.Background(), projectCreated(uuid.NewString(), "CHK"))

	if err == nil {
		t.Fatal("writing an event outside a transaction must be refused")
	}
}

func TestAnEventNeedsAnIdAndAType(t *testing.T) {
	s := testStore(t)

	if err := s.AddEvent(context.Background(), projectCreated("", "CHK")); err == nil {
		t.Fatal("an event without an id must be refused")
	}
	noType := projectCreated(uuid.NewString(), "CHK")
	noType.Type = ""
	if err := s.AddEvent(context.Background(), noType); err == nil {
		t.Fatal("an event without a type must be refused")
	}
}

func testURL() string {
	if url := os.Getenv("DB_URL"); url != "" {
		return url
	}
	return "postgres://forge:forge@localhost:5442/tracker"
}
