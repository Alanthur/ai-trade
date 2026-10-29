package exchange

import "time"

// Clock provides the current wall (or simulation) time.
type Clock interface {
	Now() time.Time
}

// SessionCalendar answers whether trading is allowed at a given time.
// Crypto perps: always open. US equity (Phase 2+): RTH / extended hours.
type SessionCalendar interface {
	// IsOpen reports whether the venue session allows new orders at t.
	IsOpen(t time.Time, asset AssetClass) bool
	// SessionLabel returns a short label such as "continuous", "rth", "pre", "post", "closed".
	SessionLabel(t time.Time, asset AssetClass) string
}

// SystemClock is a real-time Clock.
type SystemClock struct{}

func (SystemClock) Now() time.Time { return time.Now() }

// FixedClock is a mutable clock for tests / deterministic paper sims.
type FixedClock struct {
	T time.Time
}

// Now implements Clock.
func (c *FixedClock) Now() time.Time {
	if c == nil || c.T.IsZero() {
		return time.Now()
	}
	return c.T
}

// Advance moves the clock forward by d.
func (c *FixedClock) Advance(d time.Duration) {
	if c == nil {
		return
	}
	if c.T.IsZero() {
		c.T = time.Now()
	}
	c.T = c.T.Add(d)
}

// CryptoAlwaysOpen is a SessionCalendar for 7×24 crypto perps.
type CryptoAlwaysOpen struct{}

func (CryptoAlwaysOpen) IsOpen(_ time.Time, asset AssetClass) bool {
	return asset == AssetClassCryptoPerp
}

func (CryptoAlwaysOpen) SessionLabel(_ time.Time, asset AssetClass) string {
	if asset == AssetClassCryptoPerp {
		return "continuous"
	}
	// US equity calendar is Phase 2+; refuse by default.
	return "closed"
}
