package usstock

import (
	"sync"
	"time"

	"ai-trade/internal/exchange"
)

// NYSE regular-session clock bounds in America/New_York local wall time.
const (
	rthOpenHour    = 9
	rthOpenMinute  = 30
	rthCloseHour   = 16
	rthCloseMinute = 0
)

var (
	nyOnce sync.Once
	nyLoc  *time.Location
	nyErr  error
)

// NewYorkLocation returns America/New_York (DST-aware IANA zone).
func NewYorkLocation() (*time.Location, error) {
	nyOnce.Do(func() {
		nyLoc, nyErr = time.LoadLocation("America/New_York")
	})
	return nyLoc, nyErr
}

// IsRegularSession reports whether t falls in US equity RTH ≈ 09:30–16:00 ET
// on a weekday. Holidays are not excluded in Phase-1 (lead signal still usable
// on thin holiday sessions; crypto paper only).
func IsRegularSession(t time.Time) bool {
	mins, ok := minutesSinceRTHOpen(t)
	if !ok {
		return false
	}
	closeSpan := float64((rthCloseHour*60+rthCloseMinute)-(rthOpenHour*60+rthOpenMinute))
	return mins >= 0 && mins < closeSpan
}

// MinutesSinceRTHOpen returns fractional minutes since 09:30 America/New_York
// when t is a weekday RTH calendar day; ok=false on weekends / before open clock day.
// Values may be negative before the bell (pre-market) or ≥ RTH length after the close.
func MinutesSinceRTHOpen(t time.Time) (mins float64, ok bool) {
	return minutesSinceRTHOpen(t)
}

func minutesSinceRTHOpen(t time.Time) (mins float64, ok bool) {
	loc, err := NewYorkLocation()
	if err != nil {
		loc = time.FixedZone("EST", -5*3600)
	}
	local := t.In(loc)
	wd := local.Weekday()
	if wd == time.Saturday || wd == time.Sunday {
		return 0, false
	}
	open := time.Date(local.Year(), local.Month(), local.Day(),
		rthOpenHour, rthOpenMinute, 0, 0, loc)
	return local.Sub(open).Minutes(), true
}

// USEquityRTH implements exchange.SessionCalendar for US cash equities RTH.
// Crypto remains continuous via CryptoAlwaysOpen elsewhere; this calendar is
// used by us_session_track for the lead-session gate.
type USEquityRTH struct{}

// IsOpen implements SessionCalendar.
func (USEquityRTH) IsOpen(t time.Time, asset exchange.AssetClass) bool {
	switch asset {
	case exchange.AssetClassUSEquity:
		return IsRegularSession(t)
	case exchange.AssetClassCryptoPerp:
		return true
	default:
		return false
	}
}

// SessionLabel implements SessionCalendar.
func (USEquityRTH) SessionLabel(t time.Time, asset exchange.AssetClass) string {
	switch asset {
	case exchange.AssetClassCryptoPerp:
		return "continuous"
	case exchange.AssetClassUSEquity:
		if IsRegularSession(t) {
			return "rth"
		}
		return "closed"
	default:
		return "closed"
	}
}

var _ exchange.SessionCalendar = USEquityRTH{}
