package daemon

import (
	"testing"
	"time"
)

func TestNextAlignedFire2h(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 10, 27, 15, 20, 0, 0, loc)
	next := nextAlignedFire(now, 2*time.Hour, loc)
	want := time.Date(2026, 10, 27, 16, 0, 0, 0, loc)
	if !next.Equal(want) {
		t.Fatalf("got %s want %s", next, want)
	}
}

func TestParseChartsInterval(t *testing.T) {
	if d := parseChartsInterval("5m"); d != 5*time.Minute {
		t.Fatalf("got %s", d)
	}
	if d := parseRenderEvery("2h"); d != 2*time.Hour {
		t.Fatalf("got %s", d)
	}
}
