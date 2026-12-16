package domain

import (
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

const (
	maxMilestoneNameLength = 100
	maxLabelNameLength     = 50
	firstYear              = 2000
	lastYear               = 2100
)

var colorPattern = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// cleanName trims a milestone or label name and checks it. what names the thing in messages.
func cleanName(what, raw string, limit int) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", invalid("the %s name is required", what)
	}
	if utf8.RuneCountInString(name) > limit {
		return "", invalid("the %s name can be at most %d characters", what, limit)
	}
	if strings.ContainsFunc(name, unicode.IsControl) {
		return "", invalid("the %s name cannot contain line breaks or control characters", what)
	}
	return name, nil
}

func CleanMilestoneName(raw string) (string, error) {
	return cleanName("milestone", raw, maxMilestoneNameLength)
}

func CleanLabelName(raw string) (string, error) {
	return cleanName("label", raw, maxLabelNameLength)
}

// CleanColor accepts an empty color (none) or #rrggbb, and returns it in lower case.
func CleanColor(raw string) (string, error) {
	color := strings.TrimSpace(raw)
	if color == "" {
		return "", nil
	}
	if !colorPattern.MatchString(color) {
		return "", invalid("the color must look like #1a2b3c")
	}
	return strings.ToLower(color), nil
}

// ParseDate checks that a year, month and day make a real date, and returns it as midnight UTC.
func ParseDate(year, month, day int32) (time.Time, error) {
	if year < firstYear || year > lastYear {
		return time.Time{}, invalid("the year must be between %d and %d", firstYear, lastYear)
	}
	date := time.Date(int(year), time.Month(month), int(day), 0, 0, 0, 0, time.UTC)
	if int32(date.Year()) != year || int32(date.Month()) != month || int32(date.Day()) != day {
		return time.Time{}, invalid("that is not a real date")
	}
	return date, nil
}

// CleanID returns an id in its standard form, or "" when none was given. field names it in the message.
func CleanID(field, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		return "", invalid("%s must be an id", field)
	}
	return id.String(), nil
}
