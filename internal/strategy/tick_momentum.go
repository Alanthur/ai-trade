package strategy

import (
	"context"
	"fmt"
	"math"
	"sync"
	"time"

	"ai-trade/internal/exchange"
)

// TickMomentumConfig parameterizes short-window aggTrade momentum bursts.
type TickMomentumConfig struct {
	Qty             string
	Leverage        int
	TickWindow      int     // number of recent ticks to compare first→last
	MomentumBPS     float64 // absolute move threshold in basis points
	CooldownSec     int     // min seconds between fires per symbol; 0→default 60; <0 disables
	LossCooldownSec int
	// Regime: momentum prefers trend; disabled in chop.
	Regime            RegimeConfig
	DisableRegimeGate bool
}

// TickMomentum fires when the last TickWindow aggTrade prices move ≥ MomentumBPS.
// This is WS tick/aggTrade paper HFT — not co-located exchange HFT.
// Regime gate: skip in chop (dual-MA flat); allow in trend.
type TickMomentum struct {
	cfg    TickMomentumConfig
	regime *RegimeTracker

	mu        sync.Mutex
	prices    map[exchange.Symbol][]float64
	last      map[exchange.Symbol]int // last fired direction: -1/0/+1
	lastFire  map[exchange.Symbol]time.Time
	coolUntil map[exchange.Symbol]time.Time
	// lastMark keeps a recent mark for regime updates between ticks.
	lastMark map[exchange.Symbol]float64
}

// NewTickMomentum constructs a tick momentum strategy.
func NewTickMomentum(cfg TickMomentumConfig) *TickMomentum {
	if cfg.Qty == "" {
		cfg.Qty = "0.001"
	}
	if cfg.Leverage <= 0 {
		cfg.Leverage = 100
	}
	if cfg.TickWindow <= 1 {
		cfg.TickWindow = 24
	}
	if cfg.MomentumBPS <= 0 {
		cfg.MomentumBPS = 14
	}
	if cfg.CooldownSec == 0 {
		cfg.CooldownSec = 60
	} else if cfg.CooldownSec < 0 {
		cfg.CooldownSec = 0
	}
	if cfg.LossCooldownSec == 0 {
		cfg.LossCooldownSec = 120
	} else if cfg.LossCooldownSec < 0 {
		cfg.LossCooldownSec = 0
	}
	return &TickMomentum{
		cfg:       cfg,
		regime:    NewRegimeTracker(cfg.Regime),
		prices:    make(map[exchange.Symbol][]float64),
		last:      make(map[exchange.Symbol]int),
		lastFire:  make(map[exchange.Symbol]time.Time),
		coolUntil: make(map[exchange.Symbol]time.Time),
		lastMark:  make(map[exchange.Symbol]float64),
	}
}

func (s *TickMomentum) Name() string { return "tick_momentum" }

// NotifyLoss extends per-symbol cooldown after a losing close.
func (s *TickMomentum) NotifyLoss(symbol exchange.Symbol, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	until := at.Add(time.Duration(s.cfg.LossCooldownSec) * time.Second)
	if until.After(s.coolUntil[symbol]) {
		s.coolUntil[symbol] = until
	}
}

func (s *TickMomentum) OnMark(_ context.Context, m exchange.MarkPrice) ([]Signal, error) {
	px, err := parseFloat(m.Price)
	if err != nil || px <= 0 {
		return nil, nil
	}
	s.mu.Lock()
	s.lastMark[m.Symbol] = px
	s.mu.Unlock()
	if !s.cfg.DisableRegimeGate {
		s.regime.ObserveMark(m.Symbol, px)
	}
	return nil, nil
}

func (s *TickMomentum) OnKline(context.Context, exchange.Kline) ([]Signal, error) {
	return nil, nil
}

func (s *TickMomentum) OnTick(_ context.Context, t exchange.Tick) ([]Signal, error) {
	px, err := parseFloat(t.Price)
	if err != nil || px <= 0 {
		return nil, nil
	}

	if !s.cfg.DisableRegimeGate {
		reg := s.regime.Current(t.Symbol)
		if reg == RegimeUnknown {
			// Fall back to observing tick price for warm-up.
			reg = s.regime.ObserveMark(t.Symbol, px)
		}
		if reg != RegimeTrend {
			return nil, nil
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	now := t.EventTime
	if now.IsZero() {
		now = time.Now()
	}
	// Keep the rolling window fresh while entries are cooling down.
	hist := append(s.prices[t.Symbol], px)
	w := s.cfg.TickWindow
	if len(hist) > w*3 {
		hist = hist[len(hist)-w*3:]
	}
	s.prices[t.Symbol] = hist
	if until, ok := s.coolUntil[t.Symbol]; ok && now.Before(until) {
		return nil, nil
	}
	if last, ok := s.lastFire[t.Symbol]; ok && s.cfg.CooldownSec > 0 {
		if now.Sub(last) < time.Duration(s.cfg.CooldownSec)*time.Second {
			return nil, nil
		}
	}

	if len(hist) < w {
		return nil, nil
	}
	window := hist[len(hist)-w:]
	first, last := window[0], window[len(window)-1]
	if first <= 0 {
		return nil, nil
	}
	bps := (last - first) / first * 10000
	thresh := s.cfg.MomentumBPS
	dir := 0
	if bps >= thresh {
		dir = 1
	} else if bps <= -thresh {
		dir = -1
	} else {
		return nil, nil
	}
	if s.last[t.Symbol] == dir {
		return nil, nil
	}
	s.last[t.Symbol] = dir
	s.lastFire[t.Symbol] = now

	side := exchange.SideBuy
	eventKey := "tick.momentum_burst_up"
	reason := fmt.Sprintf("tick momentum +%.2f bps over %d ticks last=%.4f regime=trend", bps, w, last)
	if dir < 0 {
		side = exchange.SideSell
		eventKey = "tick.momentum_burst_down"
		reason = fmt.Sprintf("tick momentum %.2f bps over %d ticks last=%.4f regime=trend", bps, w, last)
	}
	return []Signal{{
		Symbol:    t.Symbol,
		Side:      side,
		Qty:       s.cfg.Qty,
		Leverage:  s.cfg.Leverage,
		Reason:    reason,
		MoveFrac:  BPSToFrac(math.Abs(bps)),
		MoveKnown: true,
		Horizon:   "tick",
		EventKey:  eventKey,
	}}, nil
}

// SeedTicks injects prices for tests / smoke.
func (s *TickMomentum) SeedTicks(symbol exchange.Symbol, prices []float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prices[symbol] = append([]float64(nil), prices...)
	s.last[symbol] = 0
	delete(s.lastFire, symbol)
	delete(s.coolUntil, symbol)
}

// SetDisableRegimeGate is used by tests/smoke to bypass the chop gate.
func (s *TickMomentum) SetDisableRegimeGate(v bool) {
	s.cfg.DisableRegimeGate = v
}

var _ Strategy = (*TickMomentum)(nil)
