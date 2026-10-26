package strategy

import (
	"context"
	"fmt"
	"math"
	"sync"

	"ai-trade/internal/exchange"
)

// TickMomentumConfig parameterizes short-window aggTrade momentum bursts.
type TickMomentumConfig struct {
	Qty         string
	Leverage    int
	TickWindow  int     // number of recent ticks to compare first→last
	MomentumBPS float64 // absolute move threshold in basis points
}

// TickMomentum fires when the last TickWindow aggTrade prices move ≥ MomentumBPS.
// This is WS tick/aggTrade paper HFT — not co-located exchange HFT.
type TickMomentum struct {
	cfg TickMomentumConfig

	mu     sync.Mutex
	prices map[exchange.Symbol][]float64
	last   map[exchange.Symbol]int // last fired direction: -1/0/+1
}

// NewTickMomentum constructs a tick momentum strategy.
func NewTickMomentum(cfg TickMomentumConfig) *TickMomentum {
	if cfg.Qty == "" {
		cfg.Qty = "0.001"
	}
	if cfg.Leverage <= 0 {
		cfg.Leverage = 100
	}
	if cfg.TickWindow <= 1 {
		cfg.TickWindow = 20
	}
	if cfg.MomentumBPS <= 0 {
		cfg.MomentumBPS = 8
	}
	return &TickMomentum{
		cfg:    cfg,
		prices: make(map[exchange.Symbol][]float64),
		last:   make(map[exchange.Symbol]int),
	}
}

func (s *TickMomentum) Name() string { return "tick_momentum" }

func (s *TickMomentum) OnMark(context.Context, exchange.MarkPrice) ([]Signal, error) {
	return nil, nil
}

func (s *TickMomentum) OnKline(context.Context, exchange.Kline) ([]Signal, error) {
	return nil, nil
}

func (s *TickMomentum) OnTick(_ context.Context, t exchange.Tick) ([]Signal, error) {
	px, err := parseFloat(t.Price)
	if err != nil || px <= 0 {
		return nil, nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	hist := append(s.prices[t.Symbol], px)
	w := s.cfg.TickWindow
	if len(hist) > w*3 {
		hist = hist[len(hist)-w*3:]
	}
	s.prices[t.Symbol] = hist
	if len(hist) < w {
		return nil, nil
	}
	window := hist[len(hist)-w:]
	first, last := window[0], window[len(window)-1]
	if first <= 0 {
		return nil, nil
	}
	bps := (last - first) / first * 10000
	thresh := s.cfg.MomentumBPS
	dir := 0
	if bps >= thresh {
		dir = 1
	} else if bps <= -thresh {
		dir = -1
	} else {
		return nil, nil
	}
	if s.last[t.Symbol] == dir {
		return nil, nil
	}
	s.last[t.Symbol] = dir

	side := exchange.SideBuy
	reason := fmt.Sprintf("tick momentum +%.2f bps over %d ticks last=%.4f", bps, w, last)
	if dir < 0 {
		side = exchange.SideSell
		reason = fmt.Sprintf("tick momentum %.2f bps over %d ticks last=%.4f", bps, w, last)
	}
	return []Signal{{
		Symbol:    t.Symbol,
		Side:      side,
		Qty:       s.cfg.Qty,
		Leverage:  s.cfg.Leverage,
		Reason:    reason,
		MoveFrac:  BPSToFrac(math.Abs(bps)),
		MoveKnown: true,
	}}, nil
}

// SeedTicks injects prices for tests / smoke.
func (s *TickMomentum) SeedTicks(symbol exchange.Symbol, prices []float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prices[symbol] = append([]float64(nil), prices...)
	s.last[symbol] = 0
}

var _ Strategy = (*TickMomentum)(nil)
