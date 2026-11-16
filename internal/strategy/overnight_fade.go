package strategy

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"ai-trade/internal/exchange"
	"ai-trade/internal/exchange/usstock"
)

// OvernightFadeConfig parameterizes next-ET-day fade after a large prior-day move.
// Large-move definition is Nasdaq-led (QQQ/NDX preferred):
//   - default: |day return| > LeadMoveBPS (200 = 2%)
//   - if prior LeadLookbackDays trading days each had |r| < LeadCalmBPS (50 = 0.5%),
//     then |day return| > LeadCalmTriggerBPS (100 = 1%) counts
//   - if any of those prior days had |r| ≥ 1% (or ≥ calm ceiling), keep the 2% bar
//
// Two entry windows (either may fire; same cycle still one-shot):
//  1) rth_close — minutes after US 16:00 ET when same-day move is large (post-close fade)
//  2) next_day  — after source-day+1 00:00 ET (existing path; RTH morning / weekend)
type OvernightFadeConfig struct {
	Qty      string
	Leverage int
	// LargeMoveBPS: optional crypto day |return| confirm (default 200). Nasdaq lead is authoritative.
	LargeMoveBPS float64
	// LeadMoveBPS: default Nasdaq large-move bar in bps (default 200 = 2%). Strictly greater-than.
	LeadMoveBPS float64
	// LeadCalmBPS: prior-day |r| must be < this to count as "calm" (default 50 = 0.5%).
	LeadCalmBPS float64
	// LeadCalmTriggerBPS: when prior lookback days are all calm, today must exceed this (default 100 = 1%).
	LeadCalmTriggerBPS float64
	// LeadLookbackDays: prior trading days for calm check (default 3).
	LeadLookbackDays int
	UseCryptoDay *bool
	UseLeadDay   *bool
	RequireBoth  *bool
	EntryStartMin int
	EntryEndMin   int
	WeekendEntry  *bool
	// CloseEntry: nil/true = allow RTH close-instant fade window (default on).
	CloseEntry *bool
	// CloseWindowMin: minutes after 16:00 ET to accept close-fade opens (default 15).
	CloseWindowMin int
	// FridayThresholdMult: optional size/legacy mult (default 0.85). Does NOT lower Nasdaq bar.
	FridayThresholdMult float64
	// FridaySizeMult: multiply qty when fading a Friday large move (default 1.15).
	FridaySizeMult float64
	// SundayExitHourET / SundayExitMinET: America/New_York wall clock for weekend force exit
	// (default 20:00 ET Sunday). ≈ Monday 09:00 Asia/Shanghai in EST; 08:00 in EDT.
	SundayExitHourET int
	SundayExitMinET  int
	// MaxOpensPerDay: ET-calendar-day open cap across symbols (default 1). Force exits ignored.
	MaxOpensPerDay int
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

func (c OvernightFadeConfig) closeEntryOn() bool {
	if c.CloseEntry == nil {
		return true
	}
	return *c.CloseEntry
}

// rthCloseMinutes is minutes from 09:30 ET to 16:00 ET.
const rthCloseMinutes = float64((16*60 + 0) - (9*60 + 30)) // 390

// OvernightFade fades the prior US-Eastern day large move into BTC/ETH paper.
type OvernightFade struct {
	cfg OvernightFadeConfig

	mu sync.Mutex

	cryptoDayKey   map[exchange.Symbol]string
	cryptoOpen     map[exchange.Symbol]float64
	cryptoClose    map[exchange.Symbol]float64
	priorCryptoBPS map[exchange.Symbol]float64
	priorCryptoDay map[exchange.Symbol]string
	priorCryptoFri map[exchange.Symbol]bool

	leadDayKey   string
	leadOpenPx   float64
	leadClosePx  float64
	leadHasOpen  bool
	priorLeadBPS float64
	priorLeadDay string
	priorLeadFri bool
	hasLead      bool
	lead         usstock.LeadSnapshot
	// leadHist: locked Nasdaq (QQQ-prefer) signed day returns, ascending by day.
	leadHist []leadDayRet

	armDay       string
	armSourceDay string // move day that armed this cycle
	armDir       int
	armBPS       float64
	armSource    string
	armFriday    bool
	armMode      string // "rth_close" | "next_day"

	// One-shot: source day already opened / force-exited.
	openedSource map[string]bool
	exitedSource map[string]bool

	// Weekend open awaiting Sunday force exit: open side (+1 buy / -1 sell).
	weekendSide map[exchange.Symbol]int
	weekendSrc  map[exchange.Symbol]string // armSourceDay
	forceDone   map[exchange.Symbol]bool   // already emitted force exit this weekend

	fired     map[exchange.Symbol]bool
	lastFire  map[exchange.Symbol]time.Time
	coolUntil map[exchange.Symbol]time.Time

	opensDayKey string
	opensToday  int

	lastArmLog   time.Time
	lastForceLog time.Time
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
		cfg.LargeMoveBPS = 200
	}
	if cfg.LeadMoveBPS <= 0 {
		cfg.LeadMoveBPS = 200 // Nasdaq default >2%
	}
	if cfg.LeadCalmBPS <= 0 {
		cfg.LeadCalmBPS = 50 // <0.5%
	}
	if cfg.LeadCalmTriggerBPS <= 0 {
		cfg.LeadCalmTriggerBPS = 100 // >1% when prior 3 calm
	}
	if cfg.LeadLookbackDays <= 0 {
		cfg.LeadLookbackDays = 3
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
		cfg.FridayThresholdMult = 0.85
	}
	if cfg.FridaySizeMult <= 0 {
		cfg.FridaySizeMult = 1.15
	}
	if cfg.CloseWindowMin <= 0 {
		cfg.CloseWindowMin = 15
	}
	// (0,0) means unset → default 20:00 ET. Explicit 00:MM needs a non-zero minute
	// or set hour via YAML sunday_exit_hour_et: 0 with sunday_exit_min_et > 0.
	if cfg.SundayExitHourET == 0 && cfg.SundayExitMinET == 0 {
		cfg.SundayExitHourET = 20
	}
	if cfg.SundayExitHourET < 0 || cfg.SundayExitHourET > 23 {
		cfg.SundayExitHourET = 20
	}
	if cfg.SundayExitMinET < 0 || cfg.SundayExitMinET > 59 {
		cfg.SundayExitMinET = 0
	}
	if cfg.MaxOpensPerDay <= 0 {
		cfg.MaxOpensPerDay = 1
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
		openedSource:   make(map[string]bool),
		exitedSource:   make(map[string]bool),
		weekendSide:    make(map[exchange.Symbol]int),
		weekendSrc:     make(map[exchange.Symbol]string),
		forceDone:      make(map[exchange.Symbol]bool),
		fired:          make(map[exchange.Symbol]bool),
		lastFire:       make(map[exchange.Symbol]time.Time),
		coolUntil:      make(map[exchange.Symbol]time.Time),
	}
}

