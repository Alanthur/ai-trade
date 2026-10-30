package risk

import (
	"errors"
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

// PoolDrawdownError is returned when the aggregated pool drawdown breaches max.
type PoolDrawdownError struct {
	DrawdownPct decimal.Decimal
	MaxPct      decimal.Decimal
	Symbol      exchange.Symbol
}

func (e *PoolDrawdownError) Error() string {
	return fmt.Sprintf("risk: pool drawdown %s%% >= max %s%% — new opens blocked (symbol=%s)",
		e.DrawdownPct.StringFixed(2), e.MaxPct.StringFixed(0), e.Symbol)
}

// IsPoolDrawdown reports whether err is (or wraps) a pool drawdown block.
func IsPoolDrawdown(err error) bool {
	var e *PoolDrawdownError
	return errors.As(err, &e)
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
		return &PoolDrawdownError{
			DrawdownPct: dd,
			MaxPct:      g.cfg.MaxDrawdownPct,
			Symbol:      symbol,
		}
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

// PoolDrawdownPct returns current pool drawdown vs tracked peak (0–100 scale).
func (g *PoolGuard) PoolDrawdownPct() decimal.Decimal {
	g.mu.Lock()
	defer g.mu.Unlock()
	eq, _ := g.sumLocked()
	if eq.GreaterThan(g.poolPeak) {
		g.poolPeak = eq
	}
	return DrawdownPct(eq, g.poolPeak)
}

// Breached reports whether pool drawdown is currently >= max.
func (g *PoolGuard) Breached() bool {
	return g.PoolDrawdownPct().GreaterThanOrEqual(g.cfg.MaxDrawdownPct)
}

// RecalibratePeak raises poolPeak to max(current equity sum, sum of book peaks).
// Call after restoring ledgers from disk so DD state survives process restart.
func (g *PoolGuard) RecalibratePeak() {
	g.mu.Lock()
	defer g.mu.Unlock()
	eq, peaks := g.sumLocked()
	if eq.GreaterThan(g.poolPeak) {
		g.poolPeak = eq
	}
	if peaks.GreaterThan(g.poolPeak) {
		g.poolPeak = peaks
	}
}

// ResetPeak sets the pool peak to the current equity sum (call after paper auto-reset).
func (g *PoolGuard) ResetPeak() {
	g.mu.Lock()
	defer g.mu.Unlock()
	eq, _ := g.sumLocked()
	g.poolPeak = eq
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
