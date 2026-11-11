package broker

import (
	"context"

	"ai-trade/internal/exchange"
	"ai-trade/internal/paper"
)

// PaperBroker routes orders exclusively to the local paper engine.
// Shared across all exchange.name values — paper is venue-agnostic.
type PaperBroker struct {
	router    *paper.Router
	venueName string
}

// NewPaperBroker wraps a paper engine as a Broker.
// venueName is the configured exchange.name (default binance) for banners/logs.
func NewPaperBroker(engine *paper.Engine, venueName string) *PaperBroker {
	return &PaperBroker{
		router:    paper.NewRouter(engine),
		venueName: NormalizeName(venueName),
	}
}

// Mode always returns paper.
func (b *PaperBroker) Mode() Mode { return ModePaper }

// VenueName returns the configured exchange.name.
func (b *PaperBroker) VenueName() string { return b.venueName }

// Place delegates to the paper matcher.
func (b *PaperBroker) Place(ctx context.Context, req exchange.OrderRequest) (exchange.OrderAck, error) {
	return b.router.Place(ctx, req)
}

// Cancel is a no-op for instantaneous paper market fills.
func (b *PaperBroker) Cancel(ctx context.Context, symbol exchange.Symbol, orderID string) error {
	return b.router.Cancel(ctx, symbol, orderID)
}

// Router exposes the underlying paper router (daemon helpers).
func (b *PaperBroker) Router() *paper.Router { return b.router }

var _ exchange.OrderRouter = (*PaperBroker)(nil)
var _ Broker = (*PaperBroker)(nil)
