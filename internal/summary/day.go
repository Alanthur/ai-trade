package summary

import (
	"fmt"
	"strings"
	"time"
)

// DayCutLocal means the calendar day is cut in the machine's local timezone.
const DayCutLocal = "local"

// ResolveLocation maps config timezone.day_cut to a *time.Location.
// "local" (default) → time.Local; otherwise treated as an IANA name (e.g. "UTC", "Asia/Shanghai").
func ResolveLocation(dayCut string) (*time.Location, error) {
	dayCut = strings.TrimSpace(strings.ToLower(dayCut))
	if dayCut == "" || dayCut == DayCutLocal {
		return time.Local, nil
	}
	loc, err := time.LoadLocation(dayCut)
	if err != nil {
		return nil, fmt.Errorf("timezone.day_cut %q: %w", dayCut, err)
	}
	return loc, nil
}

// DayWindow returns [start, end) for the local calendar day containing t in loc.
func DayWindow(t time.Time, loc *time.Location) (start, end time.Time) {
	if loc == nil {
		loc = time.Local
	}
	y, m, d := t.In(loc).Date()
	start = time.Date(y, m, d, 0, 0, 0, 0, loc)
	end = start.Add(24 * time.Hour)
	return start, end
}

// ParseDate parses YYYY-MM-DD in loc (noon local to avoid DST edge issues when taking Date()).
func ParseDate(s string, loc *time.Location) (time.Time, error) {
	if loc == nil {
		loc = time.Local
	}
	s = strings.TrimSpace(s)
	t, err := time.ParseInLocation("2006-01-02", s, loc)
	if err != nil {
		return time.Time{}, fmt.Errorf("parse date %q (want YYYY-MM-DD): %w", s, err)
	}
	return t, nil
}

// FormatDate formats t as YYYY-MM-DD in loc.
func FormatDate(t time.Time, loc *time.Location) string {
	if loc == nil {
		loc = time.Local
	}
	return t.In(loc).Format("2006-01-02")
}
