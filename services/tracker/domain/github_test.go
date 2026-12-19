package domain

import "testing"

const samplePullRequest = `{
  "action": "opened",
  "number": 7,
  "pull_request": {
    "number": 7,
    "html_url": "https://github.com/IMG/chakra/pull/7",
    "title": " CHK-142: Draw the map ",
    "state": "open",
    "draft": true,
    "merged": false,
    "head": {"ref": "chk-142-draw-map", "sha": "abc123"}
  },
  "repository": {"full_name": "IMG/chakra"}
}`

func TestAPullRequestPayloadIsRead(t *testing.T) {
	got, err := ParsePullRequestEvent([]byte(samplePullRequest))
	want := PullRequestEvent{
		Action: "opened", Repo: "IMG/chakra", Number: 7, URL: "https://github.com/IMG/chakra/pull/7",
		Title: "CHK-142: Draw the map", Branch: "chk-142-draw-map", HeadSHA: "abc123", Draft: true,
	}
	if err != nil || got != want {
		t.Fatalf("expected %+v, got %+v, %v", want, got, err)
	}

	merged, err := ParsePullRequestEvent([]byte(`{"action":"closed","pull_request":{"number":7,"html_url":"u","state":"closed","merged":true,"head":{"sha":"s"}},"repository":{"full_name":"IMG/chakra"}}`))
	if err != nil || !merged.Closed || !merged.Merged {
		t.Fatalf("a merged pull request is closed and merged, got %+v, %v", merged, err)
	}
	topLevel, err := ParsePullRequestEvent([]byte(`{"number":9,"pull_request":{"html_url":"u","state":"open","head":{"sha":"s"}},"repository":{"full_name":"IMG/chakra"}}`))
	if err != nil || topLevel.Number != 9 {
		t.Fatalf("the top-level number is the fallback, got %+v, %v", topLevel, err)
	}
}

func TestAPullRequestPayloadThatCannotBeUsedIsRefused(t *testing.T) {
	bad := map[string]string{
		"not json":      `nope`,
		"no repository": `{"pull_request":{"number":1,"html_url":"u","head":{"sha":"s"}}}`,
		"no number":     `{"pull_request":{"html_url":"u","head":{"sha":"s"}},"repository":{"full_name":"a/b"}}`,
		"no commit":     `{"pull_request":{"number":1,"html_url":"u"},"repository":{"full_name":"a/b"}}`,
		"no url":        `{"pull_request":{"number":1,"head":{"sha":"s"}},"repository":{"full_name":"a/b"}}`,
	}
	for name, payload := range bad {
		if _, err := ParsePullRequestEvent([]byte(payload)); handoffOutcome(err) != "invalid" {
			t.Errorf("%s: expected a validation error, got %v", name, err)
		}
	}
}

func TestNextPullRequestState(t *testing.T) {
	cases := []struct {
		name     string
		event    PullRequestEvent
		previous string
		want     string
	}{
		{"opened as a draft", PullRequestEvent{Action: "opened", Draft: true}, "", "draft"},
		{"opened for review", PullRequestEvent{Action: "opened"}, "", "open"},
		{"marked ready", PullRequestEvent{Action: "ready_for_review"}, "draft", "ready"},
		{"a push to a ready one", PullRequestEvent{Action: "synchronize"}, "ready", "ready"},
		{"a push to an open one", PullRequestEvent{Action: "synchronize"}, "open", "open"},
		{"an edit of a ready one", PullRequestEvent{Action: "edited"}, "ready", "ready"},
		{"back to draft", PullRequestEvent{Action: "converted_to_draft", Draft: true}, "ready", "draft"},
		{"merged", PullRequestEvent{Action: "closed", Closed: true, Merged: true}, "ready", "merged"},
		{"closed without merging", PullRequestEvent{Action: "closed", Closed: true}, "open", "closed"},
		{"a draft that is closed", PullRequestEvent{Action: "closed", Closed: true, Draft: true}, "draft", "closed"},
		{"reopened", PullRequestEvent{Action: "reopened"}, "closed", "open"},
	}
	for _, c := range cases {
		if got := NextPullRequestState(c.event, c.previous); got != c.want {
			t.Errorf("%s: expected %s, got %s", c.name, c.want, got)
		}
	}
}

func TestTaskNumberIn(t *testing.T) {
	cases := []struct {
		name  string
		key   string
		texts []string
		want  int
		found bool
	}{
		{"in the title", "CHK", []string{"CHK-142: Draw the map", "main"}, 142, true},
		{"in the branch", "CHK", []string{"Draw the map", "chk-142-fix-tiles"}, 142, true},
		{"after a slash", "CHK", []string{"x", "feature/CHK-7-tiles"}, 7, true},
		{"the title comes first", "CHK", []string{"CHK-1 and more", "chk-2-b"}, 1, true},
		{"a long number is read whole", "CHK", []string{"CHK-1420"}, 1420, true},
		{"the second reference counts", "CHK", []string{"CHK-0 then CHK-5"}, 5, true},
		{"another project's key", "CHK", []string{"NB-7: Other"}, 0, false},
		{"a longer key ending the same", "CHK", []string{"XCHK-1"}, 0, false},
		{"letters after the number", "CHK", []string{"CHK-12a"}, 0, false},
		{"no key at all", "CHK", []string{"Fix typo", "fix-typo"}, 0, false},
		{"an empty project key", "", []string{"CHK-1"}, 0, false},
	}
	for _, c := range cases {
		got, found := TaskNumberIn(c.key, c.texts...)
		if got != c.want || found != c.found {
			t.Errorf("%s: expected %d, %v, got %d, %v", c.name, c.want, c.found, got, found)
		}
	}
}

func TestPullRequestMilestone(t *testing.T) {
	closed := PullRequestEvent{Action: "closed", Closed: true}
	merged := PullRequestEvent{Action: "closed", Closed: true, Merged: true}
	cases := []struct {
		name                              string
		event                             PullRequestEvent
		newlyLinked, stateChanged, pushed bool
		want                              string
	}{
		{"a new link", PullRequestEvent{Action: "opened"}, true, false, false, "pr_linked"},
		{"merged", merged, false, true, false, "pr_merged"},
		{"closed", closed, false, true, false, "pr_closed"},
		{"closed twice", closed, false, false, false, ""},
		{"marked ready", PullRequestEvent{Action: "ready_for_review"}, false, true, false, "pr_ready"},
		{"a new push", PullRequestEvent{Action: "synchronize"}, false, false, true, "pr_pushed"},
		{"an edit", PullRequestEvent{Action: "edited"}, false, false, false, ""},
	}
	for _, c := range cases {
		if got := PullRequestMilestone(c.event, c.newlyLinked, c.stateChanged, c.pushed); got != c.want {
			t.Errorf("%s: expected %q, got %q", c.name, c.want, got)
		}
	}
}
