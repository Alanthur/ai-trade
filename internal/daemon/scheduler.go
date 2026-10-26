package daemon

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"
)

// Clock abstracts wall time for tests.
type Clock interface {
	Now() time.Time
}

// SystemClock uses the real wall clock.
type SystemClock struct{}

func (SystemClock) Now() time.Time { return time.Now() }

// ReviewFunc generates a review for the calendar day containing day (in loc).
type ReviewFunc func(ctx context.Context, day time.Time) error

// Scheduler fires a daily review at the configured local HH:MM for the previous calendar day.
type Scheduler struct {
	Loc      *time.Location
	ReviewAt string // "HH:MM"
	Clock    Clock
	Log      *slog.Logger
	OnReview ReviewFunc
}

// ParseHHMM parses "HH:MM" into hour and minute.
func ParseHHMM(s string) (hour, minute int, err error) {
	s = strings.TrimSpace(s)
	parts := strings.Split(s, ":")
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("invalid review_at %q (want HH:MM)", s)
	}
	h, err := strconv.Atoi(parts[0])
	if err != nil || h < 0 || h > 23 {
		return 0, 0, fmt.Errorf("invalid review_at hour in %q", s)
	}
	m, err := strconv.Atoi(parts[1])
	if err != nil || m < 0 || m > 59 {
		return 0, 0, fmt.Errorf("invalid review_at minute in %q", s)
	}
	return h, m, nil
}

// NextFire returns the next local wall time at ReviewAt on or after now.
func (s *Scheduler) NextFire(now time.Time) (time.Time, error) {
	h, m, err := ParseHHMM(s.ReviewAt)
	if err != nil {
		return time.Time{}, err
	}
	loc := s.Loc
	if loc == nil {
		loc = time.Local
	}
	now = now.In(loc)
	y, mo, d := now.Date()
	candidate := time.Date(y, mo, d, h, m, 0, 0, loc)
	if !candidate.After(now) {
		candidate = candidate.Add(24 * time.Hour)
	}
	return candidate, nil
}

// Yesterday returns the previous calendar day noon in loc (stable Date()).
func Yesterday(now time.Time, loc *time.Location) time.Time {
	if loc == nil {
		loc = time.Local
	}
	now = now.In(loc)
	y, mo, d := now.Date()
	today := time.Date(y, mo, d, 12, 0, 0, 0, loc)
	return today.AddDate(0, 0, -1)
}

// Run loops until ctx is done, sleeping until each ReviewAt fire.
func (s *Scheduler) Run(ctx context.Context) error {
	if s.OnReview == nil {
		return fmt.Errorf("scheduler: OnReview is nil")
	}
	clock := s.Clock
	if clock == nil {
		clock = SystemClock{}
	}
	log := s.Log
	if log == nil {
		log = slog.Default()
	}
	loc := s.Loc
	if loc == nil {
		loc = time.Local
	}

	for {
		now := clock.Now()
		next, err := s.NextFire(now)
		if err != nil {
			return err
		}
		wait := next.Sub(now)
		if wait < 0 {
			wait = 0
		}
		log.Info("review schedule armed",
			"next", next.Format(time.RFC3339),
			"wait", wait.Round(time.Second).String(),
			"review_at", s.ReviewAt)

		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}

		day := Yesterday(clock.Now(), loc)
		log.Info("running scheduled review", "day", day.Format("2006-01-02"))
		if err := s.OnReview(ctx, day); err != nil {
			log.Error("scheduled review failed", "err", err, "day", day.Format("2006-01-02"))
			// Continue arming the next day rather than dying the daemon.
		}
	}
}

// FireOnce runs a single review for yesterday relative to clock.Now() (smoke / -review-now).
func (s *Scheduler) FireOnce(ctx context.Context) error {
	if s.OnReview == nil {
		return fmt.Errorf("scheduler: OnReview is nil")
	}
	clock := s.Clock
	if clock == nil {
		clock = SystemClock{}
	}
	loc := s.Loc
	if loc == nil {
		loc = time.Local
	}
	day := Yesterday(clock.Now(), loc)
	return s.OnReview(ctx, day)
}
