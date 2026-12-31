package strategy

import (
	"context"
	"fmt"
	"math"
	"sync"
	"time"

	"ai-trade/internal/exchange"
)

// SuperTrendConfig parameterizes SuperTrend flip-follow on closed 1m OHLC.
type SuperTrendConfig struct {
	Qty               string
	Leverage          int
	ATRPeriod         int
	Multiplier        float64
	CooldownSec       int
	LossCooldownSec   int
	Regime            RegimeConfig
	DisableRegimeGate bool
}

// SuperTrend follows direction flips of the SuperTrend line (cinar / TradingView style).
type SuperTrend struct {
	cfg    SuperTrendConfig
	regime *RegimeTracker

	mu        sync.Mutex
	highs     map[exchange.Symbol][]float64
	lows      map[exchange.Symbol][]float64
	closes    map[exchange.Symbol][]float64
	prevDir   map[exchange.Symbol]int
	lastFire  map[exchange.Symbol]time.Time
	coolUntil map[exchange.Symbol]time.Time
}

// NewSuperTrend constructs a SuperTrend follow strategy.
func NewSuperTrend(cfg SuperTrendConfig) *SuperTrend {
	if cfg.Qty == "" {
		cfg.Qty = "0.001"
	}
	if cfg.Leverage <= 0 {
		cfg.Leverage = 100
	}
	if cfg.ATRPeriod <= 1 {
		cfg.ATRPeriod = 10
	}
	if cfg.Multiplier <= 0 {
		cfg.Multiplier = 3
	}
	if cfg.CooldownSec == 0 {
		cfg.CooldownSec = 120
	} else if cfg.CooldownSec < 0 {
		cfg.CooldownSec = 0
	}
	if cfg.LossCooldownSec == 0 {
		cfg.LossCooldownSec = 180
	} else if cfg.LossCooldownSec < 0 {
		cfg.LossCooldownSec = 0
	}
	return &SuperTrend{
		cfg:       cfg,
		regime:    NewRegimeTracker(cfg.Regime),
		highs:     make(map[exchange.Symbol][]float64),
		lows:      make(map[exchange.Symbol][]float64),
		closes:    make(map[exchange.Symbol][]float64),
		prevDir:   make(map[exchange.Symbol]int),
		lastFire:  make(map[exchange.Symbol]time.Time),
		coolUntil: make(map[exchange.Symbol]time.Time),
	}
}

func (s *SuperTrend) Name() string { return "supertrend" }

// ClosedTrend includes bars seen during cooldown. The last emitted direction
// alone cannot detect a reversal while a delayed entry is waiting.
func (s *SuperTrend) ClosedTrend(sym exchange.Symbol) (line float64, direction int, atr float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h, l, c := s.highs[sym], s.lows[sym], s.closes[sym]
	line, direction = supertrendLast(h, l, c, s.cfg.ATRPeriod, s.cfg.Multiplier)
	return line, direction, atrWilderLast(h, l, c, s.cfg.ATRPeriod)
}

func (s *SuperTrend) NotifyLoss(symbol exchange.Symbol, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	until := at.Add(time.Duration(s.cfg.LossCooldownSec) * time.Second)
	if until.After(s.coolUntil[symbol]) {
		s.coolUntil[symbol] = until
	}
}

func (s *SuperTrend) OnTick(context.Context, exchange.Tick) ([]Signal, error) {
	return nil, nil
}

func (s *SuperTrend) OnMark(_ context.Context, m exchange.MarkPrice) ([]Signal, error) {
	px, err := parseFloat(m.Price)
	if err != nil || px <= 0 {
		return nil, nil
	}
	if !s.cfg.DisableRegimeGate {
		s.regime.ObserveMark(m.Symbol, px)
	}
	return nil, nil
}

