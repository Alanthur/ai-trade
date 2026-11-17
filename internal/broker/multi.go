package broker

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"ai-trade/internal/exchange"
	"ai-trade/internal/paper"
)

// MultiBroker routes orders across one or more configured venues.
//
// Paper choice (smallest change / coherent PnL):
//   One shared paper ledger per strategy book (venue tags in logs only).
//   Place hits the paper engine ONCE — never N× across venues — so strategy
//   PnL / pool DD stay identical to the pre-multi-venue paper engine.
//
// LIVE: after the shared paper gate/fill, PlaceMarket fans out to every target
// venue that has a live TradingVenue adapter. Partial failures are logged
// loudly (never silent); total live failure after paper fill returns an error.
type MultiBroker struct {
	mode          Mode
	configured    []string
	strategyAllow []string
	paper         *PaperBroker
	live          map[string]exchange.TradingVenue
	log           *slog.Logger
}

// MultiConfig wires a multi-venue broker for one strategy paper book.
type MultiConfig struct {
	Mode          Mode
	Configured    []string // exchange.EnabledVenues()
	StrategyAllow []string // strategy VenueAllowlist(); empty = all
	Engine        *paper.Engine
	Live          map[string]exchange.TradingVenue // may be empty (PAPER) or partial (gate scaffold)
	Log           *slog.Logger
}

// NewMultiBroker constructs a composite paper(+optional live fan-out) broker.
func NewMultiBroker(cfg MultiConfig) (*MultiBroker, error) {
	if cfg.Engine == nil {
		return nil, fmt.Errorf("multi broker: paper engine required")
	}
	configured := normalizeVenueList(cfg.Configured)
	if len(configured) == 0 {
		configured = []string{NameBinance}
	}
	log := cfg.Log
	if log == nil {
		log = slog.Default()
	}
	live := cfg.Live
	if live == nil {
		live = map[string]exchange.TradingVenue{}
	}
	mode := cfg.Mode
	if mode == "" {
		mode = ModePaper
	}
	return &MultiBroker{
		mode:          mode,
		configured:    configured,
		strategyAllow: normalizeVenueList(cfg.StrategyAllow),
		paper:         NewPaperBroker(cfg.Engine, strings.Join(configured, ",")),
		live:          live,
		log:           log,
	}, nil
}

// Mode returns the overall execution mode.
func (b *MultiBroker) Mode() Mode { return b.mode }

// VenueName returns the configured venues joined by comma (ops banner).
func (b *MultiBroker) VenueName() string {
	return strings.Join(b.configured, ",")
}

// ConfiguredVenues returns a copy of the enabled venue list.
func (b *MultiBroker) ConfiguredVenues() []string {
	return append([]string(nil), b.configured...)
}

// TargetsFor returns the resolved fan-out venues for a symbol.
func (b *MultiBroker) TargetsFor(symbol exchange.Symbol) []string {
	return ResolveTargets(b.configured, b.strategyAllow, symbol)
}

