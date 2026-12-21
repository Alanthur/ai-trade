package strategy

import (
	"context"
	"fmt"
	"math"
	"sync"
	"time"

	"ai-trade/internal/exchange"
)

// RangeBreakoutConfig parameterizes recent high-low breakout on closed 1m bars.
type RangeBreakoutConfig struct {
	ConfirmBreakout   bool
	Qty               string
	Leverage          int
	RangeBars         int     // lookback closed bars for high/low (excluding current)
	BreakoutBPS       float64 // require close beyond range by this many bps
	CooldownSec       int
	LossCooldownSec   int
	Regime            RegimeConfig
	DisableRegimeGate bool
}

type breakoutCandidate struct {
	dir       int
	high, low float64
	at        time.Time
}

// RangeBreakout goes with closes that break the recent N-bar high/low.
// Prefer trend regimes; skip chop (momentum-style edge).
type RangeBreakout struct {
	cfg    RangeBreakoutConfig
	regime *RegimeTracker

	mu        sync.Mutex
	highs     map[exchange.Symbol][]float64
	lows      map[exchange.Symbol][]float64
	closes    map[exchange.Symbol][]float64
	last      map[exchange.Symbol]int
	pending   map[exchange.Symbol]breakoutCandidate
	lastFire  map[exchange.Symbol]time.Time
	coolUntil map[exchange.Symbol]time.Time
}

// NewRangeBreakout constructs a range breakout strategy.
func NewRangeBreakout(cfg RangeBreakoutConfig) *RangeBreakout {
	if cfg.Qty == "" {
		cfg.Qty = "0.001"
	}
	if cfg.Leverage <= 0 {
		cfg.Leverage = 100
	}
	if cfg.RangeBars <= 1 {
		cfg.RangeBars = 20
	}
	if cfg.BreakoutBPS < 0 {
		cfg.BreakoutBPS = 10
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
	return &RangeBreakout{
		cfg:       cfg,
		regime:    NewRegimeTracker(cfg.Regime),
		highs:     make(map[exchange.Symbol][]float64),
		lows:      make(map[exchange.Symbol][]float64),
		closes:    make(map[exchange.Symbol][]float64),
		last:      make(map[exchange.Symbol]int),
		pending:   make(map[exchange.Symbol]breakoutCandidate),
		lastFire:  make(map[exchange.Symbol]time.Time),
		coolUntil: make(map[exchange.Symbol]time.Time),
	}
}

func (s *RangeBreakout) Name() string { return "range_breakout" }

// NotifyLoss extends per-symbol cooldown after a losing close.
func (s *RangeBreakout) NotifyLoss(symbol exchange.Symbol, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	until := at.Add(time.Duration(s.cfg.LossCooldownSec) * time.Second)
	if until.After(s.coolUntil[symbol]) {
		s.coolUntil[symbol] = until
	}
}

func (s *RangeBreakout) OnMark(_ context.Context, m exchange.MarkPrice) ([]Signal, error) {
	px, err := parseFloat(m.Price)
	if err != nil || px <= 0 {
		return nil, nil
	}
	if !s.cfg.DisableRegimeGate {
		s.regime.ObserveMark(m.Symbol, px)
	}
	return nil, nil
}

func (s *RangeBreakout) OnTick(context.Context, exchange.Tick) ([]Signal, error) {
	return nil, nil
}

func (s *RangeBreakout) OnKline(_ context.Context, k exchange.Kline) ([]Signal, error) {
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
			// Still record bars for range, but no signal in chop/unknown.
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

	n := s.cfg.RangeBars
	prevHighs := s.highs[k.Symbol]
	prevLows := s.lows[k.Symbol]

	var sigs []Signal
	if len(prevHighs) >= n && len(prevLows) >= n {
		rh := maxSlice(prevHighs[len(prevHighs)-n:])
		rl := minSlice(prevLows[len(prevLows)-n:])
		if rh > 0 && rl > 0 {
			upThresh := rh * (1 + s.cfg.BreakoutBPS/10000)
			dnThresh := rl * (1 - s.cfg.BreakoutBPS/10000)
			dir := 0
			if c >= upThresh {
				dir = 1
			} else if c <= dnThresh {
				dir = -1
			}
			if s.cfg.ConfirmBreakout {
				prev, ok := s.pending[k.Symbol]
				delete(s.pending, k.Symbol)
				// Confirm against the original range on the next closed bar only.
				if ok && now.Sub(prev.at) == time.Minute &&
					((prev.dir > 0 && c >= prev.high*(1+s.cfg.BreakoutBPS/10000)) ||
						(prev.dir < 0 && c <= prev.low*(1-s.cfg.BreakoutBPS/10000))) {
					dir, rh, rl = prev.dir, prev.high, prev.low
				} else {
					if dir != 0 {
						s.pending[k.Symbol] = breakoutCandidate{dir, rh, rl, now}
					}
					dir = 0
				}
			}
			if dir != 0 && s.last[k.Symbol] != dir {
				s.last[k.Symbol] = dir
				s.lastFire[k.Symbol] = now
				side := exchange.SideBuy
				eventKey := "range.break_high"
				dist := c - rh
				reason := fmt.Sprintf("range breakout high lookback=%d rangeHigh=%.4f close=%.4f regime=trend", n, rh, c)
				if dir < 0 {
					side = exchange.SideSell
					eventKey = "range.break_low"
					dist = rl - c
					reason = fmt.Sprintf("range breakdown lookback=%d rangeLow=%.4f close=%.4f regime=trend", n, rl, c)
				}
				moveFrac := math.Abs(dist) / c
				sigs = []Signal{{
					Symbol:    k.Symbol,
					Side:      side,
					Qty:       s.cfg.Qty,
					Leverage:  s.cfg.Leverage,
					Reason:    reason,
					MoveFrac:  moveFrac,
					MoveKnown: true,
					Horizon:   "1m",
					EventKey:  eventKey,
				}}
			}
		}
	}

	s.appendBar(k.Symbol, h, l, c)
	return sigs, nil
}

func (s *RangeBreakout) appendBar(symbol exchange.Symbol, h, l, c float64) {
	n := s.cfg.RangeBars
	capN := n * 3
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

// SeedBars injects closed bar highs/lows/closes for tests / smoke.
func (s *RangeBreakout) SeedBars(symbol exchange.Symbol, highs, lows, closes []float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.highs[symbol] = append([]float64(nil), highs...)
	s.lows[symbol] = append([]float64(nil), lows...)
	s.closes[symbol] = append([]float64(nil), closes...)
	s.last[symbol] = 0
	delete(s.pending, symbol)
	delete(s.lastFire, symbol)
	delete(s.coolUntil, symbol)
}

// SetDisableRegimeGate is used by tests/smoke.
func (s *RangeBreakout) SetDisableRegimeGate(v bool) {
	s.cfg.DisableRegimeGate = v
}

func maxSlice(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	m := xs[0]
	for _, v := range xs[1:] {
		if v > m {
			m = v
		}
	}
	return m
}

func minSlice(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	m := xs[0]
	for _, v := range xs[1:] {
		if v < m {
			m = v
		}
	}
	return m
}

var _ Strategy = (*RangeBreakout)(nil)
var _ LossNotifier = (*RangeBreakout)(nil)
var _ LossNotifier = (*MeanReversion)(nil)
var _ LossNotifier = (*TickMomentum)(nil)
