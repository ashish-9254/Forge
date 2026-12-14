// Package members resolves member ids to names and avatars: from the local cache
// first, then from Identity when something is missing.
package members

import (
	"context"
	"fmt"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/types/known/emptypb"

	identitypb "tracker/gen/go/identity"
)

// IdentityClient calls Identity over gRPC.
type IdentityClient struct {
	conn    *grpc.ClientConn
	client  identitypb.IdentityServiceClient
	timeout time.Duration
}

// NewIdentityClient prepares a client. It does not connect yet, so Tracker starts
// fine even when Identity is down.
func NewIdentityClient(addr string, timeout time.Duration) (*IdentityClient, error) {
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, fmt.Errorf("create identity client for %q: %w", addr, err)
	}
	return &IdentityClient{
		conn:    conn,
		client:  identitypb.NewIdentityServiceClient(conn),
		timeout: timeout,
	}, nil
}

func (c *IdentityClient) Close() error { return c.conn.Close() }

// Summaries asks Identity for the given members, using the token and correlation
// id of the request being served (taken from ctx). Ids Identity does not know are
// simply missing from the result.
func (c *IdentityClient) Summaries(ctx context.Context, ids []string) ([]*identitypb.MemberSummary, error) {
	ctx, cancel := context.WithTimeout(forward(ctx), c.timeout)
	defer cancel()

	resp, err := c.client.GetMemberSummaries(ctx, &identitypb.GetMemberSummariesRequest{Ids: ids})
	if err != nil {
		return nil, fmt.Errorf("identity GetMemberSummaries: %w", err)
	}
	return resp.GetMembers(), nil
}

// SigningKeys fetches Identity's public keys, used to verify tokens locally.
// The call is public, so it needs no token.
func (c *IdentityClient) SigningKeys(ctx context.Context) ([]*identitypb.SigningKey, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	resp, err := c.client.GetSigningKeys(ctx, &emptypb.Empty{})
	if err != nil {
		return nil, fmt.Errorf("identity GetSigningKeys: %w", err)
	}
	return resp.GetKeys(), nil
}

// forward copies the caller's token and correlation id from the incoming request
// to the outgoing call. Nothing else is passed on.
func forward(ctx context.Context) context.Context {
	in, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return ctx
	}
	out := metadata.MD{}
	for _, key := range []string{"authorization", "x-correlation-id"} {
		if v := in.Get(key); len(v) > 0 {
			out.Set(key, v...)
		}
	}
	return metadata.NewOutgoingContext(ctx, out)
}

// Member fetches one member's full record, including platform roles, from Identity,
// using the caller's token. Identity allows this for Mentors and Admins.
func (c *IdentityClient) Member(ctx context.Context, id string) (*identitypb.Member, error) {
	ctx, cancel := context.WithTimeout(forward(ctx), c.timeout)
	defer cancel()

	m, err := c.client.GetMember(ctx, &identitypb.GetMemberRequest{Id: id})
	if err != nil {
		return nil, fmt.Errorf("identity GetMember: %w", err)
	}
	return m, nil
}
