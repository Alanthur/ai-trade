package broker

import (
	"context"

	"ai-trade/internal/exchange"
	"ai-trade/internal/paper"
)

// PaperBroker routes orders exclusively to the local paper engine.
type PaperBroker struct {
	router *paper.Router
}

// NewPaperBroker wraps a paper engine as a Broker.
func NewPaperBroker(engine *paper.Engine) *PaperBroker {
	return &PaperBroker{router: paper.NewRouter(engine)}
}

// Mode always returns paper.
func (b *PaperBroker) Mode() Mode { return ModePaper }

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
