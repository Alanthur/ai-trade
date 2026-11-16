package strategy

import (
	"context"
	"fmt"
	"math"
	"sync"
	"time"

	"ai-trade/internal/exchange"
)

// MeanReversionConfig parameterizes short-window mark mean reversion.
type MeanReversionConfig struct {
	Qty          string
	Leverage     int
	MarkWindow   int     // rolling mark samples
	ReversionBPS float64 // deviation from SMA to fade (bps)
	// CooldownSec minimum seconds between fires per symbol (0 = off).
	CooldownSec int
	// LossCooldownSec extra cooldown after a losing close (set via NotifyLoss).
	LossCooldownSec int
	// Regime gates MR to chop; disable in strong trend (literature: MR fails in trends).
	Regime RegimeConfig
	// DisableRegimeGate skips trend/chop filtering (tests / smoke).
	DisableRegimeGate bool
}

// MeanReversion fades short-lived mark excursions vs a rolling SMA.
// Only armed in chop regimes when the dual-MA gate is enabled.
type MeanReversion struct {
	cfg     MeanReversionConfig
	regime  *RegimeTracker

	mu       sync.Mutex
	marks    map[exchange.Symbol][]float64
	last     map[exchange.Symbol]int
	lastFire map[exchange.Symbol]time.Time
	coolUntil map[exchange.Symbol]time.Time
}

// NewMeanReversion constructs a mark mean-reversion strategy.
func NewMeanReversion(cfg MeanReversionConfig) *MeanReversion {
	if cfg.Qty == "" {
		cfg.Qty = "0.001"
	}
	if cfg.Leverage <= 0 {
		cfg.Leverage = 100
	}
	if cfg.MarkWindow <= 1 {
		cfg.MarkWindow = 40
	}
	if cfg.ReversionBPS <= 0 {
		cfg.ReversionBPS = 20
	}
	if cfg.CooldownSec == 0 {
		cfg.CooldownSec = 90 // default anti-overtrade pause
	} else if cfg.CooldownSec < 0 {
		cfg.CooldownSec = 0 // explicit disable
	}
	if cfg.LossCooldownSec == 0 {
		cfg.LossCooldownSec = 180
	} else if cfg.LossCooldownSec < 0 {
		cfg.LossCooldownSec = 0
	}
	return &MeanReversion{
		cfg:       cfg,
		regime:    NewRegimeTracker(cfg.Regime),
		marks:     make(map[exchange.Symbol][]float64),
		last:      make(map[exchange.Symbol]int),
		lastFire:  make(map[exchange.Symbol]time.Time),
		coolUntil: make(map[exchange.Symbol]time.Time),
	}
}

func (s *MeanReversion) Name() string { return "mean_reversion" }

// NotifyLoss extends per-symbol cooldown after a losing close (daemon hook).
func (s *MeanReversion) NotifyLoss(symbol exchange.Symbol, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	until := at.Add(time.Duration(s.cfg.LossCooldownSec) * time.Second)
	if until.After(s.coolUntil[symbol]) {
		s.coolUntil[symbol] = until
	}
}

func (s *MeanReversion) OnKline(context.Context, exchange.Kline) ([]Signal, error) {
	return nil, nil
}

func (s *MeanReversion) OnTick(context.Context, exchange.Tick) ([]Signal, error) {
	return nil, nil
}

func (s *MeanReversion) OnMark(_ context.Context, m exchange.MarkPrice) ([]Signal, error) {
	px, err := parseFloat(m.Price)
	if err != nil || px <= 0 {
		return nil, nil
	}

	reg := RegimeUnknown
	if !s.cfg.DisableRegimeGate {
		reg = s.regime.ObserveMark(m.Symbol, px)
		if reg == RegimeTrend {
			return nil, nil
		}
		if reg == RegimeUnknown {
			// Warm-up: stay flat to avoid fee bleed before regime is known.
			return nil, nil
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	now := m.EventTime
	if now.IsZero() {
		now = time.Now()
	}
	if until, ok := s.coolUntil[m.Symbol]; ok && now.Before(until) {
		return nil, nil
	}
	if last, ok := s.lastFire[m.Symbol]; ok && s.cfg.CooldownSec > 0 {
		if now.Sub(last) < time.Duration(s.cfg.CooldownSec)*time.Second {
			return nil, nil
		}
	}

	w := s.cfg.MarkWindow
	hist := append(s.marks[m.Symbol], px)
	if len(hist) > w*3 {
		hist = hist[len(hist)-w*3:]
	}
	s.marks[m.Symbol] = hist
	if len(hist) < w {
		return nil, nil
	}
	mean := sma(hist, w)
	if mean <= 0 {
		return nil, nil
	}
	bps := (px - mean) / mean * 10000
	thresh := s.cfg.ReversionBPS
	dir := 0
	// Price stretched high → fade short; stretched low → fade long.
	if bps >= thresh {
		dir = -1
	} else if bps <= -thresh {
		dir = 1
	} else {
		// Near mean: clear last fire so a new stretch can signal again.
		s.last[m.Symbol] = 0
		return nil, nil
	}
	if s.last[m.Symbol] == dir {
		return nil, nil
	}
	s.last[m.Symbol] = dir
	s.lastFire[m.Symbol] = now

	side := exchange.SideBuy
	eventKey := "mr.mark_stretch_long"
	reason := fmt.Sprintf("mean revert long mark=%.4f mean=%.4f dev=%.2f bps regime=%s", px, mean, bps, reg)
	if dir < 0 {
		side = exchange.SideSell
		eventKey = "mr.mark_stretch_short"
		reason = fmt.Sprintf("mean revert short mark=%.4f mean=%.4f dev=%.2f bps regime=%s", px, mean, bps, reg)
	}
	return []Signal{{
		Symbol:    m.Symbol,
		Side:      side,
		Qty:       s.cfg.Qty,
		Leverage:  s.cfg.Leverage,
		Reason:    reason,
		MoveFrac:  BPSToFrac(math.Abs(bps)),
		MoveKnown: true,
		Horizon:   "1m",
		EventKey:  eventKey,
	}}, nil
}

// SeedMarks injects mark history for tests / smoke.
func (s *MeanReversion) SeedMarks(symbol exchange.Symbol, marks []float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.marks[symbol] = append([]float64(nil), marks...)
	s.last[symbol] = 0
	delete(s.lastFire, symbol)
	delete(s.coolUntil, symbol)
	if s.regime != nil {
		s.regime.SeedMarks(symbol, marks)
	}
}

// SetDisableRegimeGate is used by tests/smoke to bypass the trend gate.
func (s *MeanReversion) SetDisableRegimeGate(v bool) {
	s.cfg.DisableRegimeGate = v
}

var _ Strategy = (*MeanReversion)(nil)
