package exchange

import "context"

// MarketDataFeed subscribes to and delivers normalized market data.
// Implementations live under exchange/<venue> (Phase 1: binance only).
type MarketDataFeed interface {
	// SubscribeMarkPrice streams mark prices for the given symbols until ctx is done.
	SubscribeMarkPrice(ctx context.Context, symbols []Symbol, out chan<- MarkPrice) error
	// SubscribeKline streams klines for symbols at the given interval.
	SubscribeKline(ctx context.Context, symbols []Symbol, interval KlineInterval, out chan<- Kline) error
	// SubscribeTick optionally streams trades / book ticks (may be a no-op stub).
	SubscribeTick(ctx context.Context, symbols []Symbol, out chan<- Tick) error
	// Close releases underlying connections.
	Close() error
}
