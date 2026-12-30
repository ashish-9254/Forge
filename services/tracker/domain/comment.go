package domain

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxCommentLength = 10000
	maxMentions      = 20
)

// CleanCommentBody trims a comment and checks it. Markdown and line breaks are allowed.
func CleanCommentBody(raw string) (string, error) {
	body := strings.TrimSpace(raw)
	if body == "" {
		return "", invalid("the comment cannot be empty")
	}
	if utf8.RuneCountInString(body) > maxCommentLength {
		return "", invalid("a comment can be at most %d characters", maxCommentLength)
	}
	control := func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' }
	if strings.ContainsFunc(body, control) {
		return "", invalid("the comment cannot contain control characters")
	}
	return body, nil
}

// CleanMentionIDs checks the ids chosen in the editor, writes them in their standard form and
// drops empty ones and repeats.
func CleanMentionIDs(raw []string) ([]string, error) {
	seen := map[string]bool{}
	var ids []string
	for _, r := range raw {
		id, err := CleanID("mentioned_member_ids", r)
		if err != nil {
			return nil, err
		}
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if len(ids) > maxMentions {
		return nil, invalid("a comment can mention at most %d people", maxMentions)
	}
	return ids, nil
}

// CheckMentions makes sure everyone mentioned is a member of the project, and that an internal
// comment mentions only Mentors. roles holds each person's roles on the project (a missing
// entry means not a member).
func CheckMentions(visibility string, ids []string, roles map[string][]string) error {
	for _, id := range ids {
		held := roles[id]
		switch {
		case len(held) == 0:
			return invalid("only members of this project can be mentioned")
		case visibility == "internal" && !slices.Contains(held, "mentor"):
			return invalid("an internal comment can only mention mentors of this project")
		}
	}
	return nil
}

// CheckAddComment: anyone who can see the task writes public comments; internal ones are for
// Mentors on the project and Admins.
func CheckAddComment(visibility string, a Actor) error {
	if visibility == "internal" && !a.manages() && !a.IsTriage {
		return denied("only mentors and admins can write internal comments")
	}
	return nil
}

// CheckEditComment: only the author edits, and not once the comment is deleted.
func CheckEditComment(authorID, callerID string, deleted bool) error {
	switch {
	case authorID != callerID:
		return denied("only the author can edit a comment")
	case deleted:
		return blocked("a deleted comment cannot be edited")
	}
	return nil
}

// CheckDeleteComment: the author, or an Admin.
func CheckDeleteComment(authorID, callerID string, a Actor) error {
	if authorID == callerID || a.IsAdmin {
		return nil
	}
	return denied("only the author or an admin can delete a comment")
}
