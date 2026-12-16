package server

import (
	"time"

	"tracker/domain"
	commonpb "tracker/gen/go/common"
)

const dateLayout = "2006-01-02"

// dateToProto turns a stored date (YYYY-MM-DD) into the contract's Date. No date gives nil.
func dateToProto(text string) *commonpb.Date {
	if text == "" {
		return nil
	}
	t, err := time.Parse(dateLayout, text)
	if err != nil {
		return nil
	}
	return &commonpb.Date{Year: int32(t.Year()), Month: int32(t.Month()), Day: int32(t.Day())}
}

// dateFromProto reads a date a caller sent. present is false when they sent none. A Date with
// every field zero is present but empty: it means "no date", which is how a date is cleared.
func dateFromProto(d *commonpb.Date) (text string, present bool, err error) {
	if d == nil {
		return "", false, nil
	}
	if d.GetYear() == 0 && d.GetMonth() == 0 && d.GetDay() == 0 {
		return "", true, nil
	}
	t, err := domain.ParseDate(d.GetYear(), d.GetMonth(), d.GetDay())
	if err != nil {
		return "", true, invalidArgument(err)
	}
	return t.Format(dateLayout), true, nil
}
