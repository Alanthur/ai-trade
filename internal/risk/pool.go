package risk

import (
	"fmt"
	"sync"

	"ai-trade/internal/exchange"

	"github.com/shopspring/decimal"
)

// EquityPeakSource reports live equity and peak for one paper book.
type EquityPeakSource interface {
	Equity() decimal.Decimal
	Peak() decimal.Decimal
}

// PoolGuard enforces global drawdown + leverage across multiple paper books.
// AllowOpen ignores the caller's local equity/peak and uses the summed pool.
type PoolGuard struct {
	cfg Config

	mu       sync.Mutex
	sources  []namedSource
	poolPeak decimal.Decimal
}

type namedSource struct {
	id  string
	src EquityPeakSource
}

// NewPoolGuard constructs a multi-book risk guard.
func NewPoolGuard(cfg Config) *PoolGuard {
	if cfg.MaxDrawdownPct.IsZero() {
		cfg.MaxDrawdownPct = decimal.NewFromInt(20)
	}
	if cfg.MaxLeverage <= 0 {
		cfg.MaxLeverage = 100
	}
	if cfg.WarnDrawdownPct.IsZero() {
		cfg.WarnDrawdownPct = decimal.NewFromInt(12)
	}
	return &PoolGuard{cfg: cfg}
}

// Config returns a copy of the guard config.
func (g *PoolGuard) Config() Config { return g.cfg }

// Add registers a paper book for pool equity aggregation.
func (g *PoolGuard) Add(id string, src EquityPeakSource) {
	if src == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sources = append(g.sources, namedSource{id: id, src: src})
	eq, _ := g.sumLocked()
	if eq.GreaterThan(g.poolPeak) {
		g.poolPeak = eq
	}
}

// AllowOpen blocks new opens when pool drawdown >= max or leverage exceeds cap.
func (g *PoolGuard) AllowOpen(_equity, _peakEquity decimal.Decimal, leverage int, symbol exchange.Symbol) error {
	if leverage <= 0 {
		return fmt.Errorf("risk: leverage must be >= 1")
	}
	if leverage > g.cfg.MaxLeverage {
		return fmt.Errorf("risk: leverage %d exceeds max %dx", leverage, g.cfg.MaxLeverage)
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	eq, _ := g.sumLocked()
	if eq.GreaterThan(g.poolPeak) {
		g.poolPeak = eq
	}
	dd := DrawdownPct(eq, g.poolPeak)
	if dd.GreaterThanOrEqual(g.cfg.MaxDrawdownPct) {
		return fmt.Errorf("risk: pool drawdown %s%% >= max %s%% — new opens blocked (symbol=%s)",
			dd.StringFixed(2), g.cfg.MaxDrawdownPct.StringFixed(0), symbol)
	}
	return nil
}

// PoolEquity returns summed equity across registered books.
func (g *PoolGuard) PoolEquity() decimal.Decimal {
	g.mu.Lock()
	defer g.mu.Unlock()
	eq, _ := g.sumLocked()
	return eq
}

// PoolPeak returns the tracked pool peak equity.
func (g *PoolGuard) PoolPeak() decimal.Decimal {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.poolPeak
}

func (g *PoolGuard) sumLocked() (equity, sumPeaks decimal.Decimal) {
	equity = decimal.Zero
	sumPeaks = decimal.Zero
	for _, s := range g.sources {
		equity = equity.Add(s.src.Equity())
		sumPeaks = sumPeaks.Add(s.src.Peak())
	}
	return equity, sumPeaks
}
