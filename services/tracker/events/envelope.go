package events

import (
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	eventspb "tracker/gen/go/events"
)

// NewEnvelope starts an event published by Tracker: a fresh event id (the key consumers
// dedupe on), the time, and the correlation id of the request that caused it. The caller
// sets the payload, then saves it with Store.AddEvent in the same transaction as the change.
func NewEnvelope(eventType, correlationID string) *eventspb.EventEnvelope {
	return &eventspb.EventEnvelope{
		EventId:       uuid.NewString(),
		Type:          eventType,
		OccurredAt:    timestamppb.Now(),
		CorrelationId: correlationID,
		Producer:      "tracker",
	}
}
