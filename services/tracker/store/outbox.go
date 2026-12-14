package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/encoding/protojson"

	eventspb "tracker/gen/go/events"
)

// OutboxEvent is one event row waiting to be sent to RabbitMQ.
type OutboxEvent struct {
	ID            string
	Type          string
	Payload       string // the EventEnvelope as JSON
	CorrelationID string
}

var errNotInTx = errors.New("events must be written inside a transaction, together with the change they describe")

// AddEvent writes an event to the outbox. It must run in the same transaction as the
// change the event describes (db.InTx), so a crash can never save one without the other.
func (s *Store) AddEvent(ctx context.Context, env *eventspb.EventEnvelope) error {
	if _, onPool := s.q.(*pgxpool.Pool); onPool {
		return errNotInTx
	}
	if env.GetEventId() == "" || env.GetType() == "" {
		return errors.New("an event needs an event id and a type")
	}
	payload, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(env)
	if err != nil {
		return fmt.Errorf("serialize event %q: %w", env.GetType(), err)
	}
	// clock_timestamp() keeps events from one transaction in the order they were written.
	_, err = s.q.Exec(ctx, `
		insert into outbox_events (id, type, payload, correlation_id, created_at)
		values ($1::uuid, $2, $3::jsonb, nullif($4, ''), clock_timestamp())`,
		env.GetEventId(), env.GetType(), string(payload), env.GetCorrelationId())
	if err != nil {
		return fmt.Errorf("write event %q to the outbox: %w", env.GetType(), err)
	}
	return nil
}

// PendingEvents returns events not yet published, oldest first.
func (s *Store) PendingEvents(ctx context.Context, limit int) ([]OutboxEvent, error) {
	rows, err := s.q.Query(ctx, `
		select id::text, type, payload::text, coalesce(correlation_id, '')
		from outbox_events
		where published_at is null
		order by created_at, id
		limit $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("read pending events: %w", err)
	}
	defer rows.Close()

	var events []OutboxEvent
	for rows.Next() {
		var e OutboxEvent
		if err := rows.Scan(&e.ID, &e.Type, &e.Payload, &e.CorrelationID); err != nil {
			return nil, fmt.Errorf("read pending event: %w", err)
		}
		events = append(events, e)
	}
	return events, rows.Err()
}

// MarkEventPublished records that the broker has confirmed the event.
func (s *Store) MarkEventPublished(ctx context.Context, id string) error {
	_, err := s.q.Exec(ctx, `update outbox_events set published_at = now() where id = $1::uuid`, id)
	if err != nil {
		return fmt.Errorf("mark event %s as published: %w", id, err)
	}
	return nil
}