func (s *OvernightFade) Name() string { return "overnight_fade" }

// SetLead receives Yahoo SPY/QQQ RTH lead and tracks Nasdaq-prefer session open→close.
func (s *OvernightFade) SetLead(lead usstock.LeadSnapshot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lead = lead
	s.hasLead = true

	px := leadNasdaqPrice(lead)
	if px <= 0 {
		if !lead.SessionOpen {
			s.finalizeLeadDayLocked(lead.At)
		}
		return
	}

	day := etDayKey(lead.At)
	if lead.SessionOpen {
		if day != s.leadDayKey || !s.leadHasOpen {
			if s.leadHasOpen && s.leadDayKey != "" && s.leadDayKey != day {
				s.lockLeadReturnLocked(s.leadDayKey, s.leadOpenPx, s.leadClosePx)
			}
			s.leadDayKey = day
			s.leadOpenPx = px
			s.leadClosePx = px
			s.leadHasOpen = true
		} else {
			s.leadClosePx = px
		}
		return
	}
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
	s.appendLeadHistLocked(day, bps)
	thr := s.leadThresholdBPSLocked(day)
	slog.Info("overnight_fade lead day locked",
		"day", day, "bps", fmt.Sprintf("%+.1f", bps), "friday", s.priorLeadFri,
		"large_thr_bps", fmt.Sprintf("%.0f", thr), "large", math.Abs(bps) > thr)
}

