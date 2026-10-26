package exchange

import "time"

// AssetClass distinguishes crypto perpetuals from US equities (Phase 2+).
type AssetClass string

const (
	AssetClassCryptoPerp AssetClass = "crypto_perp"
	AssetClassUSEquity   AssetClass = "us_equity"
)

// Symbol identifies an instrument. For crypto: exchange contract name (e.g. BTCUSDT).
// For US equity (Phase 2+): exchange + ticker (e.g. NASDAQ:AAPL).
type Symbol string

// Side is buy/sell (or long/short entry direction).
type Side string

const (
	SideBuy  Side = "buy"
	SideSell Side = "sell"
)

// OrderType for routing (paper or live).
type OrderType string

const (
	OrderTypeMarket OrderType = "market"
	OrderTypeLimit  OrderType = "limit"
)

// MarkPrice is a normalized mark / mid price update.
type MarkPrice struct {
	Symbol    Symbol
	Price     string // decimal string to avoid float drift at the boundary
	EventTime time.Time
}

// KlineInterval is a bar size such as "1m" / "5m".
type KlineInterval string

const (
	Interval1m KlineInterval = "1m"
	Interval5m KlineInterval = "5m"
)

// Kline is a normalized OHLCV bar.
type Kline struct {
	Symbol    Symbol
	Interval  KlineInterval
	OpenTime  time.Time
	CloseTime time.Time
	Open      string
	High      string
	Low       string
	Close     string
	Volume    string
	Closed    bool
}

// Tick is a normalized last/trade or book top update (venue-agnostic).
type Tick struct {
	Symbol    Symbol
	Price     string
	Qty       string
	EventTime time.Time
}

// OrderRequest is a venue-agnostic order intent (Phase 1: paper only).
type OrderRequest struct {
	Symbol   Symbol
	Side     Side
	Type     OrderType
	Qty      string
	Price    string // required for limit; ignored for market
	Leverage int
	ReduceOnly bool
	ClientID string
}

// OrderAck is the router acknowledgement (paper fill or live accept).
type OrderAck struct {
	ClientID  string
	OrderID   string
	Status    string
	FilledQty string
	AvgPrice  string
	Message   string
}
