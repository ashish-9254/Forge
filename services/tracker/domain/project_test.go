package domain

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestValidInputIsCleanedUp(t *testing.T) {
	lead := uuid.NewString()

	got, err := ValidateNewProject(NewProject{
		Key: "  chk ", Name: "  Chakra  ", Description: " Campus map ",
		GithubRepo: " IMG/chakra ", LeadID: strings.ToUpper(lead),
	})

	if err != nil {
		t.Fatal(err)
	}
	want := NewProject{Key: "CHK", Name: "Chakra", Description: "Campus map", GithubRepo: "IMG/chakra", LeadID: lead}
	if got != want {
		t.Fatalf("expected %+v, got %+v", want, got)
	}
}

func TestOptionalFieldsMayBeEmpty(t *testing.T) {
	got, err := ValidateNewProject(NewProject{Key: "NB", Name: "Notebook"})

	if err != nil || got.GithubRepo != "" || got.LeadID != "" {
		t.Fatalf("expected a plain project, got %+v, %v", got, err)
	}
}

func TestKeysAtTheEdgesOfTheRule(t *testing.T) {
	for _, key := range []string{"CH", "A1B2C3D4E5"} {
		if _, err := ValidateNewProject(NewProject{Key: key, Name: "X"}); err != nil {
			t.Errorf("key %q should be accepted: %v", key, err)
		}
	}
}

func TestInvalidInputIsRejectedWithAMessageForTheCaller(t *testing.T) {
	ok := NewProject{Key: "CHK", Name: "Chakra"}
	with := func(change func(*NewProject)) NewProject {
		p := ok
		change(&p)
		return p
	}
	cases := map[string]NewProject{
		"empty key":             with(func(p *NewProject) { p.Key = "" }),
		"key of one character":  with(func(p *NewProject) { p.Key = "C" }),
		"key of 11 characters":  with(func(p *NewProject) { p.Key = "ABCDEFGHIJK" }),
		"key starting a digit":  with(func(p *NewProject) { p.Key = "1CHK" }),
		"key with a dash":       with(func(p *NewProject) { p.Key = "CH-K" }),
		"key with a space":      with(func(p *NewProject) { p.Key = "CH K" }),
		"key with an accent":    with(func(p *NewProject) { p.Key = "ÇHK" }),
		"empty name":            with(func(p *NewProject) { p.Name = "   " }),
		"name too long":         with(func(p *NewProject) { p.Name = strings.Repeat("x", 101) }),
		"description too long":  with(func(p *NewProject) { p.Description = strings.Repeat("x", 5001) }),
		"repo without an owner": with(func(p *NewProject) { p.GithubRepo = "chakra" }),
		"repo with three parts": with(func(p *NewProject) { p.GithubRepo = "a/b/c" }),
		"repo with no name":     with(func(p *NewProject) { p.GithubRepo = "owner/" }),
		"repo with a space":     with(func(p *NewProject) { p.GithubRepo = "owner/re po" }),
		"lead that is no id":    with(func(p *NewProject) { p.LeadID = "riya" }),
	}
	for name, in := range cases {
		_, err := ValidateNewProject(in)
		var v *ValidationError
		if !errors.As(err, &v) || v.Message == "" {
			t.Errorf("%s: expected a ValidationError with a message, got %v", name, err)
		}
	}
}
