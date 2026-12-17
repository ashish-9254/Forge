package domain

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestCommentBodiesAreTrimmedRequiredAndLimited(t *testing.T) {
	got, err := CleanCommentBody("  Looks **good**\n\n- one\n")
	if err != nil || got != "Looks **good**\n\n- one" {
		t.Fatalf("unexpected body %q, %v", got, err)
	}
	if _, err := CleanCommentBody(strings.Repeat("é", 10000)); err != nil {
		t.Fatalf("10000 characters should fit: %v", err)
	}
	for _, raw := range []string{"", "  \n ", strings.Repeat("a", 10001), "bad\x00body"} {
		if _, err := CleanCommentBody(raw); handoffOutcome(err) != "invalid" {
			t.Errorf("%.12q: expected a validation error, got %v", raw, err)
		}
	}
}

func TestCommentRights(t *testing.T) {
	plain, manager, admin := Actor{}, Actor{IsMentor: true}, Actor{IsAdmin: true}
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"a member writes a public comment", CheckAddComment("public", plain), "ok"},
		{"a member cannot write an internal one", CheckAddComment("internal", plain), "denied"},
		{"a mentor writes an internal one", CheckAddComment("internal", manager), "ok"},
		{"an admin writes an internal one", CheckAddComment("internal", admin), "ok"},
		{"the author edits", CheckEditComment("a", "a", false), "ok"},
		{"nobody else edits", CheckEditComment("a", "b", false), "denied"},
		{"a deleted comment stays as it is", CheckEditComment("a", "a", true), "rule"},
		{"the author deletes", CheckDeleteComment("a", "a", plain), "ok"},
		{"an admin deletes any", CheckDeleteComment("a", "b", admin), "ok"},
		{"a mentor cannot delete another's", CheckDeleteComment("a", "b", manager), "denied"},
		{"a member cannot delete another's", CheckDeleteComment("a", "b", plain), "denied"},
	}
	for _, c := range cases {
		if got := handoffOutcome(c.err); got != c.want {
			t.Errorf("%s: expected %s, got %s (%v)", c.name, c.want, got, c.err)
		}
	}
}

func TestMentionIdsAreCleanedAndChecked(t *testing.T) {
	const a, b, c = "11111111-1111-1111-1111-111111111111", "22222222-2222-2222-2222-222222222222", "33333333-3333-3333-3333-333333333333"
	ids, err := CleanMentionIDs([]string{"", strings.ToUpper(a), a, b})
	if err != nil || !slices.Equal(ids, []string{a, b}) {
		t.Fatalf("expected %v, got %v, %v", []string{a, b}, ids, err)
	}
	if _, err := CleanMentionIDs([]string{"nope"}); handoffOutcome(err) != "invalid" {
		t.Fatalf("expected a validation error, got %v", err)
	}
	var many []string
	for i := 0; i < 21; i++ {
		many = append(many, fmt.Sprintf("00000000-0000-0000-0000-%012d", i))
	}
	if _, err := CleanMentionIDs(many[:20]); err != nil {
		t.Fatalf("20 mentions should be fine: %v", err)
	}
	if _, err := CleanMentionIDs(many); handoffOutcome(err) != "invalid" {
		t.Fatalf("21 mentions should be refused, got %v", err)
	}

	roles := map[string][]string{a: {"developer"}, b: {"developer", "mentor"}}
	cases := []struct {
		name       string
		visibility string
		ids        []string
		want       string
	}{
		{"members in a public comment", "public", []string{a, b}, "ok"},
		{"a mentor in an internal comment", "internal", []string{b}, "ok"},
		{"a developer in an internal comment", "internal", []string{a, b}, "invalid"},
		{"somebody outside the project", "public", []string{c}, "invalid"},
		{"nobody", "internal", nil, "ok"},
	}
	for _, tc := range cases {
		if got := handoffOutcome(CheckMentions(tc.visibility, tc.ids, roles)); got != tc.want {
			t.Errorf("%s: expected %s, got %s", tc.name, tc.want, got)
		}
	}
}
