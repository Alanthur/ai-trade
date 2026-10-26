package strategy

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"ai-trade/internal/config"
	"ai-trade/internal/exchange"
)

// Signal is a replaceable strategy output.
type Signal struct {
	Symbol     exchange.Symbol
	Side       exchange.Side
	Qty        string
	Leverage   int
	ReduceOnly bool
	Reason     string
}

// Strategy produces optional order intents from market updates.
type Strategy interface {
	Name() string
	OnMark(ctx context.Context, mark exchange.MarkPrice) ([]Signal, error)
	OnKline(ctx context.Context, k exchange.Kline) ([]Signal, error)
}

// Manual is a no-op placeholder; orders come from CLI / smoke, not signals.
type Manual struct{}

func (Manual) Name() string { return "manual" }

func (Manual) OnMark(context.Context, exchange.MarkPrice) ([]Signal, error) {
	return nil, nil
}

func (Manual) OnKline(context.Context, exchange.Kline) ([]Signal, error) {
	return nil, nil
}

// Ensure Manual implements Strategy.
var _ Strategy = Manual{}

// NewFromConfig builds the configured strategy (ma_crossover | manual).
func NewFromConfig(cfg config.StrategyConfig) (Strategy, error) {
	name := strings.ToLower(strings.TrimSpace(cfg.Name))
	switch name {
	case "", "ma_crossover", "ma", "sma":
		return NewMACrossover(MACrossoverConfig{
			Qty:        cfg.Qty,
			Leverage:   cfg.Leverage,
			FastPeriod: cfg.FastPeriod,
			SlowPeriod: cfg.SlowPeriod,
		}), nil
	case "manual":
		return Manual{}, nil
	default:
		return nil, fmt.Errorf("strategy: unknown name %q (want ma_crossover or manual)", cfg.Name)
	}
}

// MACrossoverConfig parameterizes the SMA crossover strategy on closed 1m closes.
type MACrossoverConfig struct {
	Qty        string
	Leverage   int
	FastPeriod int
	SlowPeriod int
}

// MACrossover emits long/short intents when fast SMA crosses slow SMA on closed 1m bars.
type MACrossover struct {
	cfg MACrossoverConfig

	mu      sync.Mutex
	closes  map[exchange.Symbol][]float64
	prevRel map[exchange.Symbol]int // -1 fast<slow, +1 fast>slow, 0 unknown
}

// NewMACrossover constructs an SMA crossover strategy with defaults.
func NewMACrossover(cfg MACrossoverConfig) *MACrossover {
	if cfg.Qty == "" {
		cfg.Qty = "0.001"
	}
	if cfg.Leverage <= 0 {
		cfg.Leverage = 5
	}
	if cfg.FastPeriod <= 0 {
		cfg.FastPeriod = 5
	}
	if cfg.SlowPeriod <= 0 {
		cfg.SlowPeriod = 20
	}
	if cfg.FastPeriod >= cfg.SlowPeriod {
		cfg.SlowPeriod = cfg.FastPeriod + 1
	}
	return &MACrossover{
		cfg:     cfg,
		closes:  make(map[exchange.Symbol][]float64),
		prevRel: make(map[exchange.Symbol]int),
	}
}

func (s *MACrossover) Name() string { return "ma_crossover" }

func (s *MACrossover) OnMark(context.Context, exchange.MarkPrice) ([]Signal, error) {
	return nil, nil
}

func (s *MACrossover) OnKline(_ context.Context, k exchange.Kline) ([]Signal, error) {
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

	s.mu.Lock()
	defer s.mu.Unlock()

	hist := append(s.closes[k.Symbol], closePx)
	need := s.cfg.SlowPeriod
	if len(hist) > need*3 {
		hist = hist[len(hist)-need*3:]
	}
	s.closes[k.Symbol] = hist
	if len(hist) < need {
		return nil, nil
	}

	fast := sma(hist, s.cfg.FastPeriod)
	slow := sma(hist, s.cfg.SlowPeriod)
	rel := 0
	if fast > slow {
		rel = 1
	} else if fast < slow {
		rel = -1
	} else {
		return nil, nil
	}

	prev := s.prevRel[k.Symbol]
	s.prevRel[k.Symbol] = rel
	if prev == 0 || prev == rel {
		return nil, nil
	}

	side := exchange.SideBuy
	reason := fmt.Sprintf("golden cross fast=%.4f slow=%.4f close=%.4f", fast, slow, closePx)
	if rel < 0 {
		side = exchange.SideSell
		reason = fmt.Sprintf("death cross fast=%.4f slow=%.4f close=%.4f", fast, slow, closePx)
	}
	return []Signal{{
		Symbol:   k.Symbol,
		Side:     side,
		Qty:      s.cfg.Qty,
		Leverage: s.cfg.Leverage,
		Reason:   reason,
	}}, nil
}

// SeedCloses injects historical closes (for tests / smoke without waiting for live bars).
func (s *MACrossover) SeedCloses(symbol exchange.Symbol, closes []float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := append([]float64(nil), closes...)
	s.closes[symbol] = cp
	if len(cp) >= s.cfg.SlowPeriod {
		fast := sma(cp, s.cfg.FastPeriod)
		slow := sma(cp, s.cfg.SlowPeriod)
		if fast > slow {
			s.prevRel[symbol] = 1
		} else if fast < slow {
			s.prevRel[symbol] = -1
		}
	}
}

func sma(xs []float64, n int) float64 {
	if n <= 0 || len(xs) < n {
		return 0
	}
	sum := 0.0
	for i := len(xs) - n; i < len(xs); i++ {
		sum += xs[i]
	}
	return sum / float64(n)
}

func parseFloat(s string) (float64, error) {
	var f float64
	_, err := fmt.Sscanf(strings.TrimSpace(s), "%f", &f)
	return f, err
}

// Ensure MACrossover implements Strategy.
var _ Strategy = (*MACrossover)(nil)
