package domain

import "strings"

// ProjectState is a project as it is now, as far as the update rules care.
type ProjectState struct {
	Name, Description, GithubRepo, LeadID string
	Status                                string // active or archived
}

// ProjectChanges is what a caller asked for. A nil field means "leave it alone".
// An empty description or repository means "clear it".
type ProjectChanges struct {
	Name, Description, GithubRepo, LeadID, Status *string
}

// ProjectUpdate is what actually has to be written: only the fields whose value differs.
type ProjectUpdate struct {
	Name, Description, GithubRepo, LeadID, Status *string
}

func (u ProjectUpdate) IsEmpty() bool {
	return u.Name == nil && u.Description == nil && u.GithubRepo == nil && u.LeadID == nil && u.Status == nil
}

// PlanProjectUpdate checks a requested change against the project's current state and
// returns only what really changes. It returns a *ValidationError for a bad request and a
// *RuleError when the project's state does not allow the change.
func PlanProjectUpdate(current ProjectState, in ProjectChanges) (ProjectUpdate, error) {
	var u ProjectUpdate

	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if err := checkName(name); err != nil {
			return ProjectUpdate{}, err
		}
		if name != current.Name {
			u.Name = &name
		}
	}
	if in.Description != nil {
		description := strings.TrimSpace(*in.Description)
		if err := checkDescription(description); err != nil {
			return ProjectUpdate{}, err
		}
		if description != current.Description {
			u.Description = &description
		}
	}
	if in.GithubRepo != nil {
		repo := strings.TrimSpace(*in.GithubRepo)
		if err := checkRepo(repo); err != nil {
			return ProjectUpdate{}, err
		}
		if repo != current.GithubRepo {
			u.GithubRepo = &repo
		}
	}
	if in.LeadID != nil {
		lead, err := cleanLead(*in.LeadID)
		if err != nil {
			return ProjectUpdate{}, err
		}
		if lead == "" && current.LeadID != "" {
			return ProjectUpdate{}, invalid("a project's lead can be replaced but not cleared; name a new lead instead")
		}
		if lead != "" && lead != current.LeadID {
			u.LeadID = &lead
		}
	}
	if in.Status != nil {
		if *in.Status != "active" && *in.Status != "archived" {
			return ProjectUpdate{}, invalid("status must be active or archived")
		}
		if *in.Status != current.Status {
			status := *in.Status
			u.Status = &status
		}
	}

	reactivating := u.Status != nil && *u.Status == "active"
	if current.Status == "archived" && !u.IsEmpty() && !reactivating {
		return ProjectUpdate{}, blocked("the project is archived and read-only; reactivate it first")
	}
	return u, nil
}
