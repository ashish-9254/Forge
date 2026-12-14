package members

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	identitypb "tracker/gen/go/identity"
)

type fakeCache struct {
	rows map[string]*identitypb.MemberSummary
}

func newFakeCache(members ...*identitypb.MemberSummary) *fakeCache {
	c := &fakeCache{rows: map[string]*identitypb.MemberSummary{}}
	for _, m := range members {
		c.rows[m.Id] = m
	}
	return c
}

func (c *fakeCache) GetMembers(_ context.Context, ids []string) (map[string]*identitypb.MemberSummary, error) {
	found := map[string]*identitypb.MemberSummary{}
	for _, id := range ids {
		if m := c.rows[id]; m != nil {
			found[id] = m
		}
	}
	return found, nil
}

func (c *fakeCache) UpsertMember(_ context.Context, m *identitypb.MemberSummary) (bool, error) {
	c.rows[m.Id] = m
	return true, nil
}

type fakeDirectory struct {
	known map[string]*identitypb.MemberSummary
	err   error
	calls [][]string
}

func (d *fakeDirectory) Summaries(_ context.Context, ids []string) ([]*identitypb.MemberSummary, error) {
	d.calls = append(d.calls, ids)
	if d.err != nil {
		return nil, d.err
	}
	var out []*identitypb.MemberSummary
	for _, id := range ids {
		if m := d.known[id]; m != nil {
			out = append(out, m)
		}
	}
	return out, nil
}

func member(id, name string) *identitypb.MemberSummary {
	return &identitypb.MemberSummary{Id: id, DisplayName: name, Active: true, Version: 1}
}

func TestCachedMembersDoNotCallIdentity(t *testing.T) {
	a := uuid.NewString()
	dir := &fakeDirectory{}

	got, err := NewResolver(newFakeCache(member(a, "Aman")), dir).Resolve(context.Background(), []string{a})

	if err != nil || len(got) != 1 || got[a].DisplayName != "Aman" {
		t.Fatalf("expected Aman from the cache, got %v, %v", got, err)
	}
	if len(dir.calls) != 0 {
		t.Fatalf("Identity should not be called when everything is cached, got %v", dir.calls)
	}
}

func TestMissingMembersAreFetchedThenCached(t *testing.T) {
	a := uuid.NewString()
	cache := newFakeCache()
	dir := &fakeDirectory{known: map[string]*identitypb.MemberSummary{a: member(a, "Riya")}}
	r := NewResolver(cache, dir)

	got, err := r.Resolve(context.Background(), []string{a})
	if err != nil || got[a] == nil || got[a].DisplayName != "Riya" {
		t.Fatalf("expected Riya from Identity, got %v, %v", got, err)
	}
	if len(dir.calls) != 1 || !slices.Equal(dir.calls[0], []string{a}) {
		t.Fatalf("expected one Identity call for [%s], got %v", a, dir.calls)
	}
	if cache.rows[a] == nil {
		t.Fatal("the member from Identity should be saved in the cache")
	}

	// The second time it is served from the cache.
	if _, err := r.Resolve(context.Background(), []string{a}); err != nil {
		t.Fatal(err)
	}
	if len(dir.calls) != 1 {
		t.Fatalf("a cached member should not call Identity again, got %v", dir.calls)
	}
}

func TestIdentityDownStillReturnsCachedMembers(t *testing.T) {
	cachedID, missingID := uuid.NewString(), uuid.NewString()
	dir := &fakeDirectory{err: errors.New("connection refused")}

	got, err := NewResolver(newFakeCache(member(cachedID, "Aman")), dir).
		Resolve(context.Background(), []string{cachedID, missingID})

	if err != nil {
		t.Fatalf("Identity being down must not be an error, got %v", err)
	}
	if got[cachedID] == nil || got[cachedID].DisplayName != "Aman" {
		t.Fatalf("the cached member should still be returned, got %v", got)
	}
	if got[missingID] != nil {
		t.Fatal("a member nobody has should be left out")
	}
}

func TestMembersNobodyKnowsAreLeftOut(t *testing.T) {
	dir := &fakeDirectory{known: map[string]*identitypb.MemberSummary{}}

	got, err := NewResolver(newFakeCache(), dir).Resolve(context.Background(), []string{uuid.NewString()})

	if err != nil || len(got) != 0 {
		t.Fatalf("expected an empty result and no error, got %v, %v", got, err)
	}
}

func TestDuplicatesAndBadIdsAreHandled(t *testing.T) {
	a := uuid.NewString()
	dir := &fakeDirectory{known: map[string]*identitypb.MemberSummary{a: member(a, "Riya")}}

	got, err := NewResolver(newFakeCache(), dir).Resolve(context.Background(),
		[]string{a, a, "not-a-uuid", "", strings.ToUpper(a)})

	if err != nil || got[a] == nil {
		t.Fatalf("expected Riya, got %v, %v", got, err)
	}
	if len(dir.calls) != 1 || !slices.Equal(dir.calls[0], []string{a}) {
		t.Fatalf("Identity should be asked once, for [%s] only, got %v", a, dir.calls)
	}
}
