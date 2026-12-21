package store

import (
	"context"
	"fmt"
)

// FlagOpenTasksOfMember writes an internal timeline entry, with no actor, on every open task
// (any state but Done and Cancelled, in an active project) assigned to a deactivated member.
// A task is flagged once per assignment: it is flagged again only after it is handed to that
// member again. Nothing is reassigned. It returns how many tasks were flagged.
func (s *Store) FlagOpenTasksOfMember(ctx context.Context, memberID string) (int, error) {
	tag, err := s.q.Exec(ctx, `
		insert into timeline_events (id, task_id, type, data, visibility, created_at)
		select gen_random_uuid(), t.id, 'assignee_deactivated', jsonb_build_object('member_id', t.assignee_id::text),
		       'internal', clock_timestamp()
		from tasks t
		join projects p on p.id = t.project_id
		where t.assignee_id = $1::uuid
		  and t.state not in ('done', 'cancelled')
		  and p.status = 'active'
		  and not exists (
		      select 1 from timeline_events e
		      where e.task_id = t.id and e.type = 'assignee_deactivated' and e.data->>'member_id' = t.assignee_id::text
		        and e.created_at >= coalesce(
		            (select max(h.created_at) from handoffs h where h.task_id = t.id and h.to_id = t.assignee_id),
		            '-infinity'::timestamptz))`, memberID)
	if err != nil {
		return 0, fmt.Errorf("flag the open tasks of member %s: %w", memberID, err)
	}
	return int(tag.RowsAffected()), nil
}

// ApplyPlatformCeiling checks every project role a member holds against the platform roles they
// have now. A project role needs the platform role of the same name (mentor or developer). A role
// the platform roles no longer allow is flagged, not removed, for an Admin to resolve. A flagged
// role that is allowed again is cleared. It returns how many rows were flagged and cleared.
func (s *Store) ApplyPlatformCeiling(ctx context.Context, memberID string, platformRoles []string) (flagged, cleared int, err error) {
	if platformRoles == nil {
		platformRoles = []string{} // an empty list, not NULL, which would match nothing
	}
	flag, err := s.q.Exec(ctx, `
		update project_members set flag_reason = 'platform roles no longer include ' || role
		where member_id = $1::uuid and flag_reason is null and role <> all($2::text[])`, memberID, platformRoles)
	if err != nil {
		return 0, 0, fmt.Errorf("flag the memberships of %s: %w", memberID, err)
	}
	clear, err := s.q.Exec(ctx, `
		update project_members set flag_reason = null
		where member_id = $1::uuid and flag_reason is not null and role = any($2::text[])`, memberID, platformRoles)
	if err != nil {
		return 0, 0, fmt.Errorf("clear the flags of %s: %w", memberID, err)
	}
	return int(flag.RowsAffected()), int(clear.RowsAffected()), nil
}
