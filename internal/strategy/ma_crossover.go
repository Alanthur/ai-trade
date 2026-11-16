package strategy

import (
	"context"
	"fmt"
	"math"
	"sync"

	"ai-trade/internal/exchange"
)

// MACrossoverConfig parameterizes the SMA crossover strategy on closed 1m closes.
type MACrossoverConfig struct {
	Qty               string
	Leverage          int
	FastPeriod        int
	SlowPeriod        int
	Regime            RegimeConfig
	DisableRegimeGate bool
}

// MACrossover emits long/short intents when fast SMA crosses slow SMA on closed 1m bars.
// Prefer trend regimes (skip chop/unknown) to avoid fee-heavy whipsaw crosses.
type MACrossover struct {
	cfg    MACrossoverConfig
	regime *RegimeTracker

	mu      sync.Mutex
	closes  map[exchange.Symbol][]float64
	prevRel map[exchange.Symbol]int // -1 fast<slow, +1 fast>slow, 0 unknown
}

// NewMACrossover constructs an SMA crossover strategy with defaults.
func NewMACrossover(cfg MACrossoverConfig) *MACrossover {
	if cfg.Qty == "" {
		cfg.Qty = "0.001"
	}
	if cfg.Leverage <= 0 {
		cfg.Leverage = 100
	}
	if cfg.FastPeriod <= 0 {
		cfg.FastPeriod = 5
	}
	if cfg.SlowPeriod <= 0 {
		cfg.SlowPeriod = 20
	}
	if cfg.FastPeriod >= cfg.SlowPeriod {
		cfg.SlowPeriod = cfg.FastPeriod + 1
	}
	return &MACrossover{
		cfg:     cfg,
		regime:  NewRegimeTracker(cfg.Regime),
		closes:  make(map[exchange.Symbol][]float64),
		prevRel: make(map[exchange.Symbol]int),
	}
}

func (s *MACrossover) Name() string { return "ma_crossover" }

func (s *MACrossover) OnMark(_ context.Context, m exchange.MarkPrice) ([]Signal, error) {
	px, err := parseFloat(m.Price)
	if err != nil || px <= 0 {
		return nil, nil
	}
	if !s.cfg.DisableRegimeGate {
		s.regime.ObserveMark(m.Symbol, px)
	}
	return nil, nil
}

func (s *MACrossover) OnTick(context.Context, exchange.Tick) ([]Signal, error) {
	return nil, nil
}

func (s *MACrossover) OnKline(_ context.Context, k exchange.Kline) ([]Signal, error) {
	if !k.Closed {
		return nil, nil
	}
	if k.Interval != "" && k.Interval != exchange.Interval1m {
		return nil, nil
	}
	closePx, err := parseFloat(k.Close)
	if err != nil || closePx <= 0 {
		return nil, nil
	}

	if !s.cfg.DisableRegimeGate {
		reg := s.regime.ObserveMark(k.Symbol, closePx)
		if reg != RegimeTrend {
			s.mu.Lock()
			hist := append(s.closes[k.Symbol], closePx)
			need := s.cfg.SlowPeriod
			if len(hist) > need*3 {
				hist = hist[len(hist)-need*3:]
			}
			s.closes[k.Symbol] = hist
			if len(hist) >= need {
				fast := sma(hist, s.cfg.FastPeriod)
				slow := sma(hist, s.cfg.SlowPeriod)
				if fast > slow {
					s.prevRel[k.Symbol] = 1
				} else if fast < slow {
					s.prevRel[k.Symbol] = -1
				}
			}
			s.mu.Unlock()
			return nil, nil
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	hist := append(s.closes[k.Symbol], closePx)
	need := s.cfg.SlowPeriod
	if len(hist) > need*3 {
		hist = hist[len(hist)-need*3:]
	}
	s.closes[k.Symbol] = hist
	if len(hist) < need {
		return nil, nil
	}

	fast := sma(hist, s.cfg.FastPeriod)
	slow := sma(hist, s.cfg.SlowPeriod)
	rel := 0
	if fast > slow {
		rel = 1
	} else if fast < slow {
		rel = -1
	} else {
		return nil, nil
	}

	prev := s.prevRel[k.Symbol]
	s.prevRel[k.Symbol] = rel
	if prev == 0 || prev == rel {
		return nil, nil
	}

	side := exchange.SideBuy
	eventKey := "ma.golden_cross"
	reason := fmt.Sprintf("golden cross fast=%.4f slow=%.4f close=%.4f regime=trend", fast, slow, closePx)
	if rel < 0 {
		side = exchange.SideSell
		eventKey = "ma.death_cross"
		reason = fmt.Sprintf("death cross fast=%.4f slow=%.4f close=%.4f regime=trend", fast, slow, closePx)
	}
	mid := (fast + slow) / 2
	moveFrac := 0.0
	if mid > 0 {
		moveFrac = math.Abs(fast-slow) / mid
	}
	return []Signal{{
		Symbol:    k.Symbol,
		Side:      side,
		Qty:       s.cfg.Qty,
		Leverage:  s.cfg.Leverage,
		Reason:    reason,
		MoveFrac:  moveFrac,
		MoveKnown: true,
		Horizon:   "1m",
		EventKey:  eventKey,
	}}, nil
}

// SeedCloses injects historical closes (for tests / smoke without waiting for live bars).
func (s *MACrossover) SeedCloses(symbol exchange.Symbol, closes []float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := append([]float64(nil), closes...)
	s.closes[symbol] = cp
	if len(cp) >= s.cfg.SlowPeriod {
		fast := sma(cp, s.cfg.FastPeriod)
		slow := sma(cp, s.cfg.SlowPeriod)
		if fast > slow {
			s.prevRel[symbol] = 1
		} else if fast < slow {
			s.prevRel[symbol] = -1
		}
	}
}

// SetDisableRegimeGate is used by tests/smoke.
func (s *MACrossover) SetDisableRegimeGate(v bool) {
	s.cfg.DisableRegimeGate = v
}

// Ensure MACrossover implements Strategy.
var _ Strategy = (*MACrossover)(nil)
