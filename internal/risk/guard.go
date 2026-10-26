package risk

import (
	"fmt"

	"ai-trade/internal/exchange"

	"github.com/shopspring/decimal"
)

// Config holds hard risk limits for Phase 1.
type Config struct {
	// MaxDrawdownPct is the peak-relative drawdown threshold (e.g. 20 means 20%).
	MaxDrawdownPct decimal.Decimal
	// MaxLeverage is the hard leverage cap.
	MaxLeverage int
	// WarnDrawdownPct optional soft warning (default 12); not blocking.
	WarnDrawdownPct decimal.Decimal
}

// Default returns plan defaults: 20% DD, 100x leverage, 12% warn.
func Default() Config {
	return Config{
		MaxDrawdownPct:  decimal.NewFromInt(20),
		MaxLeverage:     100,
		WarnDrawdownPct: decimal.NewFromInt(12),
	}
}

// Guard enforces drawdown and leverage on the open path.
type Guard struct {
	cfg Config
}

// NewGuard constructs a risk guard.
func NewGuard(cfg Config) *Guard {
	if cfg.MaxDrawdownPct.IsZero() {
		cfg.MaxDrawdownPct = decimal.NewFromInt(20)
	}
	if cfg.MaxLeverage <= 0 {
		cfg.MaxLeverage = 100
	}
	if cfg.WarnDrawdownPct.IsZero() {
		cfg.WarnDrawdownPct = decimal.NewFromInt(12)
	}
	return &Guard{cfg: cfg}
}

// Config returns a copy of the guard config.
func (g *Guard) Config() Config { return g.cfg }

// DrawdownPct computes (peak - equity) / peak * 100.
func DrawdownPct(equity, peak decimal.Decimal) decimal.Decimal {
	if peak.LessThanOrEqual(decimal.Zero) {
		return decimal.Zero
	}
	if equity.GreaterThanOrEqual(peak) {
		return decimal.Zero
	}
	return peak.Sub(equity).Div(peak).Mul(decimal.NewFromInt(100))
}

// AllowOpen blocks new opens when drawdown >= max or leverage exceeds cap.
// Reduce/close paths should not call this.
func (g *Guard) AllowOpen(equity, peakEquity decimal.Decimal, leverage int, symbol exchange.Symbol) error {
	if leverage <= 0 {
		return fmt.Errorf("risk: leverage must be >= 1")
	}
	if leverage > g.cfg.MaxLeverage {
		return fmt.Errorf("risk: leverage %d exceeds max %dx", leverage, g.cfg.MaxLeverage)
	}
	dd := DrawdownPct(equity, peakEquity)
	if dd.GreaterThanOrEqual(g.cfg.MaxDrawdownPct) {
		return fmt.Errorf("risk: drawdown %s%% >= max %s%% — new opens blocked (symbol=%s)",
			dd.StringFixed(2), g.cfg.MaxDrawdownPct.StringFixed(0), symbol)
	}
	return nil
}

// IsWarning reports whether drawdown is in the soft-warn band.
func (g *Guard) IsWarning(equity, peakEquity decimal.Decimal) bool {
	dd := DrawdownPct(equity, peakEquity)
	return dd.GreaterThanOrEqual(g.cfg.WarnDrawdownPct) && dd.LessThan(g.cfg.MaxDrawdownPct)
}
