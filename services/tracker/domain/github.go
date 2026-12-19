package domain

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

// PullRequestEvent is what Tracker reads from a GitHub pull_request webhook.
type PullRequestEvent struct {
	Action  string // opened, synchronize, ready_for_review, closed, ...
	Repo    string // owner/name
	Number  int
	URL     string
	Title   string
	Branch  string // the head branch
	HeadSHA string // the latest commit
	Draft   bool
	Closed  bool // closed, merged or not
	Merged  bool
}

// ParsePullRequestEvent reads a pull_request webhook body. It returns a *ValidationError when
// the body is not one Tracker can use.
func ParsePullRequestEvent(payload []byte) (PullRequestEvent, error) {
	var raw struct {
		Action      string `json:"action"`
		Number      int    `json:"number"`
		PullRequest struct {
			Number  int    `json:"number"`
			HTMLURL string `json:"html_url"`
			Title   string `json:"title"`
			State   string `json:"state"`
			Draft   bool   `json:"draft"`
			Merged  bool   `json:"merged"`
			Head    struct {
				Ref string `json:"ref"`
				SHA string `json:"sha"`
			} `json:"head"`
		} `json:"pull_request"`
		Repository struct {
			FullName string `json:"full_name"`
		} `json:"repository"`
	}
	if err := json.Unmarshal(payload, &raw); err != nil {
		return PullRequestEvent{}, invalid("the pull_request payload is not valid JSON")
	}
	pr := raw.PullRequest
	number := pr.Number
	if number == 0 {
		number = raw.Number
	}
	e := PullRequestEvent{
		Action: raw.Action, Repo: strings.TrimSpace(raw.Repository.FullName), Number: number,
		URL: strings.TrimSpace(pr.HTMLURL), Title: strings.TrimSpace(pr.Title), Branch: strings.TrimSpace(pr.Head.Ref),
		HeadSHA: strings.TrimSpace(pr.Head.SHA), Draft: pr.Draft, Closed: pr.State == "closed" || pr.Merged, Merged: pr.Merged,
	}
	switch {
	case e.Repo == "":
		return PullRequestEvent{}, invalid("the pull_request payload has no repository")
	case e.Number < 1:
		return PullRequestEvent{}, invalid("the pull_request payload has no pull request number")
	case e.URL == "" || e.HeadSHA == "":
		return PullRequestEvent{}, invalid("the pull_request payload has no url or head commit")
	}
	return e, nil
}

// NextPullRequestState turns an event into one of draft, open, ready, merged or closed. ready
// means the pull request was marked ready for review; it stays ready until it closes or goes
// back to draft. previous is the state Tracker holds now ("" for a pull request not seen yet).
func NextPullRequestState(e PullRequestEvent, previous string) string {
	switch {
	case e.Merged:
		return "merged"
	case e.Closed:
		return "closed"
	case e.Draft:
		return "draft"
	case e.Action == "ready_for_review" || previous == "ready":
		return "ready"
	}
	return "open"
}

// TaskNumberIn finds the first reference to a task of the given project, such as CHK-142 or
// chk-142-fix-tiles, in the texts (a title, then a branch), ignoring case.
func TaskNumberIn(projectKey string, texts ...string) (int, bool) {
	projectKey = strings.TrimSpace(projectKey)
	if projectKey == "" {
		return 0, false
	}
	pattern := regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(projectKey) + `-([0-9]{1,9})\b`)
	for _, text := range texts {
		for _, m := range pattern.FindAllStringSubmatch(text, -1) {
			if n, err := strconv.Atoi(m[1]); err == nil && n >= 1 {
				return n, true
			}
		}
	}
	return 0, false
}

// PullRequestMilestone names the timeline entry a pull request event deserves, or "" when the
// event changes nothing worth showing.
func PullRequestMilestone(e PullRequestEvent, newlyLinked, stateChanged, headChanged bool) string {
	switch {
	case newlyLinked:
		return "pr_linked"
	case e.Action == "closed" && stateChanged && e.Merged:
		return "pr_merged"
	case e.Action == "closed" && stateChanged:
		return "pr_closed"
	case e.Action == "ready_for_review" && stateChanged:
		return "pr_ready"
	case headChanged:
		return "pr_pushed"
	}
	return ""
}
