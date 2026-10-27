package daemon

import (
	"testing"
	"time"

	"ai-trade/internal/exchange"
)

func TestNextChartFire2h(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	cases := []struct {
		now  time.Time
		want time.Time
	}{
		{
			now:  time.Date(2026, 10, 27, 16, 20, 0, 0, loc),
			want: time.Date(2026, 10, 27, 17, 1, 0, 0, loc),
		},
		{
			now:  time.Date(2026, 10, 27, 17, 0, 30, 0, loc),
			want: time.Date(2026, 10, 27, 17, 1, 0, 0, loc),
		},
		{
			now:  time.Date(2026, 10, 27, 17, 1, 0, 0, loc),
			want: time.Date(2026, 10, 27, 19, 1, 0, 0, loc), // already at fire → next
		},
		{
			now:  time.Date(2026, 10, 27, 14, 30, 0, 0, loc),
			want: time.Date(2026, 10, 27, 15, 1, 0, 0, loc),
		},
	}
	for _, tc := range cases {
		got := nextChartFire(tc.now, 2*time.Hour, loc)
		if !got.Equal(tc.want) {
			t.Fatalf("now=%s got %s want %s", tc.now, got, tc.want)
		}
	}
}

func TestLastCompletedWindow2h(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	cases := []struct {
		now       time.Time
		wantStart time.Time
		wantEnd   time.Time
	}{
		{
			// 17:01 → 15:00–17:00
			now:       time.Date(2026, 10, 27, 17, 1, 0, 0, loc),
			wantStart: time.Date(2026, 10, 27, 15, 0, 0, 0, loc),
			wantEnd:   time.Date(2026, 10, 27, 17, 0, 0, 0, loc),
		},
		{
			// 15:01 → 13:00–15:00
			now:       time.Date(2026, 10, 27, 15, 1, 0, 0, loc),
			wantStart: time.Date(2026, 10, 27, 13, 0, 0, 0, loc),
			wantEnd:   time.Date(2026, 10, 27, 15, 0, 0, 0, loc),
		},
		{
			// 13:01 → 11:00–13:00
			now:       time.Date(2026, 10, 27, 13, 1, 0, 0, loc),
			wantStart: time.Date(2026, 10, 27, 11, 0, 0, 0, loc),
			wantEnd:   time.Date(2026, 10, 27, 13, 0, 0, 0, loc),
		},
		{
			// Mid-window: last completed is previous
			now:       time.Date(2026, 10, 27, 16, 20, 0, 0, loc),
			wantStart: time.Date(2026, 10, 27, 13, 0, 0, 0, loc),
			wantEnd:   time.Date(2026, 10, 27, 15, 0, 0, 0, loc),
		},
	}
	for _, tc := range cases {
		s, e := lastCompletedWindow(tc.now, 2*time.Hour, loc)
		if !s.Equal(tc.wantStart) || !e.Equal(tc.wantEnd) {
			t.Fatalf("now=%s got %s–%s want %s–%s", tc.now, s, e, tc.wantStart, tc.wantEnd)
		}
	}
}

func TestExpectedBarsInWindow(t *testing.T) {
	if n := expectedBarsInWindow(2*time.Hour, 5*time.Minute); n != 24 {
		t.Fatalf("got %d want 24", n)
	}
}

func TestFilterBarsInWindow(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	start := time.Date(2026, 10, 27, 15, 0, 0, 0, loc)
	end := time.Date(2026, 10, 27, 17, 0, 0, 0, loc)
	bars := []exchange.Kline{
		{OpenTime: start.Add(-5 * time.Minute)}, // outside
		{OpenTime: start},
		{OpenTime: start.Add(5 * time.Minute)},
		{OpenTime: end.Add(-5 * time.Minute)},
		{OpenTime: end}, // excluded (half-open)
	}
	got := filterBarsInWindow(bars, start, end)
	if len(got) != 3 {
		t.Fatalf("got %d want 3", len(got))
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

func TestParseChartWindow(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	s, e, err := parseChartWindow("20261027-1500", 2*time.Hour, loc)
	if err != nil {
		t.Fatal(err)
	}
	wantS := time.Date(2026, 10, 27, 15, 0, 0, 0, loc)
	wantE := time.Date(2026, 10, 27, 17, 0, 0, 0, loc)
	if !s.Equal(wantS) || !e.Equal(wantE) {
		t.Fatalf("got %s–%s", s, e)
	}
}
