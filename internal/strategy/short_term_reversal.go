package strategy

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"sync"
	"time"

	"ai-trade/internal/exchange"
	"ai-trade/internal/exchange/usstock"
)

// ShortTermReversalConfig parameterizes a US-open fade on crypto paper.
// Primary logic: capture SPY/QQQ open impulse, then fade the retrace in the
// first 15–30 minutes (opening-range / morning-gap reversal style).
// Aggressor flow on Binance aggTrade is an optional confirmation filter only.
type ShortTermReversalConfig struct {
	Qty       string
	Leverage  int
	// OpenWindowMin: minutes after 09:30 ET to lock the open impulse (default 15).
	OpenWindowMin int
	// FadeUntilMin: stop seeking fades after this many minutes past open (default 30).
	FadeUntilMin int
	// MinFadeAfterMin: earliest fade entry after the bell (default 5).
	MinFadeAfterMin int
	// ImpulseBPS: |SPY/QQQ avg return| to lock impulse direction (default 18).
	ImpulseBPS float64
	// ReversalFrac: lead must retrace this fraction of locked impulse (default 0.35).
	ReversalFrac float64
	// PullbackBPS: crypto mark must pull back this far from session extreme (default 8).
	PullbackBPS float64
	// FlowWindow: rolling aggTrade count for optional aggressor confirm (default 30).
	FlowWindow int
	// RequireFlowConfirm: nil/true = need opposing buy_ratio confirm; false = structure only.
	RequireFlowConfirm *bool
	// BuyRatioMin: long fade needs buy_ratio≥this; short fade needs ≤1-this (default 0.52).
	BuyRatioMin float64
	CooldownSec      int
	LossCooldownSec int
}

func (c ShortTermReversalConfig) flowConfirmOn() bool {
	if c.RequireFlowConfirm == nil {
		return true
	}
	return *c.RequireFlowConfirm
}

type flowTick struct {
	qty     float64
	buyAgg  bool
	known   bool
}

// ShortTermReversal fades the US cash open impulse into BTC/ETH paper.
// Own book; idle outside the open fade window. Does not gate other strategies.
type ShortTermReversal struct {
	cfg ShortTermReversalConfig

	mu        sync.Mutex
	lead      usstock.LeadSnapshot
	hasLead   bool
	// Per RTH day (ET date string): impulse lock + fire state.
	dayKey       string
	impulseDir   int     // +1 long impulse (fade→short), -1 short impulse (fade→long)
	impulseBPS   float64 // locked |avg| at capture
	impulseLocked bool
	fired        map[exchange.Symbol]bool
	lastFire     map[exchange.Symbol]time.Time
	coolUntil    map[exchange.Symbol]time.Time
	sessHigh     map[exchange.Symbol]float64
	sessLow      map[exchange.Symbol]float64
	flow         map[exchange.Symbol][]flowTick
	lastReject   map[exchange.Symbol]time.Time
}

// NewShortTermReversal constructs the US-open short-term reversal strategy.
func NewShortTermReversal(cfg ShortTermReversalConfig) *ShortTermReversal {
	if cfg.Qty == "" {
		cfg.Qty = "0.001"
	}
	if cfg.Leverage <= 0 {
		cfg.Leverage = 100
	}
	if cfg.OpenWindowMin <= 0 {
		cfg.OpenWindowMin = 15
	}
	if cfg.FadeUntilMin <= 0 {
		cfg.FadeUntilMin = 30
	}
	if cfg.FadeUntilMin < cfg.OpenWindowMin {
		cfg.FadeUntilMin = cfg.OpenWindowMin
	}
	if cfg.MinFadeAfterMin <= 0 {
		cfg.MinFadeAfterMin = 5
	}
	if cfg.ImpulseBPS <= 0 {
		cfg.ImpulseBPS = 18
	}
	if cfg.ReversalFrac <= 0 || cfg.ReversalFrac >= 1 {
		cfg.ReversalFrac = 0.35
	}
	if cfg.PullbackBPS <= 0 {
		cfg.PullbackBPS = 8
	}
	if cfg.FlowWindow <= 4 {
		cfg.FlowWindow = 30
	}
	if cfg.BuyRatioMin <= 0.5 || cfg.BuyRatioMin >= 1 {
		cfg.BuyRatioMin = 0.52
	}
	if cfg.CooldownSec == 0 {
		cfg.CooldownSec = 180
	} else if cfg.CooldownSec < 0 {
		cfg.CooldownSec = 0
	}
	if cfg.LossCooldownSec == 0 {
		cfg.LossCooldownSec = 300
	} else if cfg.LossCooldownSec < 0 {
		cfg.LossCooldownSec = 0
	}
	return &ShortTermReversal{
		cfg:        cfg,
		fired:      make(map[exchange.Symbol]bool),
		lastFire:   make(map[exchange.Symbol]time.Time),
		coolUntil:  make(map[exchange.Symbol]time.Time),
		sessHigh:   make(map[exchange.Symbol]float64),
		sessLow:    make(map[exchange.Symbol]float64),
		flow:       make(map[exchange.Symbol][]flowTick),
		lastReject: make(map[exchange.Symbol]time.Time),
	}
}

