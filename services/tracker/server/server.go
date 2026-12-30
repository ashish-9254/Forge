// Package server implements the TrackerService gRPC calls.
package server

import (
	"context"
	"log/slog"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"tracker/auth"
	identitypb "tracker/gen/go/identity"
	trackerpb "tracker/gen/go/tracker"
	"tracker/store"
)

// DB runs queries, alone or grouped in one transaction (*store.DB fits).
type DB interface {
	InTx(ctx context.Context, fn func(*store.Store) error) error
	Store() *store.Store
}

// MemberResolver turns member ids into names, from the cache first (*members.Resolver fits).
type MemberResolver interface {
	Resolve(ctx context.Context, ids []string) (map[string]*identitypb.MemberSummary, error)
}

// PlatformRoles looks up a member's platform roles in Identity (*members.IdentityClient fits).
type PlatformRoles interface {
	Member(ctx context.Context, id string) (*identitypb.Member, error)
}

// Server answers Tracker's gRPC calls. Calls it does not implement yet return UNIMPLEMENTED.
type Server struct {
	trackerpb.UnimplementedTrackerServiceServer
	db        DB
	members   MemberResolver
	identity  PlatformRoles
	triageBot string // may be empty
}

func New(db DB, members MemberResolver, identity PlatformRoles) *Server {
	return &Server{db: db, members: members, identity: identity}
}

func callerFrom(ctx context.Context) (auth.Caller, error) {
	c, ok := auth.CallerFrom(ctx)
	if !ok {
		return auth.Caller{}, status.Error(codes.Unauthenticated, "not logged in")
	}
	return c, nil
}

// requireScope refuses a scoped token (a personal access token) that lacks the scope.
// A normal login token has no scope limit.
func requireScope(c auth.Caller, scope string) error {
	if !c.HasScope(scope) {
		return status.Errorf(codes.PermissionDenied, "this token does not allow %s", scope)
	}
	return nil
}

// internal logs the real cause with the correlation id and gives the caller a generic message.
func internal(ctx context.Context, what string, err error) error {
	slog.Error(what, "correlation_id", auth.CorrelationID(ctx), "error", err)
	return status.Error(codes.Internal, "internal error")
}
