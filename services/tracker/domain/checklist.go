package domain

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxSubtaskLength = 200
	MaxSubtasks      = 50
)

// CleanSubtaskText trims and checks the text of one checklist item.
func CleanSubtaskText(raw string) (string, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return "", invalid("the checklist item text is required")
	}
	if utf8.RuneCountInString(text) > maxSubtaskLength {
		return "", invalid("a checklist item can be at most %d characters", maxSubtaskLength)
	}
	if strings.ContainsFunc(text, unicode.IsControl) {
		return "", invalid("a checklist item must be a single line")
	}
	return text, nil
}

// MoveItem returns ids with id moved to the 1-based position pos. A position past the end means last.
func MoveItem(ids []string, id string, pos int) []string {
	i := slices.Index(ids, id)
	if i < 0 {
		return ids
	}
	out := slices.Delete(slices.Clone(ids), i, i+1)
	at := min(max(pos-1, 0), len(out))
	return slices.Insert(out, at, id)
}

// WouldCycle reports whether making blocker block waiting would create a loop of tasks waiting
// for each other: some chain of existing edges already leads from waiting back to blocker.
// Each edge is a (blocker, blocked) pair.
func WouldCycle(edges [][2]string, blocker, waiting string) bool {
	if blocker == waiting {
		return true
	}
	next := map[string][]string{}
	for _, e := range edges {
		next[e[0]] = append(next[e[0]], e[1])
	}
	seen := map[string]bool{waiting: true}
	queue := []string{waiting}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, n := range next[cur] {
			if n == blocker {
				return true
			}
			if !seen[n] {
				seen[n] = true
				queue = append(queue, n)
			}
		}
	}
	return false
}
