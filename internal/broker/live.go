package broker

import (
	"context"
	"fmt"
	"log/slog"

	"ai-trade/internal/exchange"
	"ai-trade/internal/paper"
)

// LiveBroker places real venue orders, then mirrors fills into the
// strategy's paper ledger so gates / review / position awareness stay intact.
//
// Order of operations (paper-first for safety):
//  1. paper.Place — applies min_hold / min_close / margin gates; rejects cheaply
//  2. TradingVenue market order — real venue fill
//  3. If live fails after paper fill → ERROR (local ghost position; no exchange risk)
type LiveBroker struct {
	venue  exchange.TradingVenue
	paper  *paper.Router
	engine *paper.Engine
	log    *slog.Logger
}

// LiveConfig wires a live broker for one strategy book.
type LiveConfig struct {
	Venue  exchange.TradingVenue
	Engine *paper.Engine
	Log    *slog.Logger
}

// NewLiveBroker constructs a live+mirror broker for one paper book.
func NewLiveBroker(cfg LiveConfig) (*LiveBroker, error) {
	if cfg.Venue == nil {
		return nil, fmt.Errorf("live broker: TradingVenue required")
	}
	if cfg.Engine == nil {
		return nil, fmt.Errorf("live broker: paper engine required")
	}
	log := cfg.Log
	if log == nil {
		log = slog.Default()
	}
	return &LiveBroker{
		venue:  cfg.Venue,
		paper:  paper.NewRouter(cfg.Engine),
		engine: cfg.Engine,
		log:    log,
	}, nil
}

// Mode returns live.
func (b *LiveBroker) Mode() Mode { return ModeLive }

// VenueName returns the underlying exchange adapter id.
func (b *LiveBroker) VenueName() string {
	if b.venue == nil {
		return ""
	}
	return b.venue.Name()
}

// Place runs paper gates first, then a venue market order.
func (b *LiveBroker) Place(ctx context.Context, req exchange.OrderRequest) (exchange.OrderAck, error) {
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
	liveAck, err := b.venue.PlaceMarket(ctx, liveReq)
	if err != nil {
		b.log.Error("LIVE order failed after local paper fill — reconcile manually (no exchange position)",
			"venue", b.VenueName(),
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

// Cancel cancels on the live venue (paper market fills are already complete).
func (b *LiveBroker) Cancel(ctx context.Context, symbol exchange.Symbol, orderID string) error {
	return b.venue.Cancel(ctx, symbol, orderID)
}

// Positions delegates to the venue.
func (b *LiveBroker) Positions(ctx context.Context, symbols ...exchange.Symbol) ([]exchange.Position, error) {
	return b.venue.Positions(ctx, symbols...)
}

// Balances delegates to the venue.
func (b *LiveBroker) Balances(ctx context.Context) (exchange.BalanceSnapshot, error) {
	return b.venue.Balances(ctx)
}

// Venue exposes the shared signed adapter (ops / tests).
func (b *LiveBroker) Venue() exchange.TradingVenue { return b.venue }

var _ exchange.OrderRouter = (*LiveBroker)(nil)
var _ Broker = (*LiveBroker)(nil)
var _ AccountQuerier = (*LiveBroker)(nil)

// BinanceLiveBroker is an alias retained for older call sites / docs.
// Prefer NewLiveBroker with a TradingVenue.
type BinanceLiveBroker = LiveBroker
