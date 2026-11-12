package broker

import (
	"context"

	"ai-trade/internal/exchange"
)

// Broker is the execution abstraction used by the daemon.
// Strategies never call this directly — they emit signals; the daemon routes via Broker.
//
// PAPER: PaperBroker / MultiBroker → local paper engine once (shared ledger).
// LIVE: MultiBroker → paper gates first, then fan-out PlaceMarket to live venues.
type Broker interface {
	exchange.OrderRouter
	Mode() Mode
	// VenueName is the configured venue id(s): "binance" or "binance,gate".
	// PAPER still reports configured venues so ops can see routing targets.
	VenueName() string
}

// AccountQuerier is optionally implemented by live brokers for ops / reconcile.
type AccountQuerier interface {
	Positions(ctx context.Context, symbols ...exchange.Symbol) ([]exchange.Position, error)
	Balances(ctx context.Context) (exchange.BalanceSnapshot, error)
}