func (s *ShortTermReversal) Name() string { return "short_term_reversal" }

// SetLead receives the Yahoo SPY/QQQ RTH lead (same feed as us_session_track).
func (s *ShortTermReversal) SetLead(lead usstock.LeadSnapshot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lead = lead
	s.hasLead = true
	if !lead.SessionOpen {
		s.resetDayLocked("")
		return
	}
	day := etDayKey(lead.At)
	if day != s.dayKey {
		s.resetDayLocked(day)
	}
	mins, ok := usstock.MinutesSinceRTHOpen(lead.At)
	if !ok || mins < 0 || mins > float64(s.cfg.FadeUntilMin) {
		return
	}
	// Phase A: lock open impulse inside the opening window.
	if mins <= float64(s.cfg.OpenWindowMin) && !s.impulseLocked {
		abs := math.Abs(lead.AvgReturnBPS)
		if abs >= s.cfg.ImpulseBPS {
			if lead.AvgReturnBPS > 0 {
				s.impulseDir = 1
			} else {
				s.impulseDir = -1
			}
			s.impulseBPS = abs
			s.impulseLocked = true
			slog.Info("short_term_reversal impulse locked",
				"dir", s.impulseDir, "impulse_bps", fmt.Sprintf("%.1f", abs),
				"mins_since_open", fmt.Sprintf("%.1f", mins))
		}
	}
}

// LatestLead returns the last lead snapshot (tests / helpers).
func (s *ShortTermReversal) LatestLead() (usstock.LeadSnapshot, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lead, s.hasLead
}

func (s *ShortTermReversal) NotifyLoss(symbol exchange.Symbol, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	until := at.Add(time.Duration(s.cfg.LossCooldownSec) * time.Second)
	if until.After(s.coolUntil[symbol]) {
		s.coolUntil[symbol] = until
	}
}

func (s *ShortTermReversal) OnKline(context.Context, exchange.Kline) ([]Signal, error) {
	return nil, nil
}

