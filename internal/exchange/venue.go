package exchange

import "context"

// Position is a normalized one-way perpetual position snapshot (venue-agnostic).
type Position struct {
	Symbol           Symbol
	PositionAmt      string // signed: >0 long, <0 short
	EntryPrice       string
	MarkPrice        string
	UnrealizedProfit string
	Leverage         string
	Notional         string
}

// BalanceSnapshot is a compact wallet / margin view (venue-agnostic).
type BalanceSnapshot struct {
	TotalWalletBalance string
	AvailableBalance   string
	TotalUnrealizedPnL string
	TotalMarginBalance string
}

// TradingVenue is a pluggable live exchange adapter (signed private REST).
// Market data stays on Feed implementations; this interface is for trading only.
//
// Implementations: Binance USDT-M (production), Gate.io USDT futures (scaffold).
type TradingVenue interface {
	// Name returns the config id: "binance" | "gate" | …
	Name() string
	PlaceMarket(ctx context.Context, req OrderRequest) (OrderAck, error)
	Cancel(ctx context.Context, symbol Symbol, orderID string) error
	QueryOrder(ctx context.Context, symbol Symbol, orderID string) (OrderAck, error)
	Positions(ctx context.Context, symbols ...Symbol) ([]Position, error)
	Balances(ctx context.Context) (BalanceSnapshot, error)
	// MapSymbol returns the venue-native contract id for a canonical symbol (e.g. BTCUSDT).
	MapSymbol(canonical Symbol) (string, error)
}
