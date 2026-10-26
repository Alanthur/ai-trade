package strategy

import (
	"context"
	"fmt"
	"math"
	"sync"

	"ai-trade/internal/exchange"
)

// RangeBreakoutConfig parameterizes recent high-low breakout on closed 1m bars.
type RangeBreakoutConfig struct {
	Qty         string
	Leverage    int
	RangeBars   int     // lookback closed bars for high/low (excluding current)
	BreakoutBPS float64 // require close beyond range by this many bps
}

// RangeBreakout goes with closes that break the recent N-bar high/low.
type RangeBreakout struct {
	cfg RangeBreakoutConfig

	mu     sync.Mutex
	highs  map[exchange.Symbol][]float64
	lows   map[exchange.Symbol][]float64
	closes map[exchange.Symbol][]float64
	last   map[exchange.Symbol]int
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
		cfg.RangeBars = 15
	}
	if cfg.BreakoutBPS < 0 {
		cfg.BreakoutBPS = 5
	}
	return &RangeBreakout{
		cfg:    cfg,
		highs:  make(map[exchange.Symbol][]float64),
		lows:   make(map[exchange.Symbol][]float64),
		closes: make(map[exchange.Symbol][]float64),
		last:   make(map[exchange.Symbol]int),
	}
}

func (s *RangeBreakout) Name() string { return "range_breakout" }

func (s *RangeBreakout) OnMark(context.Context, exchange.MarkPrice) ([]Signal, error) {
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

	s.mu.Lock()
	defer s.mu.Unlock()

	n := s.cfg.RangeBars
	capN := n * 3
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
			if dir != 0 && s.last[k.Symbol] != dir {
				s.last[k.Symbol] = dir
				side := exchange.SideBuy
				// Breakout distance in price units → fraction of close.
				dist := c - rh
				reason := fmt.Sprintf("range breakout high lookback=%d rangeHigh=%.4f close=%.4f", n, rh, c)
				if dir < 0 {
					side = exchange.SideSell
					dist = rl - c
					reason = fmt.Sprintf("range breakdown lookback=%d rangeLow=%.4f close=%.4f", n, rl, c)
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
				}}
			}
		}
	}

	highs := append(s.highs[k.Symbol], h)
	lows := append(s.lows[k.Symbol], l)
	closes := append(s.closes[k.Symbol], c)
	if len(highs) > capN {
		highs = highs[len(highs)-capN:]
		lows = lows[len(lows)-capN:]
		closes = closes[len(closes)-capN:]
	}
	s.highs[k.Symbol] = highs
	s.lows[k.Symbol] = lows
	s.closes[k.Symbol] = closes
	return sigs, nil
}

// SeedBars injects closed bar highs/lows/closes for tests / smoke.
func (s *RangeBreakout) SeedBars(symbol exchange.Symbol, highs, lows, closes []float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.highs[symbol] = append([]float64(nil), highs...)
	s.lows[symbol] = append([]float64(nil), lows...)
	s.closes[symbol] = append([]float64(nil), closes...)
	s.last[symbol] = 0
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
