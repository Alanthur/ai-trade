package strategy

import (
	"context"
	"fmt"
	"strings"

	"ai-trade/internal/exchange"
)

// Signal is a replaceable strategy output.
type Signal struct {
	// RiskScale is the final soft risk discount, independent of strategy sizing priors.
	// Zero means no discount.
	RiskScale     float64
	NotionalScale float64
	Symbol        exchange.Symbol
	Side          exchange.Side
	Qty           string
	Leverage      int
	ReduceOnly    bool
	// ForceClose bypasses paper min_close_abs for mandatory time stops (e.g. Sunday evening).
	// Still subject to min_hold unless the position is already aged past it.
	ForceClose bool
	Reason     string
	// MoveFrac is the absolute detected price move as a fraction of price
	// (e.g. 12 bps → 0.0012). Used with mark*qty to form move_usdt for the open gate.
	MoveFrac float64
	// MoveKnown is false when the strategy has no price-move metric (e.g. poly_news);
	// the daemon then proxies with paper.min_edge_bps.
	MoveKnown bool
	// Horizon is the trigger timeframe/horizon for THIS signal event (not a static
	// strategy attribute). Examples: "tick", "1m", "5m", "15m", "1h", "4h", "1d", "event".
	// Empty → daemon fills from execution.direction_gate.strategy_horizons / default.
	// Same strategy can emit different horizons (e.g. MACD 5m reverse vs 4h reverse).
	Horizon string
	// EventKey identifies the firing event type for scoring catalogs
	// (e.g. "macd.cross.4h", "donchian.breakout.1m"). Empty → derived as
	// "<strategy>/<horizon>". Align with docs/scorable-signal-events-*.md when present.
	EventKey string
	// PatternQuality is an optional [0,1+] quality multiplier for THIS event
	// (pattern clarity / confirmation). 0 or unset → treat as 1.0 in the score provider.
	PatternQuality float64
}

// MoveUSDT returns |moveFrac| * mark * qty (USDT notional of the detected move).
func MoveUSDT(moveFrac, mark, qty float64) float64 {
	if mark <= 0 || qty <= 0 {
		return 0
	}
	if moveFrac < 0 {
		moveFrac = -moveFrac
	}
	return moveFrac * mark * qty
}

// BPSToFrac converts absolute basis points to a price fraction.
func BPSToFrac(bps float64) float64 {
	if bps < 0 {
		bps = -bps
	}
	return bps / 10000
}

// Strategy produces optional order intents from market updates.
// Short-horizon paper strategies may use mark, closed 1m kline, and/or aggTrade ticks.
type Strategy interface {
	Name() string
	OnMark(ctx context.Context, mark exchange.MarkPrice) ([]Signal, error)
	OnKline(ctx context.Context, k exchange.Kline) ([]Signal, error)
	OnTick(ctx context.Context, t exchange.Tick) ([]Signal, error)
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

func (Manual) OnTick(context.Context, exchange.Tick) ([]Signal, error) {
	return nil, nil
}

// Ensure Manual implements Strategy.
var _ Strategy = Manual{}

func parseFloat(s string) (float64, error) {
	var f float64
	_, err := fmt.Sscanf(strings.TrimSpace(s), "%f", &f)
	return f, err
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
