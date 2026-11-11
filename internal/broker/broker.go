package broker

import (
	"context"

	"ai-trade/internal/exchange"
)

// Broker is the execution abstraction used by the daemon.
// Strategies never call this directly — they emit signals; the daemon routes via Broker.
//
// PAPER: PaperBroker → local paper engine only.
// LIVE: LiveBroker → paper gates first, then TradingVenue (Binance / Gate / …).
type Broker interface {
	exchange.OrderRouter
	Mode() Mode
	// VenueName is the configured exchange.name ("binance", "gate", …).
	// PAPER still reports the configured venue so ops can see the default target.
	VenueName() string
}

// AccountQuerier is optionally implemented by live brokers for ops / reconcile.
type AccountQuerier interface {
	Positions(ctx context.Context, symbols ...exchange.Symbol) ([]exchange.Position, error)
	Balances(ctx context.Context) (exchange.BalanceSnapshot, error)
}
