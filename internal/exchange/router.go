package exchange

import "context"

// OrderRouter routes order intents. Phase 1: implemented by the paper engine,
// not by a live broker. Live venues (Binance trading / US brokers) come later.
type OrderRouter interface {
	Place(ctx context.Context, req OrderRequest) (OrderAck, error)
	Cancel(ctx context.Context, symbol Symbol, orderID string) error
}
