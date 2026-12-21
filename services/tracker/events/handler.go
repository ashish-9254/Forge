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
var MemberKeys = []string{"member.created", "member.updated", "member.deactivated", "member.roles_changed"}

// Transactor runs a function inside one database transaction (*store.DB fits).
type Transactor interface {
	InTx(ctx context.Context, fn func(*store.Store) error) error
}

// MemberHandler keeps member_cache current from member events, flags the open tasks of
// deactivated members, and flags memberships that a change of platform roles no longer allows.
type MemberHandler struct {
	db Transactor
}

func NewMemberHandler(db Transactor) *MemberHandler {
	return &MemberHandler{db: db}
}

// Handle applies one event. Recording the event id and applying the change happen in
// one transaction, so a repeated event is skipped and a failure leaves no trace.
func (h *MemberHandler) Handle(ctx context.Context, body []byte) error {
	env := &eventspb.EventEnvelope{}
	if err := proto.Unmarshal(body, env); err != nil {
		return fmt.Errorf("%w: not an EventEnvelope: %v", ErrPermanent, err)
	}
	if roles := env.GetMemberRolesChanged(); roles != nil {
		return h.handleRolesChanged(ctx, env, roles)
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
		if env.GetMemberDeactivated() != nil {
			return flagTasksOfInactiveMember(ctx, s, member.GetId(), env.GetEventId())
		}
		return nil
	})
}

// flagTasksOfInactiveMember flags the open tasks of a member, but only if the cache now says they
// are inactive: a deactivation that arrives after a newer reactivation must flag nothing. It looks
// at the cache, not at whether this event changed it, because the cache may already have learned
// of the deactivation some other way.
func flagTasksOfInactiveMember(ctx context.Context, s *store.Store, memberID, eventID string) error {
	cached, err := s.GetMembers(ctx, []string{memberID})
	if err != nil {
		return err
	}
	if m := cached[memberID]; m == nil || m.GetActive() {
		return nil
	}
	n, err := s.FlagOpenTasksOfMember(ctx, memberID)
	if err != nil {
		return err
	}
	slog.Info("flagged the open tasks of a deactivated member", "event_id", eventID, "member", memberID, "tasks", n)
	return nil
}

// handleRolesChanged flags the project roles the member's new platform roles no longer allow, and
// clears the flags of those they allow again. Events are applied in the order they are delivered.
func (h *MemberHandler) handleRolesChanged(ctx context.Context, env *eventspb.EventEnvelope, ev *eventspb.MemberRolesChanged) error {
	if env.GetEventId() == "" {
		return fmt.Errorf("%w: %s event has no event_id", ErrPermanent, env.GetType())
	}
	if _, err := uuid.Parse(ev.GetMemberId()); err != nil {
		return fmt.Errorf("%w: %s event has member id %q, which is not a UUID", ErrPermanent, env.GetType(), ev.GetMemberId())
	}
	roles := roleNames(ev.GetRoles())

	return h.db.InTx(ctx, func(s *store.Store) error {
		first, err := s.MarkProcessed(ctx, env.GetEventId())
		if err != nil {
			return err
		}
		if !first {
			slog.Info("event already processed; skipping", "event_id", env.GetEventId(), "type", env.GetType())
			return nil
		}
		flagged, cleared, err := s.ApplyPlatformCeiling(ctx, ev.GetMemberId(), roles)
		if err != nil {
			return err
		}
		slog.Info("platform roles applied to memberships",
			"event_id", env.GetEventId(), "member", ev.GetMemberId(), "roles", roles, "flagged", flagged, "cleared", cleared)
		return nil
	})
}

func roleNames(roles []identitypb.Role) []string {
	out := make([]string, 0, len(roles))
	for _, r := range roles {
		switch r {
		case identitypb.Role_ROLE_ADMIN:
			out = append(out, "admin")
		case identitypb.Role_ROLE_MENTOR:
			out = append(out, "mentor")
		case identitypb.Role_ROLE_DEVELOPER:
			out = append(out, "developer")
		}
	}
	return out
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
