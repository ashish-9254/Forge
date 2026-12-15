package domain

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func strp(s string) *string { return &s }

func current() ProjectState {
	return ProjectState{
		Name: "Chakra", Description: "Campus map", GithubRepo: "IMG/chakra",
		LeadID: "11111111-1111-4111-8111-111111111111", Status: "active",
	}
}

func TestNoChangesRequestedMeansNothingToWrite(t *testing.T) {
	u, err := PlanProjectUpdate(current(), ProjectChanges{})

	if err != nil || !u.IsEmpty() {
		t.Fatalf("expected an empty plan, got %+v, %v", u, err)
	}
}

func TestSendingTheCurrentValuesChangesNothing(t *testing.T) {
	u, err := PlanProjectUpdate(current(), ProjectChanges{
		Name: strp("  Chakra "), Description: strp("Campus map"), GithubRepo: strp(" IMG/chakra "),
		LeadID: strp(strings.ToUpper("11111111-1111-4111-8111-111111111111")), Status: strp("active"),
	})

	if err != nil || !u.IsEmpty() {
		t.Fatalf("expected an empty plan, got %+v, %v", u, err)
	}
}

func TestOnlyDifferingFieldsArePlanned(t *testing.T) {
	newLead := uuid.NewString()

	u, err := PlanProjectUpdate(current(), ProjectChanges{
		Name: strp("  Chakra Maps "), Description: strp("Campus map"), LeadID: strp(newLead), Status: strp("archived"),
	})

	if err != nil {
		t.Fatal(err)
	}
	if u.Name == nil || *u.Name != "Chakra Maps" || u.LeadID == nil || *u.LeadID != newLead ||
		u.Status == nil || *u.Status != "archived" {
		t.Fatalf("unexpected plan %+v", u)
	}
	if u.Description != nil || u.GithubRepo != nil {
		t.Fatalf("unchanged fields must not be planned, got %+v", u)
	}
}

func TestEmptyDescriptionAndRepoMeanClearThem(t *testing.T) {
	u, err := PlanProjectUpdate(current(), ProjectChanges{Description: strp("  "), GithubRepo: strp("")})

	if err != nil || u.Description == nil || *u.Description != "" || u.GithubRepo == nil || *u.GithubRepo != "" {
		t.Fatalf("expected both fields to be cleared, got %+v, %v", u, err)
	}
}

func TestInvalidChangesAreRejectedWithAMessageForTheCaller(t *testing.T) {
	cases := map[string]ProjectChanges{
		"empty name":            {Name: strp("   ")},
		"name too long":         {Name: strp(strings.Repeat("x", 101))},
		"description too long":  {Description: strp(strings.Repeat("x", 5001))},
		"repo without an owner": {GithubRepo: strp("chakra")},
		"lead that is no id":    {LeadID: strp("riya")},
		"clearing the lead":     {LeadID: strp("")},
		"a status nobody knows": {Status: strp("deleted")},
		"an empty status":       {Status: strp("")},
	}
	for name, in := range cases {
		_, err := PlanProjectUpdate(current(), in)
		var v *ValidationError
		if !errors.As(err, &v) || v.Message == "" {
			t.Errorf("%s: expected a ValidationError with a message, got %v", name, err)
		}
	}
}

func TestAProjectWithoutALeadAcceptsOneAndIgnoresAnEmptyLead(t *testing.T) {
	noLead := current()
	noLead.LeadID = ""
	lead := uuid.NewString()

	u, err := PlanProjectUpdate(noLead, ProjectChanges{LeadID: strp(lead)})
	if err != nil || u.LeadID == nil || *u.LeadID != lead {
		t.Fatalf("expected the lead to be planned, got %+v, %v", u, err)
	}
	u, err = PlanProjectUpdate(noLead, ProjectChanges{LeadID: strp("")})
	if err != nil || !u.IsEmpty() {
		t.Fatalf("an empty lead on a project with none changes nothing, got %+v, %v", u, err)
	}
}

func TestArchivedProjectsOnlyAcceptReactivation(t *testing.T) {
	archived := current()
	archived.Status = "archived"

	_, err := PlanProjectUpdate(archived, ProjectChanges{Name: strp("Renamed")})
	var rule *RuleError
	if !errors.As(err, &rule) || rule.Message == "" {
		t.Fatalf("expected a RuleError, got %v", err)
	}
	if _, err := PlanProjectUpdate(archived, ProjectChanges{Status: strp("archived")}); err != nil {
		t.Fatalf("archiving an archived project again changes nothing and is fine: %v", err)
	}
	u, err := PlanProjectUpdate(archived, ProjectChanges{Status: strp("active")})
	if err != nil || u.Status == nil || *u.Status != "active" {
		t.Fatalf("reactivating should be accepted, got %+v, %v", u, err)
	}
	u, err = PlanProjectUpdate(archived, ProjectChanges{Status: strp("active"), Name: strp("Back again")})
	if err != nil || u.Name == nil || u.Status == nil {
		t.Fatalf("reactivating together with other edits should be accepted, got %+v, %v", u, err)
	}
}