type leadDayRet struct {
	day string
	bps float64
}

func (s *OvernightFade) appendLeadHistLocked(day string, bps float64) {
	if day == "" {
		return
	}
	// Replace same day if re-locked; else append in order.
	for i := range s.leadHist {
		if s.leadHist[i].day == day {
			s.leadHist[i].bps = bps
			return
		}
	}
	s.leadHist = append(s.leadHist, leadDayRet{day: day, bps: bps})
	// Keep a small buffer beyond lookback.
	max := s.cfg.LeadLookbackDays + 5
	if max < 8 {
		max = 8
	}
	if len(s.leadHist) > max {
		s.leadHist = s.leadHist[len(s.leadHist)-max:]
	}
}

// leadThresholdBPSLocked returns the Nasdaq large-move bar for forDay (bps, exclusive).
// Prior LeadLookbackDays trading days all |r| < LeadCalmBPS → LeadCalmTriggerBPS; else LeadMoveBPS.
func (s *OvernightFade) leadThresholdBPSLocked(forDay string) float64 {
	def := s.cfg.LeadMoveBPS
	if def <= 0 {
		def = 200
	}
	calmMax := s.cfg.LeadCalmBPS
	if calmMax <= 0 {
		calmMax = 50
	}
	calmTrig := s.cfg.LeadCalmTriggerBPS
	if calmTrig <= 0 {
		calmTrig = 100
	}
	lookback := s.cfg.LeadLookbackDays
	if lookback <= 0 {
		lookback = 3
	}
	var prior []float64
	for _, d := range s.leadHist {
		if d.day < forDay {
			prior = append(prior, math.Abs(d.bps))
		}
	}
	if len(prior) < lookback {
		return def
	}
	prior = prior[len(prior)-lookback:]
	for _, a := range prior {
		if a >= calmMax {
			return def
		}
	}
	return calmTrig
}

