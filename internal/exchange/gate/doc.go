// Package gate is a Gate.io USDT perpetual futures TradingVenue adapter.
//
// Status: production-capable LIVE REST (auth signing, PlaceMarket, Cancel,
// QueryOrder, Positions, Balances, MapSymbol). Market data still uses the
// Binance public feed until a Gate WS feed is added.
//
// Enable path:
//  1. Keep or add gate in exchange.venues (and exchange.gate.enabled: true)
//  2. Set GATE_API_KEY / GATE_API_SECRET (env; never commit)
//  3. YAML: live_trading_enabled: true (and mode auto|live)
//  4. Restart; expect LIVE with live venues including gate
//
// Without keys (or with latch off) Gate still participates in PAPER routing /
// symbol mapping when listed in venues — safe default.
package gate
