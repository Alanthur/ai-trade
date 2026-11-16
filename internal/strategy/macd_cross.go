package strategy

import (
	"context"
	"fmt"
	"math"
	"sync"
	"time"

	"ai-trade/internal/exchange"
)

// MACDCrossConfig parameterizes MACD line/signal cross with optional zero-line preference.
type MACDCrossConfig struct {
	Qty               string
	Leverage          int
	FastPeriod        int
	SlowPeriod        int
	SignalPeriod      int
	RequireZeroSide   bool // prefer long crosses above 0 / short below 0
	CooldownSec       int
	LossCooldownSec   int
	Regime            RegimeConfig
	DisableRegimeGate bool
}

// MACDCross follows MACD/signal crosses (amirphl / classic MACD style). Prefer trend.
type MACDCross struct {
	cfg    MACDCrossConfig
	regime *RegimeTracker

	mu        sync.Mutex
	closes    map[exchange.Symbol][]float64
	prevHist  map[exchange.Symbol]int // sign of hist
	lastFire  map[exchange.Symbol]time.Time
	coolUntil map[exchange.Symbol]time.Time
}

// NewMACDCross constructs a MACD crossover strategy.
func NewMACDCross(cfg MACDCrossConfig) *MACDCross {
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
	if cfg.SignalPeriod <= 0 {
		cfg.SignalPeriod = 9
	}
	if cfg.FastPeriod >= cfg.SlowPeriod {
		cfg.SlowPeriod = cfg.FastPeriod + 1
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
	return &MACDCross{
		cfg:       cfg,
		regime:    NewRegimeTracker(cfg.Regime),
		closes:    make(map[exchange.Symbol][]float64),
		prevHist:  make(map[exchange.Symbol]int),
		lastFire:  make(map[exchange.Symbol]time.Time),
		coolUntil: make(map[exchange.Symbol]time.Time),
	}
}

func (s *MACDCross) Name() string { return "macd_cross" }

func (s *MACDCross) NotifyLoss(symbol exchange.Symbol, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	until := at.Add(time.Duration(s.cfg.LossCooldownSec) * time.Second)
	if until.After(s.coolUntil[symbol]) {
		s.coolUntil[symbol] = until
	}
}

func (s *MACDCross) OnTick(context.Context, exchange.Tick) ([]Signal, error) {
	return nil, nil
}

func (s *MACDCross) OnMark(_ context.Context, m exchange.MarkPrice) ([]Signal, error) {
	px, err := parseFloat(m.Price)
	if err != nil || px <= 0 {
		return nil, nil
	}
	if !s.cfg.DisableRegimeGate {
		s.regime.ObserveMark(m.Symbol, px)
	}
	return nil, nil
}

func (s *MACDCross) OnKline(_ context.Context, k exchange.Kline) ([]Signal, error) {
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
	need := s.cfg.SlowPeriod + s.cfg.SignalPeriod
	if len(hist) < need {
		return nil, nil
	}

	macd, sig, histogram := macdLast(hist, s.cfg.FastPeriod, s.cfg.SlowPeriod, s.cfg.SignalPeriod)
	rel := 0
	if histogram > 0 {
		rel = 1
	} else if histogram < 0 {
		rel = -1
	} else {
		return nil, nil
	}

	prev := s.prevHist[k.Symbol]
	s.prevHist[k.Symbol] = rel
	if prev == 0 || prev == rel {
		return nil, nil
	}

	// Zero-line preference: golden cross preferred when MACD >= 0; death when MACD <= 0.
	if s.cfg.RequireZeroSide {
		if rel > 0 && macd < 0 {
			return nil, nil
		}
		if rel < 0 && macd > 0 {
			return nil, nil
		}
	}

	s.lastFire[k.Symbol] = now
	side := exchange.SideBuy
	eventKey := "macd.golden_cross"
	reason := fmt.Sprintf("macd golden cross macd=%.6f signal=%.6f hist=%.6f close=%.4f", macd, sig, histogram, closePx)
	if rel < 0 {
		side = exchange.SideSell
		eventKey = "macd.death_cross"
		reason = fmt.Sprintf("macd death cross macd=%.6f signal=%.6f hist=%.6f close=%.4f", macd, sig, histogram, closePx)
	}
	moveFrac := 0.0
	if closePx > 0 {
		moveFrac = math.Abs(macd-sig) / closePx
		if moveFrac < 1e-6 {
			moveFrac = math.Abs(histogram) / closePx
		}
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
		Horizon:   horizon, // event TF — same MACD can later emit 5m vs 4h with different scores
		EventKey:  eventKey,
	}}, nil
}

func (s *MACDCross) appendClose(symbol exchange.Symbol, px float64) {
	need := s.cfg.SlowPeriod + s.cfg.SignalPeriod
	capN := need * 3
	hist := append(s.closes[symbol], px)
	if len(hist) > capN {
		hist = hist[len(hist)-capN:]
	}
	s.closes[symbol] = hist
}

func (s *MACDCross) SeedCloses(symbol exchange.Symbol, closes []float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := append([]float64(nil), closes...)
	s.closes[symbol] = cp
	delete(s.lastFire, symbol)
	delete(s.coolUntil, symbol)
	need := s.cfg.SlowPeriod + s.cfg.SignalPeriod
	if len(cp) >= need {
		_, _, h := macdLast(cp, s.cfg.FastPeriod, s.cfg.SlowPeriod, s.cfg.SignalPeriod)
		if h > 0 {
			s.prevHist[symbol] = 1
		} else if h < 0 {
			s.prevHist[symbol] = -1
		} else {
			s.prevHist[symbol] = 0
		}
	} else {
		s.prevHist[symbol] = 0
	}
}

func (s *MACDCross) SetDisableRegimeGate(v bool) {
	s.cfg.DisableRegimeGate = v
}

var _ Strategy = (*MACDCross)(nil)
var _ LossNotifier = (*MACDCross)(nil)
