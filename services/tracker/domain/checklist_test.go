package domain

import (
	"slices"
	"strings"
	"testing"
)

func TestChecklistText(t *testing.T) {
	if got, err := CleanSubtaskText("  Write tests "); err != nil || got != "Write tests" {
		t.Fatalf("expected a trimmed text, got %q, %v", got, err)
	}
	for _, raw := range []string{"", "   ", strings.Repeat("x", 201), "two\nlines"} {
		if _, err := CleanSubtaskText(raw); outcome(err) != "invalid" {
			t.Errorf("%q: expected a validation error, got %v", raw, err)
		}
	}
	if _, err := CleanSubtaskText(strings.Repeat("x", 200)); err != nil {
		t.Fatalf("200 characters is allowed: %v", err)
	}
}

func TestMoveItem(t *testing.T) {
	ids := []string{"a", "b", "c", "d"}
	cases := []struct {
		id   string
		pos  int
		want []string
	}{
		{"d", 1, []string{"d", "a", "b", "c"}},
		{"a", 3, []string{"b", "c", "a", "d"}},
		{"a", 99, []string{"b", "c", "d", "a"}},
		{"c", 0, []string{"c", "a", "b", "d"}},
		{"b", 2, []string{"a", "b", "c", "d"}},
		{"zzz", 1, []string{"a", "b", "c", "d"}},
	}
	for _, c := range cases {
		if got := MoveItem(ids, c.id, c.pos); !slices.Equal(got, c.want) {
			t.Errorf("move %s to %d: expected %v, got %v", c.id, c.pos, c.want, got)
		}
	}
	if !slices.Equal(ids, []string{"a", "b", "c", "d"}) {
		t.Fatal("the original list must not change")
	}
}

func TestWouldCycle(t *testing.T) {
	edges := [][2]string{{"a", "b"}, {"b", "c"}, {"x", "c"}} // a blocks b, b blocks c, x blocks c

	cases := []struct {
		name             string
		blocker, waiting string
		want             bool
	}{
		{"a task blocking itself", "a", "a", true},
		{"closing a direct loop", "b", "a", true},
		{"closing a loop through a chain", "c", "a", true},
		{"a new edge that is no loop", "a", "c", false},
		{"between unrelated tasks", "y", "z", false},
		{"an edge that already exists", "a", "b", false},
		{"into a task that only others block", "c", "x", true},
	}
	for _, c := range cases {
		if got := WouldCycle(edges, c.blocker, c.waiting); got != c.want {
			t.Errorf("%s: expected %v, got %v", c.name, c.want, got)
		}
	}
}