func (s *SuperTrend) OnKline(_ context.Context, k exchange.Kline) ([]Signal, error) {
	if !k.Closed {
		return nil, nil
	}
	if k.Interval != "" && k.Interval != exchange.Interval1m {
		return nil, nil
	}
	h, errH := parseFloat(k.High)
	l, errL := parseFloat(k.Low)
	c, errC := parseFloat(k.Close)
	if errH != nil || errL != nil || errC != nil || c <= 0 {
		return nil, nil
	}
	if h <= 0 {
		h = c
	}
	if l <= 0 {
		l = c
	}

	if !s.cfg.DisableRegimeGate {
		reg := s.regime.ObserveMark(k.Symbol, c)
		if reg != RegimeTrend {
			s.mu.Lock()
			s.appendBar(k.Symbol, h, l, c)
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
		s.appendBar(k.Symbol, h, l, c)
		return nil, nil
	}
	if last, ok := s.lastFire[k.Symbol]; ok && s.cfg.CooldownSec > 0 {
		if now.Sub(last) < time.Duration(s.cfg.CooldownSec)*time.Second {
			s.appendBar(k.Symbol, h, l, c)
			return nil, nil
		}
	}

	s.appendBar(k.Symbol, h, l, c)
	highs := s.highs[k.Symbol]
	lows := s.lows[k.Symbol]
	closes := s.closes[k.Symbol]
	need := s.cfg.ATRPeriod + 2
	if len(closes) < need {
		return nil, nil
	}

	st, dir := supertrendLast(highs, lows, closes, s.cfg.ATRPeriod, s.cfg.Multiplier)
	if dir == 0 {
		return nil, nil
	}
	prev := s.prevDir[k.Symbol]
	s.prevDir[k.Symbol] = dir
	if prev == 0 || prev == dir {
		return nil, nil
	}
	s.lastFire[k.Symbol] = now

	side := exchange.SideBuy
	eventKey := "supertrend.flip_long"
	reason := fmt.Sprintf("supertrend flip long st=%.4f close=%.4f atrPeriod=%d mult=%.1f", st, c, s.cfg.ATRPeriod, s.cfg.Multiplier)
	if dir < 0 {
		side = exchange.SideSell
		eventKey = "supertrend.flip_short"
		reason = fmt.Sprintf("supertrend flip short st=%.4f close=%.4f atrPeriod=%d mult=%.1f", st, c, s.cfg.ATRPeriod, s.cfg.Multiplier)
	}
	moveFrac := 0.0
	if c > 0 && st > 0 {
		moveFrac = math.Abs(c-st) / c
	}
	if moveFrac < 0.0003 {
		moveFrac = 0.0003
	}
	horizon := "1m"
	if k.Interval != "" {
		horizon = string(k.Interval)
	}
	return []Signal{{
		Symbol:    k.Symbol,
		Side:      side,
		Qty:       s.cfg.Qty,
		Leverage:  s.cfg.Leverage,
		Reason:    reason,
		MoveFrac:  moveFrac,
		MoveKnown: true,
		Horizon:   horizon,
		EventKey:  eventKey,
	}}, nil
}

func (s *SuperTrend) appendBar(symbol exchange.Symbol, h, l, c float64) {
	capN := (s.cfg.ATRPeriod + 2) * 4
	highs := append(s.highs[symbol], h)
	lows := append(s.lows[symbol], l)
	closes := append(s.closes[symbol], c)
	if len(highs) > capN {
		highs = highs[len(highs)-capN:]
		lows = lows[len(lows)-capN:]
		closes = closes[len(closes)-capN:]
	}
	s.highs[symbol] = highs
	s.lows[symbol] = lows
	s.closes[symbol] = closes
}

func (s *SuperTrend) SeedBars(symbol exchange.Symbol, highs, lows, closes []float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.highs[symbol] = append([]float64(nil), highs...)
	s.lows[symbol] = append([]float64(nil), lows...)
	s.closes[symbol] = append([]float64(nil), closes...)
	delete(s.lastFire, symbol)
	delete(s.coolUntil, symbol)
	need := s.cfg.ATRPeriod + 2
	if len(closes) >= need {
		_, dir := supertrendLast(s.highs[symbol], s.lows[symbol], s.closes[symbol], s.cfg.ATRPeriod, s.cfg.Multiplier)
		s.prevDir[symbol] = dir
	} else {
		s.prevDir[symbol] = 0
	}
}

func (s *SuperTrend) SetDisableRegimeGate(v bool) {
	s.cfg.DisableRegimeGate = v
}

var _ Strategy = (*SuperTrend)(nil)
var _ LossNotifier = (*SuperTrend)(nil)
