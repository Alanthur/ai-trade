package strategy

import (
	"context"
	"fmt"
	"math"
	"sync"
	"time"

	"ai-trade/internal/exchange"
)

// EMACrossConfig parameterizes fast/slow EMA crossover on closed 1m closes.
type EMACrossConfig struct {
	Qty               string
	Leverage          int
	FastPeriod        int
	SlowPeriod        int
	CooldownSec       int
	LossCooldownSec   int
	Regime            RegimeConfig
	DisableRegimeGate bool
}

// EMACross follows fast/slow EMA crosses (trend-friendly vs SMA pack).
type EMACross struct {
	cfg    EMACrossConfig
	regime *RegimeTracker

	mu        sync.Mutex
	closes    map[exchange.Symbol][]float64
	prevRel   map[exchange.Symbol]int
	lastFire  map[exchange.Symbol]time.Time
	coolUntil map[exchange.Symbol]time.Time
}

// NewEMACross constructs an EMA crossover strategy.
func NewEMACross(cfg EMACrossConfig) *EMACross {
	if cfg.Qty == "" {
		cfg.Qty = "0.001"
	}
	if cfg.Leverage <= 0 {
		cfg.Leverage = 100
	}
	if cfg.FastPeriod <= 0 {
		cfg.FastPeriod = 12
	}
	if cfg.SlowPeriod <= 0 {
		cfg.SlowPeriod = 26
	}
	if cfg.FastPeriod >= cfg.SlowPeriod {
		cfg.SlowPeriod = cfg.FastPeriod + 1
	}
	if cfg.CooldownSec == 0 {
		cfg.CooldownSec = 90
	} else if cfg.CooldownSec < 0 {
		cfg.CooldownSec = 0
	}
	if cfg.LossCooldownSec == 0 {
		cfg.LossCooldownSec = 150
	} else if cfg.LossCooldownSec < 0 {
		cfg.LossCooldownSec = 0
	}
	return &EMACross{
		cfg:       cfg,
		regime:    NewRegimeTracker(cfg.Regime),
		closes:    make(map[exchange.Symbol][]float64),
		prevRel:   make(map[exchange.Symbol]int),
		lastFire:  make(map[exchange.Symbol]time.Time),
		coolUntil: make(map[exchange.Symbol]time.Time),
	}
}

func (s *EMACross) Name() string { return "ema_cross" }

func (s *EMACross) NotifyLoss(symbol exchange.Symbol, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	until := at.Add(time.Duration(s.cfg.LossCooldownSec) * time.Second)
	if until.After(s.coolUntil[symbol]) {
		s.coolUntil[symbol] = until
	}
}

func (s *EMACross) OnTick(context.Context, exchange.Tick) ([]Signal, error) {
	return nil, nil
}

func (s *EMACross) OnMark(_ context.Context, m exchange.MarkPrice) ([]Signal, error) {
	px, err := parseFloat(m.Price)
	if err != nil || px <= 0 {
		return nil, nil
	}
	if !s.cfg.DisableRegimeGate {
		s.regime.ObserveMark(m.Symbol, px)
	}
	return nil, nil
}

func (s *EMACross) OnKline(_ context.Context, k exchange.Kline) ([]Signal, error) {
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
			s.appendClose(k.Symbol, closePx)
			s.mu.Unlock()
			return nil, nil
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	now := k.CloseTime
	if now.IsZero() {
		now = time.Now()
	}
	if until, ok := s.coolUntil[k.Symbol]; ok && now.Before(until) {
		s.appendClose(k.Symbol, closePx)
		return nil, nil
	}
	if last, ok := s.lastFire[k.Symbol]; ok && s.cfg.CooldownSec > 0 {
		if now.Sub(last) < time.Duration(s.cfg.CooldownSec)*time.Second {
			s.appendClose(k.Symbol, closePx)
			return nil, nil
		}
	}

	s.appendClose(k.Symbol, closePx)
	hist := s.closes[k.Symbol]
	if len(hist) < s.cfg.SlowPeriod {
		return nil, nil
	}

	fast := emaLast(hist, s.cfg.FastPeriod)
	slow := emaLast(hist, s.cfg.SlowPeriod)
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
	s.lastFire[k.Symbol] = now

	side := exchange.SideBuy
	eventKey := "ema.golden_cross"
	reason := fmt.Sprintf("ema golden cross fast=%.4f slow=%.4f close=%.4f", fast, slow, closePx)
	if rel < 0 {
		side = exchange.SideSell
		eventKey = "ema.death_cross"
		reason = fmt.Sprintf("ema death cross fast=%.4f slow=%.4f close=%.4f", fast, slow, closePx)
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

func (s *EMACross) appendClose(symbol exchange.Symbol, px float64) {
	capN := s.cfg.SlowPeriod * 3
	hist := append(s.closes[symbol], px)
	if len(hist) > capN {
		hist = hist[len(hist)-capN:]
	}
	s.closes[symbol] = hist
}

func (s *EMACross) SeedCloses(symbol exchange.Symbol, closes []float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := append([]float64(nil), closes...)
	s.closes[symbol] = cp
	delete(s.lastFire, symbol)
	delete(s.coolUntil, symbol)
	if len(cp) >= s.cfg.SlowPeriod {
		fast := emaLast(cp, s.cfg.FastPeriod)
		slow := emaLast(cp, s.cfg.SlowPeriod)
		if fast > slow {
			s.prevRel[symbol] = 1
		} else if fast < slow {
			s.prevRel[symbol] = -1
		} else {
			s.prevRel[symbol] = 0
		}
	} else {
		s.prevRel[symbol] = 0
	}
}

func (s *EMACross) SetDisableRegimeGate(v bool) {
	s.cfg.DisableRegimeGate = v
}

var _ Strategy = (*EMACross)(nil)
var _ LossNotifier = (*EMACross)(nil)
