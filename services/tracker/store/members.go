package store

import (
	"context"
	"fmt"

	identitypb "tracker/gen/go/identity"
)

// UpsertMember saves a member into the cache, unless the cache already holds the
// same or a newer version. It reports whether the cache changed, so an event that
// arrives late or twice does no harm.
func (s *Store) UpsertMember(ctx context.Context, m *identitypb.MemberSummary) (bool, error) {
	tag, err := s.q.Exec(ctx, `
		insert into member_cache (member_id, display_name, avatar_url, active, kind, version, updated_at)
		values ($1::uuid, $2, nullif($3, ''), $4, $5, $6, now())
		on conflict (member_id) do update set
			display_name = excluded.display_name,
			avatar_url   = excluded.avatar_url,
			active       = excluded.active,
			kind         = excluded.kind,
			version      = excluded.version,
			updated_at   = now()
		where member_cache.version < excluded.version`,
		m.GetId(), m.GetDisplayName(), m.GetAvatarUrl(), m.GetActive(), kindToText(m.GetKind()), m.GetVersion())
	if err != nil {
		return false, fmt.Errorf("save member %q in cache: %w", m.GetId(), err)
	}
	return tag.RowsAffected() == 1, nil
}

// GetMembers returns the cached members for the given ids, keyed by id. Ids that
// are not cached are simply missing from the result: the caller decides what to do.
func (s *Store) GetMembers(ctx context.Context, ids []string) (map[string]*identitypb.MemberSummary, error) {
	found := make(map[string]*identitypb.MemberSummary, len(ids))
	if len(ids) == 0 {
		return found, nil
	}
	rows, err := s.q.Query(ctx, `
		select member_id::text, display_name, coalesce(avatar_url, ''), active, kind, version
		from member_cache
		where member_id = any($1::uuid[])`, ids)
	if err != nil {
		return nil, fmt.Errorf("read members from cache: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		m := &identitypb.MemberSummary{}
		var kind string
		if err := rows.Scan(&m.Id, &m.DisplayName, &m.AvatarUrl, &m.Active, &kind, &m.Version); err != nil {
			return nil, fmt.Errorf("read cached member: %w", err)
		}
		m.Kind = kindFromText(kind)
		found[m.Id] = m
	}
	return found, rows.Err()
}

func kindToText(k identitypb.MemberKind) string {
	if k == identitypb.MemberKind_MEMBER_KIND_BOT {
		return "bot"
	}
	return "human"
}

func kindFromText(s string) identitypb.MemberKind {
	if s == "bot" {
		return identitypb.MemberKind_MEMBER_KIND_BOT
	}
	return identitypb.MemberKind_MEMBER_KIND_HUMAN
}
