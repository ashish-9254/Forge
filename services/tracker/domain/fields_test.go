package domain

import (
	"errors"
	"strings"
	"testing"
)

func isValidation(err error) bool {
	var v *ValidationError
	return errors.As(err, &v) && v.Message != ""
}

func TestNamesAreTrimmedAndChecked(t *testing.T) {
	got, err := CleanMilestoneName("  Beta release ")
	if err != nil || got != "Beta release" {
		t.Fatalf("expected a trimmed name, got %q, %v", got, err)
	}
	if _, err := CleanLabelName(strings.Repeat("x", 50)); err != nil {
		t.Fatalf("50 characters is allowed for a label: %v", err)
	}
	for name, check := range map[string]func() error{
		"an empty milestone name":    func() error { _, err := CleanMilestoneName("  "); return err },
		"a milestone name too long":  func() error { _, err := CleanMilestoneName(strings.Repeat("x", 101)); return err },
		"a milestone with a newline": func() error { _, err := CleanMilestoneName("Beta\nrelease"); return err },
		"an empty label name":        func() error { _, err := CleanLabelName(""); return err },
		"a label name too long":      func() error { _, err := CleanLabelName(strings.Repeat("x", 51)); return err },
		"a label with a tab":         func() error { _, err := CleanLabelName("a\tb"); return err },
	} {
		if err := check(); !isValidation(err) {
			t.Errorf("%s: expected a ValidationError with a message, got %v", name, err)
		}
	}
}

func TestColors(t *testing.T) {
	for raw, want := range map[string]string{"": "", "  ": "", "#AABBCC": "#aabbcc", " #1a2b3c ": "#1a2b3c"} {
		if got, err := CleanColor(raw); err != nil || got != want {
			t.Errorf("%q: expected %q, got %q, %v", raw, want, got, err)
		}
	}
	for _, raw := range []string{"red", "#abc", "#gggggg", "aabbcc", "#aabbccdd"} {
		if _, err := CleanColor(raw); !isValidation(err) {
			t.Errorf("%q: expected a ValidationError, got %v", raw, err)
		}
	}
}

func TestDates(t *testing.T) {
	got, err := ParseDate(2026, 12, 31)
	if err != nil || got.Year() != 2026 || int(got.Month()) != 12 || got.Day() != 31 {
		t.Fatalf("expected 2026-12-31, got %v, %v", got, err)
	}
	if _, err := ParseDate(2028, 2, 29); err != nil {
		t.Fatalf("2028 is a leap year: %v", err)
	}
	for name, args := range map[string][3]int32{
		"30 February":      {2027, 2, 30},
		"29 February 2027": {2027, 2, 29},
		"month 13":         {2027, 13, 1},
		"day 0":            {2027, 1, 0},
		"month 0":          {2027, 0, 5},
		"a year too early": {1999, 1, 1},
		"a year too late":  {2101, 1, 1},
	} {
		if _, err := ParseDate(args[0], args[1], args[2]); !isValidation(err) {
			t.Errorf("%s: expected a ValidationError, got %v", name, err)
		}
	}
}

func TestIdsAreCleaned(t *testing.T) {
	if got, err := CleanID("x", "  "); err != nil || got != "" {
		t.Fatalf("an empty id means none, got %q, %v", got, err)
	}
	got, err := CleanID("x", "ABCDEF12-3456-4789-8ABC-DEF123456789")
	if err != nil || got != "abcdef12-3456-4789-8abc-def123456789" {
		t.Fatalf("expected the standard form, got %q, %v", got, err)
	}
	if _, err := CleanID("reviewer_id", "riya"); !isValidation(err) || !strings.Contains(err.Error(), "reviewer_id") {
		t.Fatalf("expected a message naming the field, got %v", err)
	}
}
