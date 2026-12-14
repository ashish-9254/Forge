package events

import (
	"context"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	amqp "github.com/rabbitmq/amqp091-go"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	eventspb "tracker/gen/go/events"
	"tracker/store"
)

func projectCreatedEnvelope(id string) *eventspb.EventEnvelope {
	return &eventspb.EventEnvelope{
		EventId: id, Type: "project.created", Producer: "tracker", CorrelationId: "corr-1",
		Payload: &eventspb.EventEnvelope_ProjectCreated{ProjectCreated: &eventspb.ProjectCreated{
			ProjectId: uuid.NewString(), Key: "CHK", Name: "Chakra",
		}},
	}
}

func outboxRow(t *testing.T, env *eventspb.EventEnvelope) store.OutboxEvent {
	t.Helper()
	payload, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	return store.OutboxEvent{
		ID: env.GetEventId(), Type: env.GetType(), Payload: string(payload), CorrelationID: env.GetCorrelationId(),
	}
}

type fakeOutbox struct {
	mu        sync.Mutex
	rows      []store.OutboxEvent
	published []string
}

func (f *fakeOutbox) PendingEvents(_ context.Context, _ int) ([]store.OutboxEvent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []store.OutboxEvent
	for _, r := range f.rows {
		if !slices.Contains(f.published, r.ID) {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeOutbox) MarkEventPublished(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.published = append(f.published, id)
	return nil
}

func (f *fakeOutbox) isPublished(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Contains(f.published, id)
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestToMessageCarriesProtobufAndReadableProperties(t *testing.T) {
	id := uuid.NewString()

	msg, err := ToMessage(outboxRow(t, projectCreatedEnvelope(id)))

	if err != nil {
		t.Fatal(err)
	}
	got := &eventspb.EventEnvelope{}
	if err := proto.Unmarshal(msg.Body, got); err != nil {
		t.Fatalf("the body should be protobuf: %v", err)
	}
	if got.GetEventId() != id || got.GetProjectCreated().GetKey() != "CHK" {
		t.Fatalf("unexpected envelope %v", got)
	}
	if msg.MessageId != id || msg.Type != "project.created" || msg.CorrelationId != "corr-1" ||
		msg.ContentType != "application/x-protobuf" || msg.DeliveryMode != amqp.Persistent {
		t.Fatalf("unexpected message properties %+v", msg)
	}
}

func TestToMessageRejectsRowsThatDisagreeWithTheirEnvelope(t *testing.T) {
	env := projectCreatedEnvelope(uuid.NewString())

	wrongID := outboxRow(t, env)
	wrongID.ID = uuid.NewString()
	wrongType := outboxRow(t, env)
	wrongType.Type = "project.updated"
	notJSON := outboxRow(t, env)
	notJSON.Payload = "{not json"

	for name, row := range map[string]store.OutboxEvent{
		"row id differs from the event id":     wrongID,
		"row type differs from the event type": wrongType,
		"payload is not an event":              notJSON,
	} {
		if _, err := ToMessage(row); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

// Needs RabbitMQ (skipped when it is not reachable).
func TestPublisherSendsTheEventThenMarksTheRow(t *testing.T) {
	url := os.Getenv("RABBIT_URL")
	if url == "" {
		url = "amqp://forge:forge@localhost:5672/"
	}
	conn, err := amqp.Dial(url)
	if err != nil {
		t.Skipf("RabbitMQ is not reachable: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	ch, err := conn.Channel()
	if err != nil {
		t.Fatal(err)
	}

	queue := "tracker.pubtest." + uuid.NewString()
	exchange := "forge.events.test." + uuid.NewString() // never the real exchange
	if err := ch.ExchangeDeclare(exchange, "topic", true, false, false, false, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := ch.QueueDeclare(queue, true, false, false, false, nil); err != nil {
		t.Fatal(err)
	}
	if err := ch.QueueBind(queue, "project.created", exchange, false, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = ch.QueueDelete(queue, false, false, false)
		_ = ch.ExchangeDelete(exchange, false, false)
	})

	id := uuid.NewString()
	fake := &fakeOutbox{rows: []store.OutboxEvent{outboxRow(t, projectCreatedEnvelope(id))}}
	pub := NewPublisher(url, fake)
	pub.interval = 100 * time.Millisecond
	pub.exchange = exchange

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		pub.Run(ctx)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	var delivery amqp.Delivery
	waitUntil(t, "the event to arrive in the queue", func() bool {
		d, ok, err := ch.Get(queue, true)
		if err != nil {
			t.Fatal(err)
		}
		delivery = d
		return ok
	})
	got := &eventspb.EventEnvelope{}
	if err := proto.Unmarshal(delivery.Body, got); err != nil {
		t.Fatal(err)
	}
	if got.GetEventId() != id || delivery.Type != "project.created" || delivery.MessageId != id {
		t.Fatalf("unexpected delivery %+v / %v", delivery, got)
	}
	waitUntil(t, "the row to be marked as published", func() bool { return fake.isPublished(id) })
}
