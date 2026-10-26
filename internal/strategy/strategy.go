package strategy

import (
	"context"

	"ai-trade/internal/exchange"
)

// Signal is a replaceable strategy output (Phase 1 placeholder).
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
}

// Manual is a no-op placeholder; orders come from CLI / smoke, not signals.
type Manual struct{}

func (Manual) Name() string { return "manual" }

func (Manual) OnMark(context.Context, exchange.MarkPrice) ([]Signal, error) {
	return nil, nil
}

// Ensure Manual implements Strategy.
var _ Strategy = Manual{}
