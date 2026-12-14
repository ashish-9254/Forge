package events

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	amqp "github.com/rabbitmq/amqp091-go"
)

type fakeHandler struct {
	mu     sync.Mutex
	calls  int
	bodies chan []byte
	result func(call int) error
}

func newFakeHandler(result func(call int) error) *fakeHandler {
	return &fakeHandler{bodies: make(chan []byte, 10), result: result}
}

func (f *fakeHandler) Handle(_ context.Context, body []byte) error {
	f.mu.Lock()
	f.calls++
	n := f.calls
	f.mu.Unlock()
	f.bodies <- body
	return f.result(n)
}

func (f *fakeHandler) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// startConsumer binds a throw-away queue to forge.events (only to member.created), runs a
// Consumer on it and returns a function that publishes to the exchange. Needs RabbitMQ.
func startConsumer(t *testing.T, h Handler) (publish func(key string, body []byte)) {
	t.Helper()
	url := os.Getenv("RABBIT_URL")
	if url == "" {
		url = "amqp://forge:forge@localhost:5672/"
	}
	conn, err := amqp.Dial(url)
	if err != nil {
		t.Skipf("RabbitMQ is not reachable: %v", err)
	}
	ch, err := conn.Channel()
	if err != nil {
		t.Fatal(err)
	}

	// Same settings the Consumer uses, so declaring them again is harmless. Doing it here
	// first means the binding exists before anything is published.
	queue := "tracker.test." + uuid.NewString()
	exchange := "forge.events.test." + uuid.NewString() // never the real exchange
	if err := ch.ExchangeDeclare(exchange, "topic", true, false, false, false, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := ch.QueueDeclare(queue, true, false, false, false, nil); err != nil {
		t.Fatal(err)
	}
	if err := ch.QueueBind(queue, "member.created", exchange, false, nil); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		c := NewConsumer(url, queue, []string{"member.created"}, h)
		c.exchange = exchange
		c.Run(ctx)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
		_, _ = ch.QueueDelete(queue, false, false, false)
		_ = ch.ExchangeDelete(exchange, false, false)
		_ = conn.Close()
	})

	return func(key string, body []byte) {
		t.Helper()
		err := ch.PublishWithContext(context.Background(), exchange, key, false, false, amqp.Publishing{Body: body})
		if err != nil {
			t.Fatalf("publish: %v", err)
		}
	}
}

func waitForDeliveries(t *testing.T, h *fakeHandler, want int) {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for i := 0; i < want; i++ {
		select {
		case <-h.bodies:
		case <-timeout:
			t.Fatalf("timed out: wanted %d deliveries, got %d", want, i)
		}
	}
}

func TestOnlyBoundRoutingKeysAreDelivered(t *testing.T) {
	h := newFakeHandler(func(int) error { return nil })
	publish := startConsumer(t, h)

	publish("task.created", []byte("not for Tracker's queue"))
	publish("member.created", []byte("wanted"))

	select {
	case body := <-h.bodies:
		if string(body) != "wanted" {
			t.Fatalf("expected the member event first, got %q", body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no event was delivered")
	}
	time.Sleep(300 * time.Millisecond)
	if n := h.callCount(); n != 1 {
		t.Fatalf("expected exactly one delivery, got %d", n)
	}
}

func TestTransientFailureIsRetried(t *testing.T) {
	h := newFakeHandler(func(call int) error {
		if call == 1 {
			return errors.New("database is down")
		}
		return nil
	})
	publish := startConsumer(t, h)

	publish("member.created", []byte("retry me"))

	waitForDeliveries(t, h, 2) // delivered, failed, delivered again
	time.Sleep(500 * time.Millisecond)
	if n := h.callCount(); n != 2 {
		t.Fatalf("expected the event to be handled twice, got %d", n)
	}
}

func TestPermanentFailureIsDroppedNotRetried(t *testing.T) {
	h := newFakeHandler(func(int) error { return fmt.Errorf("%w: garbage", ErrPermanent) })
	publish := startConsumer(t, h)

	publish("member.created", []byte("poison"))

	waitForDeliveries(t, h, 1)
	time.Sleep(retryDelay + 500*time.Millisecond) // long enough for a retry to show up
	if n := h.callCount(); n != 1 {
		t.Fatalf("a dropped event must not come back, got %d deliveries", n)
	}
}
