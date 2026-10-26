package paper

import (
	"context"
	"fmt"

	"ai-trade/internal/exchange"
)

// Router implements exchange.OrderRouter for the paper engine only.
// It never places real exchange orders.
type Router struct {
	engine *Engine
}

// NewRouter wraps an Engine as an OrderRouter.
func NewRouter(engine *Engine) *Router {
	return &Router{engine: engine}
}

// Engine returns the underlying paper engine.
func (r *Router) Engine() *Engine { return r.engine }

// Place routes an order intent to the paper matcher.
func (r *Router) Place(ctx context.Context, req exchange.OrderRequest) (exchange.OrderAck, error) {
	if err := ctx.Err(); err != nil {
		return exchange.OrderAck{}, err
	}
	if r.engine == nil {
		return exchange.OrderAck{}, fmt.Errorf("paper: router has no engine")
	}
	return r.engine.Place(req)
}

// Cancel is a no-op for Phase-1 market fills (already complete).
func (r *Router) Cancel(_ context.Context, _ exchange.Symbol, _ string) error {
	return nil
}

// Ensure Router implements exchange.OrderRouter.
var _ exchange.OrderRouter = (*Router)(nil)
