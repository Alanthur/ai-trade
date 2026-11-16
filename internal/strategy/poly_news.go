package strategy

import (
	"context"
	"fmt"
	"sync"

	"ai-trade/internal/exchange"
	"ai-trade/internal/strategy/steering"
)

// PolyNewsConfig parameterizes the news+Polymarket alignment paper strategy.
type PolyNewsConfig struct {
	Qty      string
	Leverage int
}

// PolyNews opens/flips paper perps when steering says news + Polymarket are aligned.
// It does not place Polymarket orders — only Binance-perp paper via the daemon router.
type PolyNews struct {
	cfg PolyNewsConfig

	mu     sync.Mutex
	dec    steering.Decision
	hasDec bool
	fired  map[exchange.Symbol]steering.Bias
}

// NewPolyNews constructs the strategy.
func NewPolyNews(cfg PolyNewsConfig) *PolyNews {
	if cfg.Qty == "" {
		cfg.Qty = "0.001"
	}
	if cfg.Leverage <= 0 {
		cfg.Leverage = 100
	}
	return &PolyNews{
		cfg:   cfg,
		fired: make(map[exchange.Symbol]steering.Bias),
	}
}

func (s *PolyNews) Name() string { return "poly_news" }

// SetDecision is called by the daemon after each steering refresh.
func (s *PolyNews) SetDecision(d steering.Decision) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dec = d
	s.hasDec = true
}

func (s *PolyNews) OnKline(context.Context, exchange.Kline) ([]Signal, error) {
	return nil, nil
}

func (s *PolyNews) OnTick(context.Context, exchange.Tick) ([]Signal, error) {
	return nil, nil
}

func (s *PolyNews) OnMark(_ context.Context, m exchange.MarkPrice) ([]Signal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.hasDec || !s.dec.Aligned {
		return nil, nil
	}
	if !s.dec.Enabled["poly_news"] {
		return nil, nil
	}
	bias := s.dec.Bias
	if bias != steering.BiasLong && bias != steering.BiasShort {
		return nil, nil
	}
	if prev, ok := s.fired[m.Symbol]; ok && prev == bias {
		return nil, nil
	}
	side := exchange.SideBuy
	if bias == steering.BiasShort {
		side = exchange.SideSell
	}
	s.fired[m.Symbol] = bias
	reason := fmt.Sprintf("poly_news aligned %s news=%.2f poly_yes=%.2f",
		bias, s.dec.NewsScore, s.dec.PolyYesAvg)
	if len(s.dec.Reasons) > 0 {
		reason += " (" + s.dec.Reasons[0] + ")"
	}
	// No intrinsic price-move metric; daemon uses paper.min_edge_bps as proxy for the open gate.
	return []Signal{{
		Symbol:    m.Symbol,
		Side:      side,
		Qty:       s.cfg.Qty,
		Leverage:  s.cfg.Leverage,
		Reason:    reason,
		MoveKnown: false,
		Horizon:   "event",
		EventKey:  "poly.news_poly_aligned",
	}}, nil
}

var _ Strategy = (*PolyNews)(nil)