func (s *OvernightFade) leadIsLargeLocked(forDay string, bps float64) bool {
	return math.Abs(bps) > s.leadThresholdBPSLocked(forDay)
}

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
	s.rollOpensDayLocked(day)

	// Sunday evening force exit for weekend entries — before any new opens.
	if sig, ok := s.maybeSundayForceExitLocked(m.Symbol, now); ok {
		return []Signal{sig}, nil
	}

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
		// Do NOT clear fired across the Friday→weekend/Mon arm span — one-shot per cycle.
		if s.armDay != "" && s.armDay != day {
			if !s.armStillValidLocked(day) {
				s.clearArmLocked()
			}
		}
		// Clear per-symbol fire only when arm is gone (new cycle may start later).
		if s.armSourceDay == "" || s.exitedSource[s.armSourceDay] {
			delete(s.fired, m.Symbol)
		}
	} else {
		s.cryptoClose[m.Symbol] = px
	}

	// Prefer RTH close arm while inside the close window; otherwise next-day arm.
	if s.inRTHCloseWindowLocked(now) {
		s.maybeArmCloseLocked(m.Symbol, day, px, now)
	} else {
		s.maybeArmLocked(m.Symbol, day, now)
	}

	if s.armDir == 0 || s.armDay == "" || s.armSourceDay == "" {
		return nil, nil
	}
	// One-shot: already opened (or force-exited) this signal cycle.
	if s.openedSource[s.armSourceDay] || s.exitedSource[s.armSourceDay] {
		return nil, nil
	}
	if s.opensToday >= s.cfg.MaxOpensPerDay {
		return nil, nil
	}

	mode := s.armMode
	switch mode {
	case "rth_close":
		// Same-day close fade: must still be in the close window; source day == today.
		if s.armSourceDay != day || !s.inRTHCloseWindowLocked(now) {
			return nil, nil
		}
	default:
		// next_day hard gate: never open before next ET calendar day 00:00 after source day.
		if !afterSourceDayMidnightET(day, s.armSourceDay) {
			return nil, nil
		}
		if !s.inEntryWindowLocked(now, day) {
			return nil, nil
		}
		// After Sunday cutoff, no new weekend entries.
		if s.isWeekendLocal(now) && !s.beforeSundayCutoffLocked(now) {
			return nil, nil
		}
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
	for sym, done := range s.fired {
		if done && sym != m.Symbol {
			return nil, nil
		}
	}

	side := exchange.SideSell
	dir := -1 // short
	if s.armDir < 0 {
		side = exchange.SideBuy
		dir = 1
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
	s.openedSource[s.armSourceDay] = true
	s.opensToday++

	// Weekend force-exit tagging: Sat/Sun entries, or Friday RTH-close fade held into weekend.
	if s.isWeekendLocal(now) || (mode == "rth_close" && isFridayET(day)) {
		s.weekendSide[m.Symbol] = dir
		s.weekendSrc[m.Symbol] = s.armSourceDay
		delete(s.forceDone, m.Symbol)
	}

	reason := fmt.Sprintf(
		"overnight_fade fade mode=%s prior=%+.1fbps src=%s source_day=%s friday=%v arm_day=%s → %s",
		mode, s.armBPS, s.armSource, s.armSourceDay, s.armFriday, s.armDay, side)

	eventKey := "overnight.next_day_fade"
	switch mode {
	case "rth_close":
		eventKey = "overnight.rth_close_fade"
	case "next_day":
		if s.armFriday {
			eventKey = "overnight.weekend_fade"
		} else {
			eventKey = "overnight.next_day_fade"
		}
	}
	if s.isWeekendLocal(now) && mode != "rth_close" {
		eventKey = "overnight.weekend_fade"
	}

	return []Signal{{
		Symbol:    m.Symbol,
		Side:      side,
		Qty:       qty,
		Leverage:  s.cfg.Leverage,
		Reason:    reason,
		MoveFrac:  moveFrac,
		MoveKnown: true,
		Horizon:   "1d",
		EventKey:  eventKey,
	}}, nil
}

func (s *OvernightFade) maybeSundayForceExitLocked(symbol exchange.Symbol, now time.Time) (Signal, bool) {
	dir, ok := s.weekendSide[symbol]
	if !ok || dir == 0 {
		return Signal{}, false
	}
	if s.forceDone[symbol] {
		return Signal{}, false
	}
	if !s.pastSundayCutoffLocked(now) {
		return Signal{}, false
	}

	// Close opposite the open side.
	side := exchange.SideSell
	if dir > 0 {
		side = exchange.SideSell // long → sell
	} else {
		side = exchange.SideBuy // short → buy
	}

	src := s.weekendSrc[symbol]
	s.forceDone[symbol] = true
	delete(s.weekendSide, symbol)
	delete(s.weekendSrc, symbol)
	if src != "" {
		s.exitedSource[src] = true
	}

	if now.Sub(s.lastForceLog) > 5*time.Second {
		s.lastForceLog = now
		slog.Info("overnight_fade force_exit_sunday_evening",
			"symbol", string(symbol), "side", side, "source_day", src,
			"cutoff", fmt.Sprintf("%02d:%02d ET", s.cfg.SundayExitHourET, s.cfg.SundayExitMinET))
	}

	return Signal{
		Symbol:     symbol,
		Side:       side,
		Qty:        s.cfg.Qty,
		Leverage:   s.cfg.Leverage,
		ReduceOnly: true,
		ForceClose: true,
		Reason:     "force_exit_sunday_evening",
	}, true
}

func (s *OvernightFade) rollOpensDayLocked(day string) {
	if day == s.opensDayKey {
		return
	}
	s.opensDayKey = day
	s.opensToday = 0
}

func (s *OvernightFade) inRTHCloseWindowLocked(now time.Time) bool {
	if !s.cfg.closeEntryOn() {
		return false
	}
	mins, ok := usstock.MinutesSinceRTHOpen(now)
	if !ok {
		return false
	}
	win := float64(s.cfg.CloseWindowMin)
	if win <= 0 {
		win = 15
	}
	return mins >= rthCloseMinutes && mins <= rthCloseMinutes+win
}

// maybeArmCloseLocked arms a same-day fade when RTH just closed on a Nasdaq large move.
func (s *OvernightFade) maybeArmCloseLocked(symbol exchange.Symbol, today string, px float64, now time.Time) {
	if !s.cfg.closeEntryOn() || !s.inRTHCloseWindowLocked(now) {
		return
	}
	friday := isFridayET(today)

	var leadBPS float64
	leadOK := false
	if s.cfg.leadOn() {
		if s.priorLeadDay == today {
			leadBPS = s.priorLeadBPS
		} else if s.leadHasOpen && s.leadDayKey == today && s.leadOpenPx > 0 && s.leadClosePx > 0 {
			leadBPS = (s.leadClosePx - s.leadOpenPx) / s.leadOpenPx * 10000
		}
		leadOK = leadBPS != 0 && s.leadIsLargeLocked(today, leadBPS)
	}

	var cryptoBPS float64
	cryptoOK := false
	if s.cfg.cryptoOn() {
		openPx := s.cryptoOpen[symbol]
		if openPx > 0 && px > 0 && s.cryptoDayKey[symbol] == today {
			cryptoBPS = (px - openPx) / openPx * 10000
			cryptoOK = math.Abs(cryptoBPS) > s.cfg.LargeMoveBPS
		}
	}

	// Nasdaq lead is authoritative when enabled; crypto alone cannot arm.
	if s.cfg.leadOn() && !leadOK {
		return
	}
	if !s.cfg.leadOn() && !cryptoOK {
		return
	}

	armed, dir, bps, src, srcDay := s.pickArm(cryptoOK, leadOK, cryptoBPS, leadBPS, today, today)
	if !armed || dir == 0 || srcDay == "" {
		return
	}
	if s.openedSource[srcDay] || s.exitedSource[srcDay] {
		return
	}
	if s.armDay == today && s.armDir == dir && s.armSourceDay == srcDay && s.armMode == "rth_close" {
		return
	}
	s.armDay = today
	s.armSourceDay = srcDay
	s.armDir = dir
	s.armBPS = bps
	s.armSource = src
	s.armFriday = friday
	s.armMode = "rth_close"
	if now.Sub(s.lastArmLog) > 30*time.Second {
		s.lastArmLog = now
		slog.Info("overnight_fade armed",
			"mode", "rth_close", "day", today, "source_day", srcDay, "dir", dir,
			"bps", fmt.Sprintf("%+.1f", bps), "src", src, "friday", friday,
			"ndx_thr_bps", fmt.Sprintf("%.0f", s.leadThresholdBPSLocked(today)),
			"symbol", string(symbol))
	}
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
		cryptoOK = math.Abs(cryptoBPS) > s.cfg.LargeMoveBPS
	}
	if s.cfg.leadOn() && leadDay != "" && s.isValidEntryDay(leadDay, leadFri, today) {
		leadOK = s.leadIsLargeLocked(leadDay, leadBPS)
	}

	if s.cfg.leadOn() && !leadOK {
		return
	}
	if !s.cfg.leadOn() && !cryptoOK {
		return
	}

	armed, dir, bps, src, srcDay := s.pickArm(cryptoOK, leadOK, cryptoBPS, leadBPS, cryptoDay, leadDay)
	friday := srcDay != "" && isFridayET(srcDay)

	if !armed || dir == 0 || srcDay == "" {
		return
	}
	if s.openedSource[srcDay] || s.exitedSource[srcDay] {
		return
	}
	if s.armDay == today && s.armDir == dir && s.armSourceDay == srcDay && s.armMode == "next_day" {
		return
	}
	s.armDay = today
	s.armSourceDay = srcDay
	s.armDir = dir
	s.armBPS = bps
	s.armSource = src
	s.armFriday = friday
	s.armMode = "next_day"
	if now.Sub(s.lastArmLog) > 30*time.Second {
		s.lastArmLog = now
		thrDay := leadDay
		if thrDay == "" {
			thrDay = srcDay
		}
		slog.Info("overnight_fade armed",
			"mode", "next_day", "day", today, "source_day", srcDay, "dir", dir,
			"bps", fmt.Sprintf("%+.1f", bps), "src", src, "friday", friday,
			"ndx_thr_bps", fmt.Sprintf("%.0f", s.leadThresholdBPSLocked(thrDay)),
			"symbol", string(symbol))
	}
}

