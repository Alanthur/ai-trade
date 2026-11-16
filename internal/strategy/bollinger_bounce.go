package strategy

import (
	"context"
	"fmt"
	"math"
	"sync"
	"time"

	"ai-trade/internal/exchange"
)

// BollingerBounceConfig parameterizes outer-band fade on closed 1m closes.
type BollingerBounceConfig struct {
	Qty               string
	Leverage          int
	Period            int
	StdDev            float64
	MinBandwidth      float64 // skip when (upper-lower)/mid below this (e.g. 0.008 = 0.8%)
	CooldownSec       int
	LossCooldownSec   int
	Regime            RegimeConfig
	DisableRegimeGate bool
}

// BollingerBounce fades touches of the outer Bollinger bands; skips squeeze (narrow bandwidth).
type BollingerBounce struct {
	cfg    BollingerBounceConfig
	regime *RegimeTracker

	mu        sync.Mutex
	closes    map[exchange.Symbol][]float64
	last      map[exchange.Symbol]int
	lastFire  map[exchange.Symbol]time.Time
	coolUntil map[exchange.Symbol]time.Time
}

// NewBollingerBounce constructs a Bollinger fade strategy.
func NewBollingerBounce(cfg BollingerBounceConfig) *BollingerBounce {
	if cfg.Qty == "" {
		cfg.Qty = "0.001"
	}
	if cfg.Leverage <= 0 {
		cfg.Leverage = 100
	}
	if cfg.Period <= 1 {
		cfg.Period = 20
	}
	if cfg.StdDev <= 0 {
		cfg.StdDev = 2
	}
	if cfg.MinBandwidth <= 0 {
		cfg.MinBandwidth = 0.006 // ~0.6% band width floor
	}
	if cfg.CooldownSec == 0 {
		cfg.CooldownSec = 120
	} else if cfg.CooldownSec < 0 {
		cfg.CooldownSec = 0
	}
	if cfg.LossCooldownSec == 0 {
		cfg.LossCooldownSec = 240
	} else if cfg.LossCooldownSec < 0 {
		cfg.LossCooldownSec = 0
	}
	return &BollingerBounce{
		cfg:       cfg,
		regime:    NewRegimeTracker(cfg.Regime),
		closes:    make(map[exchange.Symbol][]float64),
		last:      make(map[exchange.Symbol]int),
		lastFire:  make(map[exchange.Symbol]time.Time),
		coolUntil: make(map[exchange.Symbol]time.Time),
	}
}

func (s *BollingerBounce) Name() string { return "bollinger_bounce" }

func (s *BollingerBounce) NotifyLoss(symbol exchange.Symbol, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	until := at.Add(time.Duration(s.cfg.LossCooldownSec) * time.Second)
	if until.After(s.coolUntil[symbol]) {
		s.coolUntil[symbol] = until
	}
}

func (s *BollingerBounce) OnTick(context.Context, exchange.Tick) ([]Signal, error) {
	return nil, nil
}

func (s *BollingerBounce) OnMark(_ context.Context, m exchange.MarkPrice) ([]Signal, error) {
	px, err := parseFloat(m.Price)
	if err != nil || px <= 0 {
		return nil, nil
	}
	if !s.cfg.DisableRegimeGate {
		s.regime.ObserveMark(m.Symbol, px)
	}
	return nil, nil
}

func (s *BollingerBounce) OnKline(_ context.Context, k exchange.Kline) ([]Signal, error) {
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
		if reg == RegimeTrend || reg == RegimeUnknown {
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
	if len(hist) < s.cfg.Period {
		return nil, nil
	}

	mid, upper, lower, bw := bollingerLast(hist, s.cfg.Period, s.cfg.StdDev)
	if mid <= 0 || upper <= lower {
		return nil, nil
	}
	if bw < s.cfg.MinBandwidth {
		s.last[k.Symbol] = 0
		return nil, nil // squeeze — skip
	}

	dir := 0
	var dist float64
	if closePx <= lower {
		dir = 1
		dist = mid - closePx
	} else if closePx >= upper {
		dir = -1
		dist = closePx - mid
	} else {
		s.last[k.Symbol] = 0
		return nil, nil
	}
	if s.last[k.Symbol] == dir {
		return nil, nil
	}
	s.last[k.Symbol] = dir
	s.lastFire[k.Symbol] = now

	side := exchange.SideBuy
	eventKey := "boll.touch_lower_fade"
	reason := fmt.Sprintf("boll bounce long close=%.4f lower=%.4f mid=%.4f bw=%.4f", closePx, lower, mid, bw)
	if dir < 0 {
		side = exchange.SideSell
		eventKey = "boll.touch_upper_fade"
		reason = fmt.Sprintf("boll bounce short close=%.4f upper=%.4f mid=%.4f bw=%.4f", closePx, upper, mid, bw)
	}
	moveFrac := math.Abs(dist) / closePx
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

func (s *BollingerBounce) appendClose(symbol exchange.Symbol, px float64) {
	capN := s.cfg.Period * 3
	hist := append(s.closes[symbol], px)
	if len(hist) > capN {
		hist = hist[len(hist)-capN:]
	}
	s.closes[symbol] = hist
}

func (s *BollingerBounce) SeedCloses(symbol exchange.Symbol, closes []float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closes[symbol] = append([]float64(nil), closes...)
	s.last[symbol] = 0
	delete(s.lastFire, symbol)
	delete(s.coolUntil, symbol)
}

func (s *BollingerBounce) SetDisableRegimeGate(v bool) {
	s.cfg.DisableRegimeGate = v
}

var _ Strategy = (*BollingerBounce)(nil)
var _ LossNotifier = (*BollingerBounce)(nil)
