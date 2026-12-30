package server

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// refuseRepeat stops an agent from doing the same work twice. The AI service has no database, so
// Tracker's run log is how it knows that an event delivered again was already handled.
func (s *Server) refuseRepeat(ctx context.Context, agent, botID, trigger string) error {
	if trigger == "" {
		return nil
	}
	done, err := s.db.Store().RunSucceeded(ctx, agent, botID, trigger)
	if err != nil {
		return internal(ctx, "check for a repeated run", err)
	}
	if done {
		return status.Error(codes.AlreadyExists, "this trigger was already handled")
	}
	return nil
}