// pickArm chooses direction/bps/source from crypto and/or lead OK flags.
func (s *OvernightFade) pickArm(cryptoOK, leadOK bool, cryptoBPS, leadBPS float64, cryptoDay, leadDay string) (armed bool, dir int, bps float64, src, srcDay string) {
	switch {
	case s.cfg.requireBoth():
		if cryptoOK && leadOK && (cryptoBPS > 0) == (leadBPS > 0) {
			armed = true
			if math.Abs(cryptoBPS) >= math.Abs(leadBPS) {
				bps, dir, srcDay = cryptoBPS, signInt(cryptoBPS), cryptoDay
			} else {
				bps, dir, srcDay = leadBPS, signInt(leadBPS), leadDay
			}
			src = "crypto+lead"
		}
	case cryptoOK && leadOK:
		if (cryptoBPS > 0) == (leadBPS > 0) {
			if math.Abs(cryptoBPS) >= math.Abs(leadBPS) {
				bps, dir, srcDay = cryptoBPS, signInt(cryptoBPS), cryptoDay
			} else {
				bps, dir, srcDay = leadBPS, signInt(leadBPS), leadDay
			}
			src = "crypto+lead"
		} else if math.Abs(cryptoBPS) >= math.Abs(leadBPS) {
			bps, dir, srcDay = cryptoBPS, signInt(cryptoBPS), cryptoDay
			src = "crypto"
		} else {
			bps, dir, srcDay = leadBPS, signInt(leadBPS), leadDay
			src = "lead"
		}
		armed = true
	case cryptoOK:
		bps, dir, srcDay = cryptoBPS, signInt(cryptoBPS), cryptoDay
		src = "crypto"
		armed = true
	case leadOK:
		bps, dir, srcDay = leadBPS, signInt(leadBPS), leadDay
		src = "lead"
		armed = true
	}
	return armed, dir, bps, src, srcDay
}

