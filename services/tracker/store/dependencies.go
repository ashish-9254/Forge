package store

import (
	"context"
	"fmt"
)

// AddDependency records that blocker must finish before waiting can. It reports whether
// anything was added (false when the link already existed).
func (s *Store) AddDependency(ctx context.Context, blockerID, waitingID string) (bool, error) {
	tag, err := s.q.Exec(ctx, `
		insert into task_dependencies (blocker_id, blocked_id) values ($1::uuid, $2::uuid)
		on conflict do nothing`, blockerID, waitingID)
	if err != nil {
		return false, fmt.Errorf("add dependency: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// RemoveDependency reports whether a link was removed (false when there was none).
func (s *Store) RemoveDependency(ctx context.Context, blockerID, waitingID string) (bool, error) {
	tag, err := s.q.Exec(ctx, `
		delete from task_dependencies where blocker_id = $1::uuid and blocked_id = $2::uuid`, blockerID, waitingID)
	if err != nil {
		return false, fmt.Errorf("remove dependency: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// ProjectDependencies returns every (blocker, blocked) pair among a project's tasks.
func (s *Store) ProjectDependencies(ctx context.Context, projectID string) ([][2]string, error) {
	rows, err := s.q.Query(ctx, `
		select d.blocker_id::text, d.blocked_id::text
		from task_dependencies d join tasks t on t.id = d.blocker_id
		where t.project_id = $1::uuid`, projectID)
	if err != nil {
		return nil, fmt.Errorf("read project dependencies: %w", err)
	}
	defer rows.Close()

	var edges [][2]string
	for rows.Next() {
		var e [2]string
		if err := rows.Scan(&e[0], &e[1]); err != nil {
			return nil, fmt.Errorf("read dependency: %w", err)
		}
		edges = append(edges, e)
	}
	return edges, rows.Err()
}
