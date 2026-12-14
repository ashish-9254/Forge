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
		LeadID:      strings.TrimSpace(in.LeadID),
	}
	if !keyPattern.MatchString(out.Key) {
		return NewProject{}, invalid("the key must be 2 to 10 letters or digits, starting with a letter (for example CHK)")
	}
	if out.Name == "" {
		return NewProject{}, invalid("the name is required")
	}
	if utf8.RuneCountInString(out.Name) > maxNameLength {
		return NewProject{}, invalid("the name can be at most %d characters", maxNameLength)
	}
	if utf8.RuneCountInString(out.Description) > maxDescriptionLength {
		return NewProject{}, invalid("the description can be at most %d characters", maxDescriptionLength)
	}
	if out.GithubRepo != "" {
		if len(out.GithubRepo) > maxRepoLength || !repoPattern.MatchString(out.GithubRepo) {
			return NewProject{}, invalid("github_repo must look like owner/repo")
		}
	}
	if out.LeadID != "" {
		id, err := uuid.Parse(out.LeadID)
		if err != nil {
			return NewProject{}, invalid("lead_id must be a member id")
		}
		out.LeadID = id.String()
	}
	return out, nil
}