func (s *OvernightFade) isValidEntryDay(srcDay string, friday bool, today string) bool {
	if srcDay == "" || today == "" || today == srcDay {
		return false
	}
	next := nextETDay(srcDay)
	if !friday {
		return today == next
	}
	if !s.cfg.weekendOn() {
		return today == nextETDay(nextETDay(next)) // Fri→Mon
	}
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
	return isWeekendOrMondayET(today) && fridayWeekendSpan(s.armDay, today)
}

func (s *OvernightFade) clearArmLocked() {
	s.armDay = ""
	s.armSourceDay = ""
	s.armDir = 0
	s.armBPS = 0
	s.armSource = ""
	s.armFriday = false
	s.armMode = ""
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

	if wd == time.Saturday || wd == time.Sunday {
		return s.armFriday && s.cfg.weekendOn() && s.beforeSundayCutoffLocked(now)
	}

	mins, ok := usstock.MinutesSinceRTHOpen(now)
	if !ok {
		return false
	}
	return mins >= float64(s.cfg.EntryStartMin) && mins <= float64(s.cfg.EntryEndMin)
}

func (s *OvernightFade) isWeekendLocal(now time.Time) bool {
	loc, err := usstock.NewYorkLocation()
	if err != nil {
		loc = time.FixedZone("EST", -5*3600)
	}
	wd := now.In(loc).Weekday()
	return wd == time.Saturday || wd == time.Sunday
}

