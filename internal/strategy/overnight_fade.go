package strategy

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"sync"
	"time"

	"ai-trade/internal/exchange"
	"ai-trade/internal/exchange/usstock"
)

// OvernightFadeConfig parameterizes next-ET-day fade after a large prior-day move.
// Primary thesis: large US-Eastern calendar-day moves (crypto mark and/or SPY/QQQ
// lead) often partially reverse into the next session; Friday spikes get a mild
// weekend / Monday boost. Own book only — does not gate other strategies.
type OvernightFadeConfig struct {
	Qty      string
	Leverage int
	// LargeMoveBPS: |prior ET-day crypto open→close| to arm a fade (default 150 = 1.5%).
	LargeMoveBPS float64
	// LeadMoveBPS: |prior RTH SPY/QQQ avg open→close| to arm (default 80).
	LeadMoveBPS float64
	// UseCryptoDay / UseLeadDay: nil/true = include that source (default both on).
	UseCryptoDay *bool
	UseLeadDay   *bool
	// RequireBoth: nil/false = either source may arm; true = need both over threshold.
	RequireBoth *bool
	// EntryStartMin / EntryEndMin: minutes since 09:30 ET for weekday RTH entries (default 0…90).
	EntryStartMin int
	EntryEndMin   int
	// WeekendEntry: nil/true = after a Friday large move, allow Sat/Sun crypto entries.
	WeekendEntry *bool
	// FridayThresholdMult: multiply thresholds on Friday source days (default 0.75 → easier arm).
	FridayThresholdMult float64
	// FridaySizeMult: multiply qty when fading a Friday large move (default 1.25).
	FridaySizeMult float64
	CooldownSec     int
	LossCooldownSec int
}

func (c OvernightFadeConfig) cryptoOn() bool {
	if c.UseCryptoDay == nil {
		return true
	}
	return *c.UseCryptoDay
}

func (c OvernightFadeConfig) leadOn() bool {
	if c.UseLeadDay == nil {
		return true
	}
	return *c.UseLeadDay
}

func (c OvernightFadeConfig) requireBoth() bool {
	return c.RequireBoth != nil && *c.RequireBoth
}

func (c OvernightFadeConfig) weekendOn() bool {
	if c.WeekendEntry == nil {
		return true
	}
	return *c.WeekendEntry
}

// OvernightFade fades the prior US-Eastern day large move into BTC/ETH paper.
type OvernightFade struct {
	cfg OvernightFadeConfig

	mu sync.Mutex

	// Crypto ET-day open/close tracking (per symbol).
	cryptoDayKey map[exchange.Symbol]string
	cryptoOpen   map[exchange.Symbol]float64
	cryptoClose  map[exchange.Symbol]float64

	// Locked prior crypto day return (bps) per symbol — set when ET day rolls.
	priorCryptoBPS map[exchange.Symbol]float64
	priorCryptoDay map[exchange.Symbol]string // ET day that produced the move
	priorCryptoFri map[exchange.Symbol]bool

	// Lead RTH session open/close (avg of available SPY/QQQ last prices).
	leadDayKey   string
	leadOpenPx   float64
	leadClosePx  float64
	leadHasOpen  bool
	priorLeadBPS float64
	priorLeadDay string
	priorLeadFri bool
	hasLead      bool
	lead         usstock.LeadSnapshot

	// Armed fade for the current entry day (combined signal).
	armDay     string // ET day we may enter
	armDir     int    // +1 prior up → fade short; -1 prior down → fade long
	armBPS     float64
	armSource  string
	armFriday  bool
	fired      map[exchange.Symbol]bool
	lastFire   map[exchange.Symbol]time.Time
	coolUntil  map[exchange.Symbol]time.Time
	lastReject map[exchange.Symbol]time.Time
	lastArmLog time.Time
}

