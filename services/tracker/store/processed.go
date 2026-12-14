package store

import (
	"context"
	"fmt"
)

// MarkProcessed records that an event has been handled. It returns true the first
// time an event id is seen and false for a repeat, so a repeated event can be skipped.
// Call it in the same transaction as the change the event causes.
func (s *Store) MarkProcessed(ctx context.Context, eventID string) (bool, error) {
	tag, err := s.q.Exec(ctx, `
		insert into processed_events (event_id) values ($1)
		on conflict (event_id) do nothing`, eventID)
	if err != nil {
		return false, fmt.Errorf("record event %q as processed: %w", eventID, err)
	}
	return tag.RowsAffected() == 1, nil
}