func (s *OvernightFade) sundayCutoffLocked(now time.Time) time.Time {
	loc, err := usstock.NewYorkLocation()
	if err != nil {
		loc = time.FixedZone("EST", -5*3600)
	}
	local := now.In(loc)
	// Weekend window Sunday: Sat → upcoming Sunday; Sun → today; Mon–Fri → most recent Sunday.
	wd := local.Weekday()
	var daysToSun int
	switch wd {
	case time.Sunday:
		daysToSun = 0
	case time.Saturday:
		daysToSun = 1
	default:
		daysToSun = -int(wd) // Mon=1 → -1, Fri=5 → -5
	}
	sun := local.AddDate(0, 0, daysToSun)
	return time.Date(sun.Year(), sun.Month(), sun.Day(),
		s.cfg.SundayExitHourET, s.cfg.SundayExitMinET, 0, 0, loc)
}

func (s *OvernightFade) beforeSundayCutoffLocked(now time.Time) bool {
	return now.Before(s.sundayCutoffLocked(now))
}

func (s *OvernightFade) pastSundayCutoffLocked(now time.Time) bool {
	return !now.Before(s.sundayCutoffLocked(now))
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

// leadNasdaqPrice prefers QQQ/NDX; falls back to equal-weight lead average.
func leadNasdaqPrice(lead usstock.LeadSnapshot) float64 {
	for _, sm := range lead.Symbols {
		u := strings.ToUpper(strings.TrimSpace(sm.Symbol))
		if (u == "QQQ" || u == "NDX" || u == "^NDX") && sm.Price > 0 {
			return sm.Price
		}
	}
	return leadAvgPrice(lead)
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

// afterSourceDayMidnightET is true iff todayET is strictly after sourceDay (i.e. ≥ next day 00:00 ET).
func afterSourceDayMidnightET(todayET, sourceDay string) bool {
	if todayET == "" || sourceDay == "" {
		return false
	}
	return todayET > sourceDay
}

func fridayWeekendSpan(armDay, today string) bool {
	if armDay == today {
		return true
	}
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
	s.appendLeadHistLocked(day, bps)
}

// SeedLeadHistory injects prior Nasdaq day returns (ascending) for adaptive threshold tests.
func (s *OvernightFade) SeedLeadHistory(days []string, bps []float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.leadHist = s.leadHist[:0]
	for i := range days {
		b := 0.0
		if i < len(bps) {
			b = bps[i]
		}
		s.appendLeadHistLocked(days[i], b)
	}
}

// ForceArm sets the armed fade state for tests.
func (s *OvernightFade) ForceArm(day, sourceDay string, dir int, bps float64, friday bool) {
	s.ForceArmMode(day, sourceDay, dir, bps, friday, "next_day")
}

// ForceArmMode sets armed state with explicit entry mode for tests.
func (s *OvernightFade) ForceArmMode(day, sourceDay string, dir int, bps float64, friday bool, mode string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.armDay = day
	s.armSourceDay = sourceDay
	s.armDir = dir
	s.armBPS = bps
	s.armSource = "test"
	s.armFriday = friday
	s.armMode = mode
}

// SeedCryptoDayOpen sets today's crypto open for RTH-close tests.
func (s *OvernightFade) SeedCryptoDayOpen(symbol exchange.Symbol, day string, openPx float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cryptoDayKey[symbol] = day
	s.cryptoOpen[symbol] = openPx
	s.cryptoClose[symbol] = openPx
}

// MarkWeekendOpen records a weekend open awaiting Sunday force exit (tests).
func (s *OvernightFade) MarkWeekendOpen(symbol exchange.Symbol, openDir int, sourceDay string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.weekendSide[symbol] = openDir
	s.weekendSrc[symbol] = sourceDay
	s.openedSource[sourceDay] = true
	delete(s.forceDone, symbol)
}

// SeedOpensToday sets the ET-day open counter for tests (max_opens_per_day).
func (s *OvernightFade) SeedOpensToday(day string, n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.opensDayKey = day
	s.opensToday = n
}

var _ Strategy = (*OvernightFade)(nil)
var _ LossNotifier = (*OvernightFade)(nil)
var _ USLeadReceiver = (*OvernightFade)(nil)