// NewOvernightFade constructs the next-day / weekend fade strategy.
func NewOvernightFade(cfg OvernightFadeConfig) *OvernightFade {
	if cfg.Qty == "" {
		cfg.Qty = "0.001"
	}
	if cfg.Leverage <= 0 {
		cfg.Leverage = 100
	}
	if cfg.LargeMoveBPS <= 0 {
		cfg.LargeMoveBPS = 150
	}
	if cfg.LeadMoveBPS <= 0 {
		cfg.LeadMoveBPS = 80
	}
	if cfg.EntryStartMin < 0 {
		cfg.EntryStartMin = 0
	}
	if cfg.EntryEndMin <= 0 {
		cfg.EntryEndMin = 90
	}
	if cfg.EntryEndMin < cfg.EntryStartMin {
		cfg.EntryEndMin = cfg.EntryStartMin
	}
	if cfg.FridayThresholdMult <= 0 || cfg.FridayThresholdMult > 1.5 {
		cfg.FridayThresholdMult = 0.75
	}
	if cfg.FridaySizeMult <= 0 {
		cfg.FridaySizeMult = 1.25
	}
	if cfg.CooldownSec == 0 {
		cfg.CooldownSec = 300
	} else if cfg.CooldownSec < 0 {
		cfg.CooldownSec = 0
	}
	if cfg.LossCooldownSec == 0 {
		cfg.LossCooldownSec = 600
	} else if cfg.LossCooldownSec < 0 {
		cfg.LossCooldownSec = 0
	}
	return &OvernightFade{
		cfg:            cfg,
		cryptoDayKey:   make(map[exchange.Symbol]string),
		cryptoOpen:     make(map[exchange.Symbol]float64),
		cryptoClose:    make(map[exchange.Symbol]float64),
		priorCryptoBPS: make(map[exchange.Symbol]float64),
		priorCryptoDay: make(map[exchange.Symbol]string),
		priorCryptoFri: make(map[exchange.Symbol]bool),
		fired:          make(map[exchange.Symbol]bool),
		lastFire:       make(map[exchange.Symbol]time.Time),
		coolUntil:      make(map[exchange.Symbol]time.Time),
		lastReject:     make(map[exchange.Symbol]time.Time),
	}
}

func (s *OvernightFade) Name() string { return "overnight_fade" }

// SetLead receives Yahoo SPY/QQQ RTH lead and tracks session open→close for day return.
func (s *OvernightFade) SetLead(lead usstock.LeadSnapshot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lead = lead
	s.hasLead = true

	avgPx := leadAvgPrice(lead)
	if avgPx <= 0 {
		if !lead.SessionOpen {
			s.finalizeLeadDayLocked(lead.At)
		}
		return
	}

	day := etDayKey(lead.At)
	if lead.SessionOpen {
		if day != s.leadDayKey || !s.leadHasOpen {
			// New RTH day — finalize previous session if any, then open new.
			if s.leadHasOpen && s.leadDayKey != "" && s.leadDayKey != day {
				s.lockLeadReturnLocked(s.leadDayKey, s.leadOpenPx, s.leadClosePx)
			}
			s.leadDayKey = day
			s.leadOpenPx = avgPx
			s.leadClosePx = avgPx
			s.leadHasOpen = true
		} else {
			s.leadClosePx = avgPx
		}
		return
	}
	// Session closed: lock the day return once.
	s.finalizeLeadDayLocked(lead.At)
}

func (s *OvernightFade) finalizeLeadDayLocked(at time.Time) {
	if !s.leadHasOpen || s.leadOpenPx <= 0 {
		return
	}
	day := s.leadDayKey
	if day == "" {
		day = etDayKey(at)
	}
	s.lockLeadReturnLocked(day, s.leadOpenPx, s.leadClosePx)
	s.leadHasOpen = false
}

func (s *OvernightFade) lockLeadReturnLocked(day string, openPx, closePx float64) {
	if openPx <= 0 || closePx <= 0 {
		return
	}
	bps := (closePx - openPx) / openPx * 10000
	s.priorLeadBPS = bps
	s.priorLeadDay = day
	s.priorLeadFri = isFridayET(day)
	slog.Info("overnight_fade lead day locked",
		"day", day, "bps", fmt.Sprintf("%+.1f", bps), "friday", s.priorLeadFri)
}

// LatestLead returns the last lead snapshot (tests / helpers).
func (s *OvernightFade) LatestLead() (usstock.LeadSnapshot, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lead, s.hasLead
}

func (s *OvernightFade) NotifyLoss(symbol exchange.Symbol, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	until := at.Add(time.Duration(s.cfg.LossCooldownSec) * time.Second)
	if until.After(s.coolUntil[symbol]) {
		s.coolUntil[symbol] = until
	}
}

func (s *OvernightFade) OnKline(context.Context, exchange.Kline) ([]Signal, error) {
	return nil, nil
}

