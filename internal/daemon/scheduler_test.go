package daemon

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

type fixedClock struct{ t time.Time }

func (c *fixedClock) Now() time.Time { return c.t }

func TestParseHHMM(t *testing.T) {
	h, m, err := ParseHHMM("01:00")
	if err != nil || h != 1 || m != 0 {
		t.Fatalf("got %d:%d err=%v", h, m, err)
	}
	if _, _, err := ParseHHMM("25:00"); err == nil {
		t.Fatal("want error")
	}
}

func TestNextFire(t *testing.T) {
	loc := time.FixedZone("UTC+8", 8*3600)
	s := &Scheduler{Loc: loc, ReviewAt: "01:00"}
	now := time.Date(2026, 10, 26, 0, 30, 0, 0, loc)
	next, err := s.NextFire(now)
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 10, 26, 1, 0, 0, 0, loc)
	if !next.Equal(want) {
		t.Fatalf("got %v want %v", next, want)
	}

	after := time.Date(2026, 10, 26, 1, 0, 0, 0, loc)
	next2, err := s.NextFire(after)
	if err != nil {
		t.Fatal(err)
	}
	want2 := time.Date(2026, 10, 27, 1, 0, 0, 0, loc)
	if !next2.Equal(want2) {
		t.Fatalf("got %v want %v", next2, want2)
	}
}

func TestYesterday(t *testing.T) {
	loc := time.FixedZone("UTC+8", 8*3600)
	now := time.Date(2026, 10, 26, 1, 0, 0, 0, loc)
	y := Yesterday(now, loc)
	if y.Format("2006-01-02") != "2026-10-25" {
		t.Fatalf("got %s", y.Format("2006-01-02"))
	}
}

func TestSchedulerFireOnce(t *testing.T) {
	loc := time.FixedZone("UTC+8", 8*3600)
	clock := &fixedClock{t: time.Date(2026, 10, 26, 1, 0, 0, 0, loc)}
	var called atomic.Bool
	var gotDay string
	s := &Scheduler{
		Loc:      loc,
		ReviewAt: "01:00",
		Clock:    clock,
		OnReview: func(_ context.Context, day time.Time) error {
			called.Store(true)
			gotDay = day.In(loc).Format("2006-01-02")
			return nil
		},
	}
	if err := s.FireOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !called.Load() || gotDay != "2026-10-25" {
		t.Fatalf("called=%v day=%s", called.Load(), gotDay)
	}
}

func TestSchedulerRunTriggersSoon(t *testing.T) {
	loc := time.FixedZone("UTC+8", 8*3600)
	// Start 50ms before 01:00 so the timer fires quickly without waiting until real 1am.
	base := time.Date(2026, 10, 26, 0, 59, 59, 950_000_000, loc)
	clock := &fixedClock{t: base}
	var fires atomic.Int32
	s := &Scheduler{
		Loc:      loc,
		ReviewAt: "01:00",
		Clock:    clock,
		OnReview: func(_ context.Context, day time.Time) error {
			fires.Add(1)
			if day.In(loc).Format("2006-01-02") != "2026-10-25" {
				t.Errorf("unexpected day %s", day.Format("2006-01-02"))
			}
			return nil
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()

	// Advance wall clock past the fire so Yesterday uses 01:00+.
	time.Sleep(80 * time.Millisecond)
	clock.t = time.Date(2026, 10, 26, 1, 0, 0, 100_000_000, loc)

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		cancel()
		<-done
	}
	if fires.Load() < 1 {
		t.Fatalf("expected at least one scheduled fire, got %d", fires.Load())
	}
}
