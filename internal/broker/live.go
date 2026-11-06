package broker

import (
	"context"
	"fmt"
	"log/slog"

	"ai-trade/internal/exchange"
	"ai-trade/internal/exchange/binance"
	"ai-trade/internal/paper"
)

// BinanceLiveBroker places real USDT-M orders, then mirrors fills into the
// strategy's paper ledger so gates / review / position awareness stay intact.
//
// Order of operations (paper-first for safety):
//  1. paper.Place — applies min_hold / min_close / margin gates; rejects cheaply
//  2. Binance REST market order — real venue fill
//  3. If live fails after paper fill → ERROR (local ghost position; no exchange risk)
type BinanceLiveBroker struct {
	rest   *binance.REST
	paper  *paper.Router
	engine *paper.Engine
	log    *slog.Logger
}

// LiveConfig wires a live broker for one strategy book.
type LiveConfig struct {
	REST   *binance.REST
	Engine *paper.Engine
	Log    *slog.Logger
}

// NewBinanceLiveBroker constructs a live+mirror broker for one paper book.
func NewBinanceLiveBroker(cfg LiveConfig) (*BinanceLiveBroker, error) {
	if cfg.REST == nil {
		return nil, fmt.Errorf("live broker: REST client required")
	}
	if cfg.Engine == nil {
		return nil, fmt.Errorf("live broker: paper engine required")
	}
	log := cfg.Log
	if log == nil {
		log = slog.Default()
	}
	return &BinanceLiveBroker{
		rest:   cfg.REST,
		paper:  paper.NewRouter(cfg.Engine),
		engine: cfg.Engine,
		log:    log,
	}, nil
}

// Mode returns live.
func (b *BinanceLiveBroker) Mode() Mode { return ModeLive }

// Place runs paper gates first, then a Binance market order.
func (b *BinanceLiveBroker) Place(ctx context.Context, req exchange.OrderRequest) (exchange.OrderAck, error) {
	if err := ctx.Err(); err != nil {
		return exchange.OrderAck{}, err
	}
	paperAck, err := b.paper.Place(ctx, req)
	if err != nil {
		return exchange.OrderAck{}, err
	}

	// Align live qty with what paper actually filled (soft size-up / reduce clamp).
	liveReq := req
	if paperAck.FilledQty != "" {
		liveReq.Qty = paperAck.FilledQty
	}
	liveAck, err := b.rest.PlaceMarket(ctx, liveReq)
	if err != nil {
		b.log.Error("LIVE order failed after local paper fill — reconcile manually (no exchange position)",
			"strategy", b.engine.StrategyID(),
			"symbol", req.Symbol,
			"side", req.Side,
			"qty", liveReq.Qty,
			"paper_action", paperAck.Message,
			"err", err,
		)
		return paperAck, fmt.Errorf("live place after paper fill: %w", err)
	}

	// Prefer venue ids/prices; keep paper action (open/close/…) for TRADE logs / day PnL.
	out := paperAck
	out.OrderID = liveAck.OrderID
	if liveAck.ClientID != "" {
		out.ClientID = liveAck.ClientID
	}
	if liveAck.AvgPrice != "" {
		out.AvgPrice = liveAck.AvgPrice
	}
	if liveAck.FilledQty != "" {
		out.FilledQty = liveAck.FilledQty
	}
	out.Status = liveAck.Status
	if out.Status == "" {
		out.Status = "FILLED"
	}
	return out, nil
}

// Cancel cancels on Binance (paper market fills are already complete).
func (b *BinanceLiveBroker) Cancel(ctx context.Context, symbol exchange.Symbol, orderID string) error {
	return b.rest.Cancel(ctx, symbol, orderID)
}

// REST exposes the shared signed client (positions / account).
func (b *BinanceLiveBroker) REST() *binance.REST { return b.rest }

var _ exchange.OrderRouter = (*BinanceLiveBroker)(nil)
var _ Broker = (*BinanceLiveBroker)(nil)
