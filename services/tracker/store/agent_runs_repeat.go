package store

import (
	"context"
	"fmt"
)

// RunSucceeded says whether this agent already finished a run for this trigger successfully.
func (s *Store) RunSucceeded(ctx context.Context, agent, botID, trigger string) (bool, error) {
	var done bool
	err := s.q.QueryRow(ctx, `
        select exists(select 1 from agent_runs
                      where agent = $1 and trigger = $2 and bot_id = $3::uuid and status = 'succeeded')`,
		agent, trigger, botID).Scan(&done)
	if err != nil {
		return false, fmt.Errorf("look for an earlier run: %w", err)
	}
	return done, nil
}