func (s *ShortTermReversal) OnTick(_ context.Context, t exchange.Tick) ([]Signal, error) {
	qty, _ := parseFloat(t.Qty)
	if qty < 0 {
		qty = 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ft := flowTick{qty: qty, buyAgg: !t.IsBuyerMaker, known: t.AggressorKnown}
	hist := append(s.flow[t.Symbol], ft)
	if len(hist) > s.cfg.FlowWindow*3 {
		hist = hist[len(hist)-s.cfg.FlowWindow*3:]
	}
	s.flow[t.Symbol] = hist
	return nil, nil
}

func (s *ShortTermReversal) OnMark(_ context.Context, m exchange.MarkPrice) ([]Signal, error) {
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
	if s.hasLead && s.lead.SessionOpen {
		day := etDayKey(now)
		if day != s.dayKey {
			s.resetDayLocked(day)
		}
	}

	// Track crypto session extremes while RTH open (for pullback confirm).
	if s.hasLead && s.lead.SessionOpen {
		if hi, ok := s.sessHigh[m.Symbol]; !ok || px > hi {
			s.sessHigh[m.Symbol] = px
		}
		if lo, ok := s.sessLow[m.Symbol]; !ok || px < lo {
			s.sessLow[m.Symbol] = px
		}
	}

	if !s.hasLead || !s.lead.SessionOpen || !s.impulseLocked || s.impulseDir == 0 {
		return nil, nil
	}
	mins, ok := usstock.MinutesSinceRTHOpen(now)
	if !ok || mins < float64(s.cfg.MinFadeAfterMin) || mins > float64(s.cfg.FadeUntilMin) {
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
	// One crypto symbol per day (stack guard; daemon one_symbol_open also applies).
	for sym, done := range s.fired {
		if done && sym != m.Symbol {
			return nil, nil
		}
	}

	leadBPS := s.lead.AvgReturnBPS
	// Lead must retrace toward flat by ReversalFrac of the locked impulse.
	retraceOK := false
	if s.impulseDir > 0 {
		// Long impulse → fade short when lead has given back ≥ ReversalFrac.
		threshold := s.impulseBPS * (1 - s.cfg.ReversalFrac)
		retraceOK = leadBPS <= threshold
	} else {
		threshold := -s.impulseBPS * (1 - s.cfg.ReversalFrac)
		retraceOK = leadBPS >= threshold
	}

	// Crypto mark pullback from session extreme (local ORR proxy).
	pullOK := false
	pullBPS := 0.0
	if s.impulseDir > 0 {
		hi := s.sessHigh[m.Symbol]
		if hi > 0 {
			pullBPS = (hi - px) / hi * 10000
			pullOK = pullBPS >= s.cfg.PullbackBPS
		}
	} else {
		lo := s.sessLow[m.Symbol]
		if lo > 0 {
			pullBPS = (px - lo) / lo * 10000
			pullOK = pullBPS >= s.cfg.PullbackBPS
		}
	}

	buyRatio, flowOK := s.flowConfirmLocked(m.Symbol)
	if !retraceOK || !pullOK {
		reason := ""
		switch {
		case retraceOK && !pullOK:
			reason = fmt.Sprintf("short_term_reversal reject: lead retrace ok (lead=%+.1fbps impulse=%.1f) but crypto pullback %.1fbps < %.1f",
				leadBPS, s.impulseBPS, pullBPS, s.cfg.PullbackBPS)
		case !retraceOK && pullOK:
			reason = fmt.Sprintf("short_term_reversal reject: crypto pullback ok (%.1fbps) but lead not faded (lead=%+.1fbps need retrace frac=%.2f of %.1f)",
				pullBPS, leadBPS, s.cfg.ReversalFrac, s.impulseBPS)
		}
		if reason != "" {
			s.logRejectLocked(m.Symbol, now, reason)
		}
		return nil, nil
	}
	if s.cfg.flowConfirmOn() && !flowOK {
		s.logRejectLocked(m.Symbol, now, fmt.Sprintf(
			"short_term_reversal reject: structure ok but flow confirm fail buy_ratio=%.3f dir=%d",
			buyRatio, s.impulseDir))
		return nil, nil
	}

	// Fade opposite the open impulse.
	side := exchange.SideSell
	if s.impulseDir < 0 {
		side = exchange.SideBuy
	}

	moveFrac := math.Max(BPSToFrac(pullBPS), BPSToFrac(s.impulseBPS*s.cfg.ReversalFrac))
	if moveFrac <= 0 {
		moveFrac = BPSToFrac(s.cfg.PullbackBPS)
	}

	s.fired[m.Symbol] = true
	s.lastFire[m.Symbol] = now

	flowPart := "flow=off"
	if s.cfg.flowConfirmOn() {
		flowPart = fmt.Sprintf("buy_ratio=%.3f", buyRatio)
	}
	reason := fmt.Sprintf(
		"short_term_reversal fade impulse_dir=%d impulse=%.1fbps lead=%+.1fbps pull=%.1fbps mins=%.1f %s → %s",
		s.impulseDir, s.impulseBPS, leadBPS, pullBPS, mins, flowPart, side)

	return []Signal{{
		Symbol:    m.Symbol,
		Side:      side,
		Qty:       s.cfg.Qty,
		Leverage:  s.cfg.Leverage,
		Reason:    reason,
		MoveFrac:  moveFrac,
		MoveKnown: true,
		Horizon:   "15m",
		EventKey:  "str.open_impulse_fade",
	}}, nil
}

func (s *ShortTermReversal) flowConfirmLocked(symbol exchange.Symbol) (buyRatio float64, ok bool) {
	hist := s.flow[symbol]
	if len(hist) < s.cfg.FlowWindow/2 {
		return 0.5, false
	}
	w := hist
	if len(w) > s.cfg.FlowWindow {
		w = w[len(w)-s.cfg.FlowWindow:]
	}
	var buy, sell float64
	var known int
	for _, ft := range w {
		if !ft.known || ft.qty <= 0 {
			continue
		}
		known++
		if ft.buyAgg {
			buy += ft.qty
		} else {
			sell += ft.qty
		}
	}
	total := buy + sell
	if known < s.cfg.FlowWindow/3 || total <= 0 {
		return 0.5, false
	}
	buyRatio = buy / total
	if s.impulseDir > 0 {
		// Fade long impulse → short → want sell aggression (low buy_ratio).
		return buyRatio, buyRatio <= (1 - s.cfg.BuyRatioMin)
	}
	// Fade short impulse → long → want buy aggression.
	return buyRatio, buyRatio >= s.cfg.BuyRatioMin
}

func (s *ShortTermReversal) resetDayLocked(day string) {
	s.dayKey = day
	s.impulseDir = 0
	s.impulseBPS = 0
	s.impulseLocked = false
	s.fired = make(map[exchange.Symbol]bool)
	s.sessHigh = make(map[exchange.Symbol]float64)
	s.sessLow = make(map[exchange.Symbol]float64)
}

func (s *ShortTermReversal) logRejectLocked(symbol exchange.Symbol, now time.Time, msg string) {
	if last, ok := s.lastReject[symbol]; ok && now.Sub(last) < 20*time.Second {
		return
	}
	s.lastReject[symbol] = now
	slog.Info(msg, "strategy", "short_term_reversal", "symbol", string(symbol))
}

func etDayKey(t time.Time) string {
	loc, err := usstock.NewYorkLocation()
	if err != nil {
		loc = time.FixedZone("EST", -5*3600)
	}
	local := t.In(loc)
	return local.Format("2006-01-02")
}

// SeedSessionExtremes injects crypto high/low for tests.
func (s *ShortTermReversal) SeedSessionExtremes(symbol exchange.Symbol, high, low float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessHigh[symbol] = high
	s.sessLow[symbol] = low
}

// SeedFlow injects aggressor samples for tests (buyAgg=true → buy aggressor).
func (s *ShortTermReversal) SeedFlow(symbol exchange.Symbol, buyAggs []bool, qtys []float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]flowTick, 0, len(buyAggs))
	for i, ba := range buyAggs {
		q := 1.0
		if i < len(qtys) {
			q = qtys[i]
		}
		out = append(out, flowTick{qty: q, buyAgg: ba, known: true})
	}
	s.flow[symbol] = out
}

// ForceImpulse locks an impulse for tests (dir +1/-1).
func (s *ShortTermReversal) ForceImpulse(dir int, bps float64, day string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if day == "" {
		day = etDayKey(time.Now())
	}
	s.resetDayLocked(day)
	s.impulseDir = dir
	s.impulseBPS = bps
	s.impulseLocked = true
	s.hasLead = true
}

var _ Strategy = (*ShortTermReversal)(nil)
var _ LossNotifier = (*ShortTermReversal)(nil)
var _ USLeadReceiver = (*ShortTermReversal)(nil)
var _ USLeadReceiver = (*USSessionTrack)(nil)

// USLeadReceiver is implemented by strategies that consume the Yahoo SPY/QQQ lead.
type USLeadReceiver interface {
	SetLead(lead usstock.LeadSnapshot)
}
