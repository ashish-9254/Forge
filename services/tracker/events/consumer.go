// Package events reads events from RabbitMQ and applies them to Tracker's data.
package events

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

const (
	// Exchange is the topic exchange every service publishes to.
	Exchange = "forge.events"

	retryDelay     = time.Second     // pause before a failed event goes back on the queue
	reconnectDelay = 3 * time.Second // pause before reconnecting to RabbitMQ
	prefetch       = 10
)

// ErrPermanent marks an event that can never be processed. It is dropped, not retried.
var ErrPermanent = errors.New("event can never be processed")

// Handler processes one event. A nil result acknowledges it, ErrPermanent drops it,
// and any other error puts it back on the queue to be tried again.
type Handler interface {
	Handle(ctx context.Context, body []byte) error
}

// Consumer reads events from one queue and passes them to a Handler, one at a time, in order.
type Consumer struct {
	url      string
	exchange string
	queue    string
	keys     []string
	handler  Handler
}

func NewConsumer(url, queue string, keys []string, handler Handler) *Consumer {
	return &Consumer{url: url, exchange: Exchange, queue: queue, keys: keys, handler: handler}
}

// Run consumes until ctx is cancelled. If RabbitMQ is unreachable or the connection
// drops, it waits and reconnects, so Tracker keeps running while the broker is away.
func (c *Consumer) Run(ctx context.Context) {
	for ctx.Err() == nil {
		err := c.runOnce(ctx)
		if ctx.Err() != nil {
			return
		}
		slog.Warn("event consumer stopped; reconnecting", "error", err, "in", reconnectDelay)
		select {
		case <-time.After(reconnectDelay):
		case <-ctx.Done():
			return
		}
	}
}

func (c *Consumer) runOnce(ctx context.Context) error {
	conn, err := amqp.DialConfig(c.url, amqp.Config{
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
	if err := ch.ExchangeDeclare(c.exchange, "topic", true, false, false, false, nil); err != nil {
		return fmt.Errorf("declare exchange: %w", err)
	}
	if _, err := ch.QueueDeclare(c.queue, true, false, false, false, nil); err != nil {
		return fmt.Errorf("declare queue: %w", err)
	}
	for _, key := range c.keys {
		if err := ch.QueueBind(c.queue, key, c.exchange, false, nil); err != nil {
			return fmt.Errorf("bind %q: %w", key, err)
		}
	}
	if err := ch.Qos(prefetch, 0, false); err != nil {
		return fmt.Errorf("set prefetch: %w", err)
	}
	deliveries, err := ch.Consume(c.queue, "", false, false, false, false, nil)
	if err != nil {
		return fmt.Errorf("start consuming: %w", err)
	}

	closed := conn.NotifyClose(make(chan *amqp.Error, 1))
	slog.Info("consuming events", "queue", c.queue, "keys", c.keys)

	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-closed:
			return fmt.Errorf("connection closed: %v", err)
		case d, ok := <-deliveries:
			if !ok {
				return errors.New("delivery channel closed")
			}
			c.dispatch(ctx, d)
		}
	}
}

func (c *Consumer) dispatch(ctx context.Context, d amqp.Delivery) {
	err := c.handler.Handle(ctx, d.Body)
	switch {
	case err == nil:
		_ = d.Ack(false)
	case errors.Is(err, ErrPermanent):
		slog.Error("dropping event that can never be processed", "message_id", d.MessageId, "type", d.Type, "error", err)
		_ = d.Nack(false, false)
	default:
		slog.Warn("event failed; will retry", "message_id", d.MessageId, "type", d.Type, "error", err)
		select {
		case <-time.After(retryDelay):
		case <-ctx.Done():
		}
		_ = d.Nack(false, true)
	}
}