// Place routes via shared paper once, then optionally fans out LIVE PlaceMarket.
func (b *MultiBroker) Place(ctx context.Context, req exchange.OrderRequest) (exchange.OrderAck, error) {
	if err := ctx.Err(); err != nil {
		return exchange.OrderAck{}, err
	}
	targets := b.TargetsFor(req.Symbol)
	if len(targets) == 0 {
		return exchange.OrderAck{}, fmt.Errorf(
			"multi broker: no venues for %s (configured=%v strategy_allow=%v)",
			req.Symbol, b.configured, b.strategyAllow,
		)
	}

	paperAck, err := b.paper.Place(ctx, req)
	if err != nil {
		return exchange.OrderAck{}, err
	}

	// Mixed paper/live books: only fan out to venues that have a live adapter.
	// If none of this symbol's targets are LIVE, stay on the shared paper path
	// (e.g. BTC paper while Gate CFD US-index is LIVE, or the reverse).
	liveTargets := make([]string, 0, len(targets))
	for _, name := range targets {
		if _, ok := b.live[name]; ok {
			liveTargets = append(liveTargets, name)
		}
	}
	if b.mode != ModeLive || len(liveTargets) == 0 {
		b.log.Info("paper multi-venue route",
			"strategy", b.strategyID(),
			"symbol", req.Symbol,
			"side", req.Side,
			"venues", strings.Join(targets, ","),
			"action", paperAck.Message,
		)
		return paperAck, nil
	}

	liveReq := req
	if paperAck.FilledQty != "" {
		liveReq.Qty = paperAck.FilledQty
	}

	var (
		oks      []string
		errs     []string
		lastLive exchange.OrderAck
	)
	for _, name := range liveTargets {
		venue, ok := b.live[name]
		if !ok {
			continue
		}
		ack, err := venue.PlaceMarket(ctx, liveReq)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", name, err))
			b.log.Error("LIVE fan-out venue failed after paper fill",
				"venue", name,
				"strategy", b.strategyID(),
				"symbol", req.Symbol,
				"side", req.Side,
				"qty", liveReq.Qty,
				"err", err,
			)
			continue
		}
		oks = append(oks, name)
		lastLive = ack
	}

	if len(oks) == 0 && len(errs) > 0 {
		return paperAck, fmt.Errorf("live fan-out all failed after paper fill: %s", strings.Join(errs, "; "))
	}
	if len(oks) == 0 {
		// LIVE mode but no live adapters among targets (e.g. only gate scaffold) —
		// paper fill stands; log clearly.
		b.log.Warn("LIVE mode but no live adapters for targets — paper fill only",
			"targets", strings.Join(targets, ","),
			"strategy", b.strategyID(),
			"symbol", req.Symbol,
		)
		return paperAck, nil
	}
	if len(errs) > 0 {
		b.log.Error("LIVE partial venue fills (not silent)",
			"ok", strings.Join(oks, ","),
			"errors", strings.Join(errs, "; "),
			"strategy", b.strategyID(),
			"symbol", req.Symbol,
		)
	}

	out := paperAck
	out.OrderID = lastLive.OrderID
	if lastLive.ClientID != "" {
		out.ClientID = lastLive.ClientID
	}
	if lastLive.AvgPrice != "" {
		out.AvgPrice = lastLive.AvgPrice
	}
	if lastLive.FilledQty != "" {
		out.FilledQty = lastLive.FilledQty
	}
	out.Status = lastLive.Status
	if out.Status == "" {
		out.Status = "FILLED"
	}
	return out, nil
}

// Cancel fans out cancel to live venues (paper market fills are already done).
func (b *MultiBroker) Cancel(ctx context.Context, symbol exchange.Symbol, orderID string) error {
	if b.mode != ModeLive || len(b.live) == 0 {
		return b.paper.Cancel(ctx, symbol, orderID)
	}
	targets := b.TargetsFor(symbol)
	var errs []string
	any := false
	for _, name := range targets {
		venue, ok := b.live[name]
		if !ok {
			continue
		}
		any = true
		if err := venue.Cancel(ctx, symbol, orderID); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", name, err))
		}
	}
	if !any {
		return b.paper.Cancel(ctx, symbol, orderID)
	}
	if len(errs) > 0 {
		return fmt.Errorf("multi cancel: %s", strings.Join(errs, "; "))
	}
	return nil
}

// Positions aggregates live venue positions (first successful venue wins per call).
func (b *MultiBroker) Positions(ctx context.Context, symbols ...exchange.Symbol) ([]exchange.Position, error) {
	var all []exchange.Position
	var errs []string
	for name, venue := range b.live {
		pos, err := venue.Positions(ctx, symbols...)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", name, err))
			continue
		}
		all = append(all, pos...)
	}
	if len(all) == 0 && len(errs) > 0 {
		return nil, fmt.Errorf("multi positions: %s", strings.Join(errs, "; "))
	}
	return all, nil
}

// Balances returns the first successful live venue balance snapshot.
func (b *MultiBroker) Balances(ctx context.Context) (exchange.BalanceSnapshot, error) {
	var errs []string
	for name, venue := range b.live {
		bal, err := venue.Balances(ctx)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", name, err))
			continue
		}
		return bal, nil
	}
	if len(errs) > 0 {
		return exchange.BalanceSnapshot{}, fmt.Errorf("multi balances: %s", strings.Join(errs, "; "))
	}
	return exchange.BalanceSnapshot{}, fmt.Errorf("multi balances: no live venues")
}

// Router exposes the underlying paper router (daemon helpers).
func (b *MultiBroker) Router() *paper.Router { return b.paper.Router() }

func (b *MultiBroker) strategyID() string {
	if b.paper == nil || b.paper.router == nil {
		return ""
	}
	return b.paper.router.Engine().StrategyID()
}

var _ exchange.OrderRouter = (*MultiBroker)(nil)
var _ Broker = (*MultiBroker)(nil)
var _ AccountQuerier = (*MultiBroker)(nil)
