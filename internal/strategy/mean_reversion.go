package strategy

import (
	"context"
	"fmt"
	"math"
	"sync"

	"ai-trade/internal/exchange"
)

// MeanReversionConfig parameterizes short-window mark mean reversion.
type MeanReversionConfig struct {
	Qty          string
	Leverage     int
	MarkWindow   int     // rolling mark samples
	ReversionBPS float64 // deviation from SMA to fade (bps)
}

// MeanReversion fades short-lived mark excursions vs a rolling SMA.
type MeanReversion struct {
	cfg MeanReversionConfig

	mu     sync.Mutex
	marks  map[exchange.Symbol][]float64
	last   map[exchange.Symbol]int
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
		cfg.MarkWindow = 30
	}
	if cfg.ReversionBPS <= 0 {
		cfg.ReversionBPS = 12
	}
	return &MeanReversion{
		cfg:   cfg,
		marks: make(map[exchange.Symbol][]float64),
		last:  make(map[exchange.Symbol]int),
	}
}

func (s *MeanReversion) Name() string { return "mean_reversion" }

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

	s.mu.Lock()
	defer s.mu.Unlock()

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

	side := exchange.SideBuy
	reason := fmt.Sprintf("mean revert long mark=%.4f mean=%.4f dev=%.2f bps", px, mean, bps)
	if dir < 0 {
		side = exchange.SideSell
		reason = fmt.Sprintf("mean revert short mark=%.4f mean=%.4f dev=%.2f bps", px, mean, bps)
	}
	return []Signal{{
		Symbol:    m.Symbol,
		Side:      side,
		Qty:       s.cfg.Qty,
		Leverage:  s.cfg.Leverage,
		Reason:    reason,
		MoveFrac:  BPSToFrac(math.Abs(bps)),
		MoveKnown: true,
	}}, nil
}

// SeedMarks injects mark history for tests / smoke.
func (s *MeanReversion) SeedMarks(symbol exchange.Symbol, marks []float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.marks[symbol] = append([]float64(nil), marks...)
	s.last[symbol] = 0
}

var _ Strategy = (*MeanReversion)(nil)
