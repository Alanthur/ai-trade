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
	Symbol    Symbol    `json:"symbol"`
	Price     string    `json:"price"` // decimal string to avoid float drift at the boundary
	// FundingRate is the current perpetual funding rate as a decimal string when the
	// venue provides it on the mark stream (Binance WS field "r"); empty if unknown.
	FundingRate string    `json:"funding_rate,omitempty"`
	EventTime   time.Time `json:"event_time"`
}

// KlineInterval is a bar size such as "1m" / "5m".
type KlineInterval string

const (
	Interval1m KlineInterval = "1m"
	Interval5m KlineInterval = "5m"
)

// Kline is a normalized OHLCV bar.
type Kline struct {
	Symbol    Symbol        `json:"symbol"`
	Interval  KlineInterval `json:"interval"`
	OpenTime  time.Time     `json:"open_time"`
	CloseTime time.Time     `json:"close_time"`
	Open      string        `json:"open"`
	High      string        `json:"high"`
	Low       string        `json:"low"`
	Close     string        `json:"close"`
	Volume    string        `json:"volume"`
	Closed    bool          `json:"closed"`
}

// Tick is a normalized last/trade or book top update (venue-agnostic).
type Tick struct {
	Symbol    Symbol    `json:"symbol"`
	Price     string    `json:"price"`
	Qty       string    `json:"qty"`
	EventTime time.Time `json:"event_time"`
	// IsBuyerMaker mirrors Binance aggTrade "m": true = buyer was maker → sell aggressor
	// (taker sold into bid); false = buy aggressor (taker bought into ask).
	IsBuyerMaker bool `json:"is_buyer_maker,omitempty"`
	// AggressorKnown is true when the feed populated IsBuyerMaker (public aggTrade).
	// Synthetic/smoke ticks leave this false so strategies skip flow classification.
	AggressorKnown bool `json:"aggressor_known,omitempty"`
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
	// Force bypasses paper min_close_abs for mandatory exits (time stops). Live venues ignore.
	Force    bool
	ClientID string
}

// OrderAck is the router acknowledgement (paper fill or live accept).
type OrderAck struct {
	ClientID  string
	OrderID   string
	Status    string
	FilledQty string
	AvgPrice  string
	Message   string // action: open | increase | reduce | close
	// Paper fill extras (empty on live venues that do not report them yet).
	Side         Side
	Symbol       Symbol
	Fee          string // USDT fee on this fill
	RealizedPnL  string // signed USDT realized PnL (0 on open/increase)
	StrategyID   string
}
