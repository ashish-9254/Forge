package domain

import (
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestANewTaskIsCleanedAndGetsDefaults(t *testing.T) {
	reviewer, label := uuid.NewString(), uuid.NewString()

	got, err := ValidateNewTask(NewTask{
		Title: "  Draw the map ", Description: " Why ", AcceptanceCriteria: " 1. Works ", Type: "bug",
		ReviewerID: strings.ToUpper(reviewer), LabelIDs: []string{label, strings.ToUpper(label)},
	})

	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "Draw the map" || got.Description != "Why" || got.AcceptanceCriteria != "1. Works" ||
		got.Priority != "medium" || got.ReviewerID != reviewer || got.MilestoneID != "" ||
		len(got.LabelIDs) != 1 || got.LabelIDs[0] != label {
		t.Fatalf("unexpected result %+v", got)
	}
}

func TestInvalidNewTasksAreRejected(t *testing.T) {
	ok := NewTask{Title: "Draw the map", Type: "feature"}
	with := func(change func(*NewTask)) NewTask {
		n := ok
		change(&n)
		return n
	}
	manyLabels := make([]string, 21)
	for i := range manyLabels {
		manyLabels[i] = uuid.NewString()
	}
	cases := map[string]NewTask{
		"no title":                  with(func(n *NewTask) { n.Title = "   " }),
		"a title too long":          with(func(n *NewTask) { n.Title = strings.Repeat("x", 201) }),
		"a title with a line break": with(func(n *NewTask) { n.Title = "one\ntwo" }),
		"a description too long":    with(func(n *NewTask) { n.Description = strings.Repeat("x", 20001) }),
		"criteria too long":         with(func(n *NewTask) { n.AcceptanceCriteria = strings.Repeat("x", 20001) }),
		"no type":                   with(func(n *NewTask) { n.Type = "" }),
		"an unknown type":           with(func(n *NewTask) { n.Type = "epic" }),
		"an unknown priority":       with(func(n *NewTask) { n.Priority = "whenever" }),
		"a negative estimate":       with(func(n *NewTask) { n.Estimate = -1 }),
		"an estimate over 1000":     with(func(n *NewTask) { n.Estimate = 1001 }),
		"a reviewer that is no id":  with(func(n *NewTask) { n.ReviewerID = "riya" }),
		"a milestone that is no id": with(func(n *NewTask) { n.MilestoneID = "beta" }),
		"a label that is no id":     with(func(n *NewTask) { n.LabelIDs = []string{"bug"} }),
		"an empty label id":         with(func(n *NewTask) { n.LabelIDs = []string{""} }),
		"more than 20 labels":       with(func(n *NewTask) { n.LabelIDs = manyLabels }),
	}
	for name, in := range cases {
		if _, err := ValidateNewTask(in); !isValidation(err) {
			t.Errorf("%s: expected a ValidationError with a message, got %v", name, err)
		}
	}
	for _, estimate := range []int32{0, 1000} {
		if _, err := ValidateNewTask(with(func(n *NewTask) { n.Estimate = estimate })); err != nil {
			t.Errorf("an estimate of %d is allowed: %v", estimate, err)
		}
	}
}

func TestTaskRefs(t *testing.T) {
	id := uuid.NewString()
	for raw, want := range map[string]TaskRef{
		id:           {ID: id},
		"  CHK-142 ": {ProjectKey: "CHK", Number: 142},
		"chk-7":      {ProjectKey: "CHK", Number: 7},
		"A1-1":       {ProjectKey: "A1", Number: 1},
	} {
		if got, err := ParseTaskRef(raw); err != nil || got != want {
			t.Errorf("%q: expected %+v, got %+v, %v", raw, want, got, err)
		}
	}
	for _, raw := range []string{"", "  ", "hello", "CHK_1", "CHK-", "CHK-0", "-5", "C-1", "TOOLONGKEY1-1", "CHK-1234567890"} {
		if _, err := ParseTaskRef(raw); !isValidation(err) {
			t.Errorf("%q: expected a ValidationError, got %v", raw, err)
		}
	}
}
