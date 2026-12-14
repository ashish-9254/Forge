package events

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	eventspb "tracker/gen/go/events"
	identitypb "tracker/gen/go/identity"
	"tracker/store"
)

// MemberKeys are the routing keys Tracker's queue binds to. Add a key here only
// together with the code that handles it.
var MemberKeys = []string{"member.created", "member.updated", "member.deactivated"}

// Transactor runs a function inside one database transaction (*store.DB fits).
type Transactor interface {
	InTx(ctx context.Context, fn func(*store.Store) error) error
}

// MemberHandler keeps member_cache current from member events.
type MemberHandler struct {
	db Transactor
}

func NewMemberHandler(db Transactor) *MemberHandler {
	return &MemberHandler{db: db}
}

// Handle applies one event. Recording the event id and updating the cache happen in
// one transaction, so a repeated event is skipped and a failure leaves no trace.
func (h *MemberHandler) Handle(ctx context.Context, body []byte) error {
	env := &eventspb.EventEnvelope{}
	if err := proto.Unmarshal(body, env); err != nil {
		return fmt.Errorf("%w: not an EventEnvelope: %v", ErrPermanent, err)
	}

	member, isMemberEvent := memberPayload(env)
	if !isMemberEvent {
		slog.Debug("ignoring an event Tracker does not use", "type", env.GetType())
		return nil
	}
	if env.GetEventId() == "" {
		return fmt.Errorf("%w: %s event has no event_id", ErrPermanent, env.GetType())
	}
	if member == nil {
		return fmt.Errorf("%w: %s event carries no member", ErrPermanent, env.GetType())
	}
	if _, err := uuid.Parse(member.GetId()); err != nil {
		return fmt.Errorf("%w: %s event has member id %q, which is not a UUID", ErrPermanent, env.GetType(), member.GetId())
	}

	return h.db.InTx(ctx, func(s *store.Store) error {
		first, err := s.MarkProcessed(ctx, env.GetEventId())
		if err != nil {
			return err
		}
		if !first {
			slog.Info("event already processed; skipping", "event_id", env.GetEventId(), "type", env.GetType())
			return nil
		}
		applied, err := s.UpsertMember(ctx, member)
		if err != nil {
			return err
		}
		slog.Info("member cache updated",
			"event_id", env.GetEventId(), "type", env.GetType(),
			"member", member.GetId(), "version", member.GetVersion(), "applied", applied)
		return nil
	})
}

// memberPayload returns the member carried by a member event, and whether this is a member event at all.
func memberPayload(env *eventspb.EventEnvelope) (*identitypb.MemberSummary, bool) {
	switch {
	case env.GetMemberCreated() != nil:
		return env.GetMemberCreated().GetMember(), true
	case env.GetMemberUpdated() != nil:
		return env.GetMemberUpdated().GetMember(), true
	case env.GetMemberDeactivated() != nil:
		return env.GetMemberDeactivated().GetMember(), true
	}
	return nil, false
}
