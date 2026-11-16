package strategy

import (
	"context"
	"fmt"
	"math"
	"sync"
	"time"

	"ai-trade/internal/exchange"
)

// RSIReversionConfig parameterizes RSI oversold/overbought fade on closed 1m bars.
type RSIReversionConfig struct {
	Qty               string
	Leverage          int
	RSIPeriod         int
	Oversold          float64 // buy when RSI <= this (default 30)
	Overbought        float64 // sell when RSI >= this (default 70)
	SlowMAPeriod      int     // 0 = no trend filter; else require close vs SMA align
	UseSlowMAFilter   bool
	CooldownSec       int
	LossCooldownSec   int
	Regime            RegimeConfig
	DisableRegimeGate bool
}

// RSIReversion fades RSI extremes (BBGO / classic RSI MR style). Prefer chop regimes.
type RSIReversion struct {
	cfg    RSIReversionConfig
	regime *RegimeTracker

	mu        sync.Mutex
	closes    map[exchange.Symbol][]float64
	last      map[exchange.Symbol]int
	lastFire  map[exchange.Symbol]time.Time
	coolUntil map[exchange.Symbol]time.Time
}

// NewRSIReversion constructs an RSI mean-reversion strategy.
func NewRSIReversion(cfg RSIReversionConfig) *RSIReversion {
	if cfg.Qty == "" {
		cfg.Qty = "0.001"
	}
	if cfg.Leverage <= 0 {
		cfg.Leverage = 100
	}
	if cfg.RSIPeriod <= 1 {
		cfg.RSIPeriod = 14
	}
	if cfg.Oversold <= 0 {
		cfg.Oversold = 30
	}
	if cfg.Overbought <= 0 {
		cfg.Overbought = 70
	}
	if cfg.Overbought <= cfg.Oversold {
		cfg.Overbought = cfg.Oversold + 40
	}
	if cfg.SlowMAPeriod < 0 {
		cfg.SlowMAPeriod = 0
	}
	if cfg.UseSlowMAFilter && cfg.SlowMAPeriod <= 0 {
		cfg.SlowMAPeriod = 50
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
	return &RSIReversion{
		cfg:       cfg,
		regime:    NewRegimeTracker(cfg.Regime),
		closes:    make(map[exchange.Symbol][]float64),
		last:      make(map[exchange.Symbol]int),
		lastFire:  make(map[exchange.Symbol]time.Time),
		coolUntil: make(map[exchange.Symbol]time.Time),
	}
}

func (s *RSIReversion) Name() string { return "rsi_reversion" }

func (s *RSIReversion) NotifyLoss(symbol exchange.Symbol, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	until := at.Add(time.Duration(s.cfg.LossCooldownSec) * time.Second)
	if until.After(s.coolUntil[symbol]) {
		s.coolUntil[symbol] = until
	}
}

func (s *RSIReversion) OnTick(context.Context, exchange.Tick) ([]Signal, error) {
	return nil, nil
}

func (s *RSIReversion) OnMark(_ context.Context, m exchange.MarkPrice) ([]Signal, error) {
	px, err := parseFloat(m.Price)
	if err != nil || px <= 0 {
		return nil, nil
	}
	if !s.cfg.DisableRegimeGate {
		s.regime.ObserveMark(m.Symbol, px)
	}
	return nil, nil
}

func (s *RSIReversion) OnKline(_ context.Context, k exchange.Kline) ([]Signal, error) {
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
	need := s.cfg.RSIPeriod + 1
	if s.cfg.UseSlowMAFilter && s.cfg.SlowMAPeriod+1 > need {
		need = s.cfg.SlowMAPeriod + 1
	}
	if len(hist) < need {
		return nil, nil
	}

	rsi := rsiWilder(hist, s.cfg.RSIPeriod)
	dir := 0
	if rsi <= s.cfg.Oversold {
		dir = 1
	} else if rsi >= s.cfg.Overbought {
		dir = -1
	} else {
		s.last[k.Symbol] = 0
		return nil, nil
	}

	if s.cfg.UseSlowMAFilter && s.cfg.SlowMAPeriod > 0 {
		slow := sma(hist, s.cfg.SlowMAPeriod)
		// Optional filter: only long when price not deep below slow MA (avoid catching knives in trends).
		if dir > 0 && closePx < slow*0.995 {
			return nil, nil
		}
		if dir < 0 && closePx > slow*1.005 {
			return nil, nil
		}
	}

	if s.last[k.Symbol] == dir {
		return nil, nil
	}
	s.last[k.Symbol] = dir
	s.lastFire[k.Symbol] = now

	side := exchange.SideBuy
	eventKey := "rsi.extreme_oversold"
	dev := s.cfg.Oversold - rsi
	reason := fmt.Sprintf("rsi reversion long rsi=%.2f oversold=%.0f close=%.4f", rsi, s.cfg.Oversold, closePx)
	if dir < 0 {
		side = exchange.SideSell
		eventKey = "rsi.extreme_overbought"
		dev = rsi - s.cfg.Overbought
		reason = fmt.Sprintf("rsi reversion short rsi=%.2f overbought=%.0f close=%.4f", rsi, s.cfg.Overbought, closePx)
	}
	// Map RSI extremity beyond threshold into a fractional move proxy (~bps scale).
	moveFrac := math.Abs(dev) / 10000
	if moveFrac < 0.0005 {
		moveFrac = 0.0005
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

func (s *RSIReversion) appendClose(symbol exchange.Symbol, px float64) {
	need := s.cfg.RSIPeriod + 1
	if s.cfg.SlowMAPeriod+1 > need {
		need = s.cfg.SlowMAPeriod + 1
	}
	capN := need * 3
	hist := append(s.closes[symbol], px)
	if len(hist) > capN {
		hist = hist[len(hist)-capN:]
	}
	s.closes[symbol] = hist
}

// SeedCloses injects closes for tests.
func (s *RSIReversion) SeedCloses(symbol exchange.Symbol, closes []float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closes[symbol] = append([]float64(nil), closes...)
	s.last[symbol] = 0
	delete(s.lastFire, symbol)
	delete(s.coolUntil, symbol)
}

func (s *RSIReversion) SetDisableRegimeGate(v bool) {
	s.cfg.DisableRegimeGate = v
}

var _ Strategy = (*RSIReversion)(nil)
var _ LossNotifier = (*RSIReversion)(nil)
