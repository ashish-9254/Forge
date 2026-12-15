// Package domain holds Tracker's business rules as plain functions, with no database
// and no gRPC, so they are fast to test.
package domain

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

const (
	maxNameLength        = 100
	maxDescriptionLength = 5000
	maxRepoLength        = 200
)

var (
	keyPattern  = regexp.MustCompile(`^[A-Z][A-Z0-9]{1,9}$`)
	repoPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
)

// ValidationError is a problem with what the caller sent. It is safe to show to them.
type ValidationError struct{ Message string }

func (e *ValidationError) Error() string { return e.Message }

func invalid(format string, args ...any) error {
	return &ValidationError{Message: fmt.Sprintf(format, args...)}
}

// RuleError means the request is fine, but the current state of things does not allow it
// (for example, editing an archived project). It is safe to show to the caller.
type RuleError struct{ Message string }

func (e *RuleError) Error() string { return e.Message }

func blocked(format string, args ...any) error {
	return &RuleError{Message: fmt.Sprintf(format, args...)}
}

// NewProject is what a caller supplies to create a project.
type NewProject struct {
	Key, Name, Description, GithubRepo, LeadID string
}

// ValidateNewProject checks the input and returns it cleaned up: the key in capitals,
// text trimmed, and the lead id in its standard form.
func ValidateNewProject(in NewProject) (NewProject, error) {
	out := NewProject{
		Key:         strings.ToUpper(strings.TrimSpace(in.Key)),
		Name:        strings.TrimSpace(in.Name),
		Description: strings.TrimSpace(in.Description),
		GithubRepo:  strings.TrimSpace(in.GithubRepo),
	}
	if !keyPattern.MatchString(out.Key) {
		return NewProject{}, invalid("the key must be 2 to 10 letters or digits, starting with a letter (for example CHK)")
	}
	if err := checkName(out.Name); err != nil {
		return NewProject{}, err
	}
	if err := checkDescription(out.Description); err != nil {
		return NewProject{}, err
	}
	if err := checkRepo(out.GithubRepo); err != nil {
		return NewProject{}, err
	}
	lead, err := cleanLead(in.LeadID)
	if err != nil {
		return NewProject{}, err
	}
	out.LeadID = lead
	return out, nil
}

func checkName(name string) error {
	if name == "" {
		return invalid("the name is required")
	}
	if utf8.RuneCountInString(name) > maxNameLength {
		return invalid("the name can be at most %d characters", maxNameLength)
	}
	return nil
}

func checkDescription(description string) error {
	if utf8.RuneCountInString(description) > maxDescriptionLength {
		return invalid("the description can be at most %d characters", maxDescriptionLength)
	}
	return nil
}

// checkRepo accepts an empty repository (none linked) or one that looks like owner/repo.
func checkRepo(repo string) error {
	if repo == "" {
		return nil
	}
	if len(repo) > maxRepoLength || !repoPattern.MatchString(repo) {
		return invalid("github_repo must look like owner/repo")
	}
	return nil
}

// cleanLead returns a lead id in its standard form, or "" for no lead.
func cleanLead(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		return "", invalid("lead_id must be a member id")
	}
	return id.String(), nil
}
