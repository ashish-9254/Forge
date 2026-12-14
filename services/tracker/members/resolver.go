package members

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/google/uuid"

	identitypb "tracker/gen/go/identity"
)

// Cache is the part of the database layer the resolver needs (*store.Store fits).
type Cache interface {
	GetMembers(ctx context.Context, ids []string) (map[string]*identitypb.MemberSummary, error)
	UpsertMember(ctx context.Context, m *identitypb.MemberSummary) (bool, error)
}

// Directory is the part of Identity the resolver needs (*IdentityClient fits).
type Directory interface {
	Summaries(ctx context.Context, ids []string) ([]*identitypb.MemberSummary, error)
}

// Resolver turns member ids into summaries, so names keep showing when Identity is down.
type Resolver struct {
	cache    Cache
	identity Directory
}

func NewResolver(cache Cache, identity Directory) *Resolver {
	return &Resolver{cache: cache, identity: identity}
}

// Resolve returns the members it can find, keyed by id. It reads the cache first and
// asks Identity only for ids the cache does not have. If Identity cannot be reached
// it still returns what the cache had, and ids nobody knows are left out.
// Only a database failure is returned as an error.
func (r *Resolver) Resolve(ctx context.Context, ids []string) (map[string]*identitypb.MemberSummary, error) {
	wanted := cleanIDs(ids)

	found, err := r.cache.GetMembers(ctx, wanted)
	if err != nil {
		return nil, fmt.Errorf("resolve members: %w", err)
	}
	if found == nil {
		found = map[string]*identitypb.MemberSummary{}
	}

	var missing []string
	for _, id := range wanted {
		if found[id] == nil {
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 {
		return found, nil
	}

	fetched, err := r.identity.Summaries(ctx, missing)
	if err != nil {
		slog.Warn("identity lookup failed; showing cached members only", "missing", len(missing), "error", err)
		return found, nil
	}
	for _, m := range fetched {
		if _, err := r.cache.UpsertMember(ctx, m); err != nil {
			slog.Warn("could not cache member from identity", "member", m.GetId(), "error", err)
		}
		found[m.GetId()] = m
	}
	return found, nil
}

// cleanIDs drops empty and malformed ids and duplicates, and writes every id in the
// one form the database returns (lower-case with dashes).
func cleanIDs(ids []string) []string {
	seen := make(map[string]bool, len(ids))
	clean := make([]string, 0, len(ids))
	for _, raw := range ids {
		u, err := uuid.Parse(raw)
		if err != nil {
			continue
		}
		id := u.String()
		if !seen[id] {
			seen[id] = true
			clean = append(clean, id)
		}
	}
	return clean
}