func (s *OvernightFade) OnTick(context.Context, exchange.Tick) ([]Signal, error) {
	return nil, nil
}

func (s *OvernightFade) OnMark(_ context.Context, m exchange.MarkPrice) ([]Signal, error) {
	px, err := parseFloat(m.Price)
	if err != nil || px <= 0 {
		return nil, nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	now := m.EventTime
	if now.IsZero() {
		now = time.Now()
	}
	day := etDayKey(now)

	// Roll crypto ET-day bucket; lock prior day return when the calendar flips.
	prevDay := s.cryptoDayKey[m.Symbol]
	if prevDay == "" {
		s.cryptoDayKey[m.Symbol] = day
		s.cryptoOpen[m.Symbol] = px
		s.cryptoClose[m.Symbol] = px
	} else if prevDay != day {
		openPx := s.cryptoOpen[m.Symbol]
		closePx := s.cryptoClose[m.Symbol]
		if openPx > 0 && closePx > 0 {
			bps := (closePx - openPx) / openPx * 10000
			s.priorCryptoBPS[m.Symbol] = bps
			s.priorCryptoDay[m.Symbol] = prevDay
			s.priorCryptoFri[m.Symbol] = isFridayET(prevDay)
			slog.Info("overnight_fade crypto day locked",
				"symbol", string(m.Symbol), "day", prevDay,
				"bps", fmt.Sprintf("%+.1f", bps), "friday", s.priorCryptoFri[m.Symbol])
		}
		s.cryptoDayKey[m.Symbol] = day
		s.cryptoOpen[m.Symbol] = px
		s.cryptoClose[m.Symbol] = px
		// New ET day → clear fire memory so we can fade once today.
		delete(s.fired, m.Symbol)
		if s.armDay != "" && s.armDay != day {
			// Keep arm only if still in the Friday→weekend/Mon window.
			if !s.armStillValidLocked(day) {
				s.clearArmLocked()
			}
		}
	} else {
		s.cryptoClose[m.Symbol] = px
	}

	s.maybeArmLocked(m.Symbol, day, now)

	if s.armDir == 0 || s.armDay == "" {
		return nil, nil
	}
	if !s.inEntryWindowLocked(now, day) {
		return nil, nil
	}
	if s.fired[m.Symbol] {
		return nil, nil
	}
	if until, ok := s.coolUntil[m.Symbol]; ok && now.Before(until) {
		return nil, nil
	}
	if last, ok := s.lastFire[m.Symbol]; ok && s.cfg.CooldownSec > 0 {
		if now.Sub(last) < time.Duration(s.cfg.CooldownSec)*time.Second {
			return nil, nil
		}
	}
	// One crypto symbol per arm day (stack guard; daemon one_symbol_open also applies).
	for sym, done := range s.fired {
		if done && sym != m.Symbol {
			return nil, nil
		}
	}

	side := exchange.SideSell
	if s.armDir < 0 {
		side = exchange.SideBuy
	}

	qty := s.cfg.Qty
	if s.armFriday && s.cfg.FridaySizeMult > 0 && s.cfg.FridaySizeMult != 1 {
		if q, err := strconv.ParseFloat(s.cfg.Qty, 64); err == nil && q > 0 {
			qty = trimFloat(q * s.cfg.FridaySizeMult)
		}
	}

	moveFrac := BPSToFrac(math.Abs(s.armBPS))
	if moveFrac <= 0 {
		moveFrac = BPSToFrac(s.cfg.LargeMoveBPS)
	}

	s.fired[m.Symbol] = true
	s.lastFire[m.Symbol] = now

	reason := fmt.Sprintf(
		"overnight_fade fade prior=%+.1fbps src=%s friday=%v arm_day=%s → %s",
		s.armBPS, s.armSource, s.armFriday, s.armDay, side)

	return []Signal{{
		Symbol:    m.Symbol,
		Side:      side,
		Qty:       qty,
		Leverage:  s.cfg.Leverage,
		Reason:    reason,
		MoveFrac:  moveFrac,
		MoveKnown: true,
	}}, nil
}

func (s *OvernightFade) maybeArmLocked(symbol exchange.Symbol, today string, now time.Time) {
	cryptoBPS := s.priorCryptoBPS[symbol]
	cryptoDay := s.priorCryptoDay[symbol]
	cryptoFri := s.priorCryptoFri[symbol]
	leadBPS := s.priorLeadBPS
	leadDay := s.priorLeadDay
	leadFri := s.priorLeadFri

	cryptoOK := false
	leadOK := false

	if s.cfg.cryptoOn() && cryptoDay != "" && s.isValidEntryDay(cryptoDay, cryptoFri, today) {
		thr := s.cfg.LargeMoveBPS
		if cryptoFri {
			thr *= s.cfg.FridayThresholdMult
		}
		cryptoOK = math.Abs(cryptoBPS) >= thr
	}
	if s.cfg.leadOn() && leadDay != "" && s.isValidEntryDay(leadDay, leadFri, today) {
		thr := s.cfg.LeadMoveBPS
		if leadFri {
			thr *= s.cfg.FridayThresholdMult
		}
		leadOK = math.Abs(leadBPS) >= thr
	}

	armed := false
	dir := 0
	bps := 0.0
	src := ""
	friday := false

	switch {
	case s.cfg.requireBoth():
		if cryptoOK && leadOK && (cryptoBPS > 0) == (leadBPS > 0) {
			armed = true
			if math.Abs(cryptoBPS) >= math.Abs(leadBPS) {
				bps, dir, friday = cryptoBPS, signInt(cryptoBPS), cryptoFri
			} else {
				bps, dir, friday = leadBPS, signInt(leadBPS), leadFri
			}
			src = "crypto+lead"
		}
	case cryptoOK && leadOK:
		if (cryptoBPS > 0) == (leadBPS > 0) {
			if math.Abs(cryptoBPS) >= math.Abs(leadBPS) {
				bps, dir, friday = cryptoBPS, signInt(cryptoBPS), cryptoFri
			} else {
				bps, dir, friday = leadBPS, signInt(leadBPS), leadFri
			}
			src = "crypto+lead"
		} else if math.Abs(cryptoBPS) >= math.Abs(leadBPS) {
			bps, dir, friday = cryptoBPS, signInt(cryptoBPS), cryptoFri
			src = "crypto"
		} else {
			bps, dir, friday = leadBPS, signInt(leadBPS), leadFri
			src = "lead"
		}
		armed = true
	case cryptoOK:
		bps, dir, friday = cryptoBPS, signInt(cryptoBPS), cryptoFri
		src = "crypto"
		armed = true
	case leadOK:
		bps, dir, friday = leadBPS, signInt(leadBPS), leadFri
		src = "lead"
		armed = true
	}

	if !armed || dir == 0 {
		return
	}
	if s.armDay == today && s.armDir == dir && s.armFriday == friday {
		return
	}
	s.armDay = today
	s.armDir = dir
	s.armBPS = bps
	s.armSource = src
	s.armFriday = friday
	if now.Sub(s.lastArmLog) > 30*time.Second {
		s.lastArmLog = now
		slog.Info("overnight_fade armed",
			"day", today, "dir", dir, "bps", fmt.Sprintf("%+.1f", bps),
			"src", src, "friday", friday, "symbol", string(symbol))
	}
}

// isValidEntryDay reports whether today is an allowed fade day after srcDay's large move.
// Non-Friday: next ET calendar day only. Friday: Sat/Sun (if weekend_entry) and Monday.
func (s *OvernightFade) isValidEntryDay(srcDay string, friday bool, today string) bool {
	if srcDay == "" || today == "" || today == srcDay {
		return false
	}
	next := nextETDay(srcDay)
	if !friday {
		return today == next
	}
	if !s.cfg.weekendOn() {
		// Skip weekend: first weekday after Friday = Monday.
		return today == nextETDay(nextETDay(next)) // Fri→Sat→Sun→Mon
	}
	// Fri → Sat, Sun, Mon.
	return fridayWeekendSpan(next, today)
}

func (s *OvernightFade) armStillValidLocked(today string) bool {
	if s.armDay == "" {
		return false
	}
	if today == s.armDay {
		return true
	}
	if !s.armFriday || !s.cfg.weekendOn() {
		return false
	}
	// Friday fade may span Sat → Mon (armDay is the day we first armed, usually Sat).
	return isWeekendOrMondayET(today) && fridayWeekendSpan(s.armDay, today)
}

func (s *OvernightFade) clearArmLocked() {
	s.armDay = ""
	s.armDir = 0
	s.armBPS = 0
	s.armSource = ""
	s.armFriday = false
}

func (s *OvernightFade) inEntryWindowLocked(now time.Time, day string) bool {
	if s.armDir == 0 {
		return false
	}
	loc, err := usstock.NewYorkLocation()
	if err != nil {
		loc = time.FixedZone("EST", -5*3600)
	}
	local := now.In(loc)
	wd := local.Weekday()

	dayOK := s.armDay == day
	if !dayOK && s.armFriday && s.cfg.weekendOn() {
		dayOK = fridayWeekendSpan(s.armDay, day)
	}
	if !dayOK {
		return false
	}

	// Weekend crypto window after Friday large move (any hour Sat/Sun).
	if wd == time.Saturday || wd == time.Sunday {
		return s.armFriday && s.cfg.weekendOn()
	}

	mins, ok := usstock.MinutesSinceRTHOpen(now)
	if !ok {
		return false
	}
	return mins >= float64(s.cfg.EntryStartMin) && mins <= float64(s.cfg.EntryEndMin)
}

func leadAvgPrice(lead usstock.LeadSnapshot) float64 {
	var sum float64
	var n int
	for _, sm := range lead.Symbols {
		if sm.Price > 0 {
			sum += sm.Price
			n++
		}
	}
	if n == 0 {
		return 0
	}
	return sum / float64(n)
}

func signInt(v float64) int {
	if v > 0 {
		return 1
	}
	if v < 0 {
		return -1
	}
	return 0
}

func isFridayET(day string) bool {
	t, err := time.ParseInLocation("2006-01-02", day, time.UTC)
	if err != nil {
		return false
	}
	loc, err := usstock.NewYorkLocation()
	if err != nil {
		loc = time.FixedZone("EST", -5*3600)
	}
	// day string is already an ET calendar date; weekday of that civil date is what we need.
	local := time.Date(t.Year(), t.Month(), t.Day(), 12, 0, 0, 0, loc)
	return local.Weekday() == time.Friday
}

func isWeekendOrMondayET(day string) bool {
	t, err := time.ParseInLocation("2006-01-02", day, time.UTC)
	if err != nil {
		return false
	}
	loc, err := usstock.NewYorkLocation()
	if err != nil {
		loc = time.FixedZone("EST", -5*3600)
	}
	local := time.Date(t.Year(), t.Month(), t.Day(), 12, 0, 0, 0, loc)
	wd := local.Weekday()
	return wd == time.Saturday || wd == time.Sunday || wd == time.Monday
}

func nextETDay(day string) string {
	t, err := time.ParseInLocation("2006-01-02", day, time.UTC)
	if err != nil {
		return day
	}
	return t.AddDate(0, 0, 1).Format("2006-01-02")
}

// fridayWeekendSpan reports whether today is within Sat–Mon after a Friday arm day
// that was first set to Saturday (armDay == Sat) or Monday.
func fridayWeekendSpan(armDay, today string) bool {
	if armDay == today {
		return true
	}
	// armDay is the first entry day (Sat). Allow Sun and Mon.
	d0, err0 := time.ParseInLocation("2006-01-02", armDay, time.UTC)
	d1, err1 := time.ParseInLocation("2006-01-02", today, time.UTC)
	if err0 != nil || err1 != nil {
		return false
	}
	diff := int(d1.Sub(d0).Hours() / 24)
	return diff >= 0 && diff <= 2
}

func trimFloat(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// SeedPriorCrypto injects a locked prior crypto day return for tests.
func (s *OvernightFade) SeedPriorCrypto(symbol exchange.Symbol, day string, bps float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.priorCryptoBPS[symbol] = bps
	s.priorCryptoDay[symbol] = day
	s.priorCryptoFri[symbol] = isFridayET(day)
}

// SeedPriorLead injects a locked prior lead RTH return for tests.
func (s *OvernightFade) SeedPriorLead(day string, bps float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.priorLeadBPS = bps
	s.priorLeadDay = day
	s.priorLeadFri = isFridayET(day)
	s.hasLead = true
}

// ForceArm sets the armed fade state for tests.
func (s *OvernightFade) ForceArm(day string, dir int, bps float64, friday bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.armDay = day
	s.armDir = dir
	s.armBPS = bps
	s.armSource = "test"
	s.armFriday = friday
}

var _ Strategy = (*OvernightFade)(nil)
var _ LossNotifier = (*OvernightFade)(nil)
var _ USLeadReceiver = (*OvernightFade)(nil)
