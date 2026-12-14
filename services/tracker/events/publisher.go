package events

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	eventspb "tracker/gen/go/events"
	"tracker/store"
)

const (
	publishInterval = time.Second
	publishBatch    = 100
	confirmTimeout  = 5 * time.Second
)

// OutboxStore is the part of the database layer the publisher needs (*store.Store fits).
type OutboxStore interface {
	PendingEvents(ctx context.Context, limit int) ([]store.OutboxEvent, error)
	MarkEventPublished(ctx context.Context, id string) error
}

// Publisher sends unpublished outbox rows to RabbitMQ, oldest first, and marks each one
// only after the broker has confirmed it.
type Publisher struct {
	url      string
	outbox   OutboxStore
	interval time.Duration
	exchange string
}

func NewPublisher(url string, outbox OutboxStore) *Publisher {
	return &Publisher{url: url, outbox: outbox, interval: publishInterval, exchange: Exchange}
}

// Run publishes until ctx is cancelled. If RabbitMQ is unreachable or the connection
// drops, it waits and reconnects, so Tracker keeps serving while the broker is away.
func (p *Publisher) Run(ctx context.Context) {
	for ctx.Err() == nil {
		err := p.runOnce(ctx)
		if ctx.Err() != nil {
			return
		}
		slog.Warn("event publisher stopped; reconnecting", "error", err, "in", reconnectDelay)
		select {
		case <-time.After(reconnectDelay):
		case <-ctx.Done():
			return
		}
	}
}

func (p *Publisher) runOnce(ctx context.Context) error {
	conn, err := amqp.DialConfig(p.url, amqp.Config{
		Heartbeat: 10 * time.Second,
		Dial:      amqp.DefaultDial(5 * time.Second),
	})
	if err != nil {
		return fmt.Errorf("connect to RabbitMQ: %w", err)
	}
	defer conn.Close()

	ch, err := conn.Channel()
	if err != nil {
		return fmt.Errorf("open channel: %w", err)
	}
	if err := ch.ExchangeDeclare(p.exchange, "topic", true, false, false, false, nil); err != nil {
		return fmt.Errorf("declare exchange: %w", err)
	}
	if err := ch.Confirm(false); err != nil {
		return fmt.Errorf("enable publisher confirms: %w", err)
	}
	closed := conn.NotifyClose(make(chan *amqp.Error, 1))
	ticker := time.NewTicker(p.interval)
	defer ticker.Stop()
	slog.Info("publishing outbox events", "exchange", p.exchange)

	for {
		if err := p.publishPending(ctx, ch); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case err := <-closed:
			return fmt.Errorf("connection closed: %v", err)
		case <-ticker.C:
		}
	}
}

// publishPending sends one batch. It returns an error only for broker trouble, which
// means "reconnect"; database trouble is logged and retried on the next tick.
func (p *Publisher) publishPending(ctx context.Context, ch *amqp.Channel) error {
	pending, err := p.outbox.PendingEvents(ctx, publishBatch)
	if err != nil {
		slog.Warn("could not read pending events; will retry", "error", err)
		return nil
	}
	for _, ev := range pending {
		msg, err := ToMessage(ev)
		if err != nil {
			// Do not skip past it: that would publish later events out of order.
			slog.Error("outbox event is malformed; publishing is blocked until it is fixed", "event_id", ev.ID, "error", err)
			return nil
		}
		if err := publishConfirmed(ctx, ch, p.exchange, ev.Type, msg); err != nil {
			return err
		}
		if err := p.outbox.MarkEventPublished(ctx, ev.ID); err != nil {
			// It is already at the broker, so it will be sent once more; consumers skip repeats.
			slog.Warn("event published but not marked; it will be sent again", "event_id", ev.ID, "error", err)
			return nil
		}
		slog.Info("published event", "type", ev.Type, "event_id", ev.ID)
	}
	return nil
}

func publishConfirmed(ctx context.Context, ch *amqp.Channel, exchange, key string, msg amqp.Publishing) error {
	ctx, cancel := context.WithTimeout(ctx, confirmTimeout)
	defer cancel()

	confirmation, err := ch.PublishWithDeferredConfirmWithContext(ctx, exchange, key, false, false, msg)
	if err != nil {
		return fmt.Errorf("publish %q: %w", key, err)
	}
	acked, err := confirmation.WaitContext(ctx)
	if err != nil {
		return fmt.Errorf("wait for the broker to confirm %q: %w", key, err)
	}
	if !acked {
		return fmt.Errorf("the broker rejected %q", key)
	}
	return nil
}

// ToMessage turns a stored row back into the contract type and sends it as binary
// protobuf, with readable message properties.
func ToMessage(row store.OutboxEvent) (amqp.Publishing, error) {
	env := &eventspb.EventEnvelope{}
	if err := protojson.Unmarshal([]byte(row.Payload), env); err != nil {
		return amqp.Publishing{}, fmt.Errorf("row %s is not a valid event: %w", row.ID, err)
	}
	// Consumers dedupe on the envelope's event id, so it must be the row's id.
	if env.GetEventId() != row.ID {
		return amqp.Publishing{}, fmt.Errorf("row %s holds an event with id %q", row.ID, env.GetEventId())
	}
	if env.GetType() != row.Type {
		return amqp.Publishing{}, fmt.Errorf("row %s has type %q but its event has type %q", row.ID, row.Type, env.GetType())
	}
	body, err := proto.Marshal(env)
	if err != nil {
		return amqp.Publishing{}, fmt.Errorf("serialize event %s: %w", row.ID, err)
	}
	return amqp.Publishing{
		ContentType:   "application/x-protobuf",
		DeliveryMode:  amqp.Persistent,
		MessageId:     row.ID,
		Type:          row.Type,
		CorrelationId: row.CorrelationID,
		Body:          body,
	}, nil
}
