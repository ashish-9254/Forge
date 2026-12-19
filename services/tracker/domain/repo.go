package domain

import "strings"

// SameRepo compares two GitHub repository names the way GitHub does: ignoring letter case and
// surrounding spaces. An empty name never matches anything.
func SameRepo(a, b string) bool {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	return a != "" && strings.EqualFold(a, b)
}
