package strategy

import (
	"context"
	"fmt"
	"math"
	"sync"
	"time"

	"ai-trade/internal/exchange"
)

// DonchianBreakoutConfig parameterizes Donchian channel breakout on closed 1m bars.
type DonchianBreakoutConfig struct {
	Qty               string
	Leverage          int
	Period            int // channel lookback excluding current bar
	BreakoutBPS       float64
	CooldownSec       int
	LossCooldownSec   int
	Regime            RegimeConfig
	DisableRegimeGate bool
}

// DonchianBreakout goes with closes beyond the prior N-bar high/low (trend-preferring).
type DonchianBreakout struct {
	cfg    DonchianBreakoutConfig
	regime *RegimeTracker

	mu        sync.Mutex
	highs     map[exchange.Symbol][]float64
	lows      map[exchange.Symbol][]float64
	closes    map[exchange.Symbol][]float64
	last      map[exchange.Symbol]int
	lastFire  map[exchange.Symbol]time.Time
	coolUntil map[exchange.Symbol]time.Time
}

// NewDonchianBreakout constructs a Donchian breakout strategy.
func NewDonchianBreakout(cfg DonchianBreakoutConfig) *DonchianBreakout {
	if cfg.Qty == "" {
		cfg.Qty = "0.001"
	}
	if cfg.Leverage <= 0 {
		cfg.Leverage = 100
	}
	if cfg.Period <= 1 {
		cfg.Period = 20
	}
	if cfg.BreakoutBPS < 0 {
		cfg.BreakoutBPS = 5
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
	return &DonchianBreakout{
		cfg:       cfg,
		regime:    NewRegimeTracker(cfg.Regime),
		highs:     make(map[exchange.Symbol][]float64),
		lows:      make(map[exchange.Symbol][]float64),
		closes:    make(map[exchange.Symbol][]float64),
		last:      make(map[exchange.Symbol]int),
		lastFire:  make(map[exchange.Symbol]time.Time),
		coolUntil: make(map[exchange.Symbol]time.Time),
	}
}

func (s *DonchianBreakout) Name() string { return "donchian_breakout" }

func (s *DonchianBreakout) NotifyLoss(symbol exchange.Symbol, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	until := at.Add(time.Duration(s.cfg.LossCooldownSec) * time.Second)
	if until.After(s.coolUntil[symbol]) {
		s.coolUntil[symbol] = until
	}
}

func (s *DonchianBreakout) OnTick(context.Context, exchange.Tick) ([]Signal, error) {
	return nil, nil
}

func (s *DonchianBreakout) OnMark(_ context.Context, m exchange.MarkPrice) ([]Signal, error) {
	px, err := parseFloat(m.Price)
	if err != nil || px <= 0 {
		return nil, nil
	}
	if !s.cfg.DisableRegimeGate {
		s.regime.ObserveMark(m.Symbol, px)
	}
	return nil, nil
}

func (s *DonchianBreakout) OnKline(_ context.Context, k exchange.Kline) ([]Signal, error) {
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

	n := s.cfg.Period
	prevHighs := s.highs[k.Symbol]
	prevLows := s.lows[k.Symbol]

	var sigs []Signal
	if len(prevHighs) >= n && len(prevLows) >= n {
		chHi, chLo := donchianLast(prevHighs[len(prevHighs)-n:], prevLows[len(prevLows)-n:], n)
		if chHi > 0 && chLo > 0 {
			upThresh := chHi * (1 + s.cfg.BreakoutBPS/10000)
			dnThresh := chLo * (1 - s.cfg.BreakoutBPS/10000)
			dir := 0
			if c >= upThresh {
				dir = 1
			} else if c <= dnThresh {
				dir = -1
			}
			if dir != 0 && s.last[k.Symbol] != dir {
				s.last[k.Symbol] = dir
				s.lastFire[k.Symbol] = now
				side := exchange.SideBuy
				eventKey := "donchian.break_high"
				dist := c - chHi
				reason := fmt.Sprintf("donchian breakout high period=%d hi=%.4f close=%.4f regime=trend", n, chHi, c)
				if dir < 0 {
					side = exchange.SideSell
					eventKey = "donchian.break_low"
					dist = chLo - c
					reason = fmt.Sprintf("donchian breakdown period=%d lo=%.4f close=%.4f regime=trend", n, chLo, c)
				}
				sigs = []Signal{{
					Symbol:    k.Symbol,
					Side:      side,
					Qty:       s.cfg.Qty,
					Leverage:  s.cfg.Leverage,
					Reason:    reason,
					MoveFrac:  math.Abs(dist) / c,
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

func (s *DonchianBreakout) appendBar(symbol exchange.Symbol, h, l, c float64) {
	capN := s.cfg.Period * 3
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

func (s *DonchianBreakout) SeedBars(symbol exchange.Symbol, highs, lows, closes []float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.highs[symbol] = append([]float64(nil), highs...)
	s.lows[symbol] = append([]float64(nil), lows...)
	s.closes[symbol] = append([]float64(nil), closes...)
	s.last[symbol] = 0
	delete(s.lastFire, symbol)
	delete(s.coolUntil, symbol)
}

func (s *DonchianBreakout) SetDisableRegimeGate(v bool) {
	s.cfg.DisableRegimeGate = v
}

var _ Strategy = (*DonchianBreakout)(nil)
var _ LossNotifier = (*DonchianBreakout)(nil)
