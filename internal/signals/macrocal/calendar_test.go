package macrocal

import (
	"testing"
	"time"
)

func TestGenerateNFPFirstFriday(t *testing.T) {
	loc := time.FixedZone("EST", -5*3600)
	evs := generateNFP(loc, 2026)
	if len(evs) != 12 {
		t.Fatalf("want 12 NFP events, got %d", len(evs))
	}
	// Nov 2026: first Friday is Nov 6.
	found := false
	for _, e := range evs {
		if e.AtET.Month() == time.November && e.AtET.Year() == 2026 {
			found = true
			if e.AtET.Day() != 6 || e.AtET.Weekday() != time.Friday {
				t.Fatalf("Nov 2026 NFP want Fri 6, got %v", e.AtET)
			}
			if e.AtET.Hour() != 8 || e.AtET.Minute() != 30 {
				t.Fatalf("NFP want 08:30, got %02d:%02d", e.AtET.Hour(), e.AtET.Minute())
			}
		}
	}
	if !found {
		t.Fatal("missing Nov 2026 NFP")
	}
}

func TestActiveAtPostWindow(t *testing.T) {
	loc := time.FixedZone("EST", -5*3600)
	rel := time.Date(2026, 11, 13, 8, 30, 0, 0, loc)
	evs := []Event{{
		ID: "cpi-test", Kind: KindCPI, Title: "CPI test", AtET: rel, AtETRaw: "2026-11-13T08:30",
	}}
	now := rel.Add(5 * time.Minute)
	win, ok := ActiveAt(evs, now, 15*time.Minute, 30*time.Second)
	if !ok {
		t.Fatal("expected active window")
	}
	if win.Event.ID != "cpi-test" {
		t.Fatalf("id=%s", win.Event.ID)
	}
	late := rel.Add(20 * time.Minute)
	if _, ok := ActiveAt(evs, late, 15*time.Minute, 0); ok {
		t.Fatal("should be outside window")
	}
}

func TestLoadDefaultNonEmpty(t *testing.T) {
	loc := time.FixedZone("EST", -5*3600)
	evs := LoadDefault(loc)
	if len(evs) < 20 {
		t.Fatalf("expected rich calendar, got %d", len(evs))
	}
}
