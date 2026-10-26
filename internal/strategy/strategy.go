package strategy

import (
	"context"
	"fmt"
	"strings"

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
