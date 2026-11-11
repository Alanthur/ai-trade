// Package gate is a Gate.io USDT perpetual futures adapter scaffold.
//
// Status: registration + config + REST skeleton only. Live Place/Cancel/Query
// return ErrNotImplemented. Market data still uses the Binance public feed
// until a Gate WS feed is added.
//
// Enable path (when implemented):
//  1. Set GATE_API_KEY / GATE_API_SECRET (env; never commit)
//  2. configs: exchange.name: gate + live_trading_enabled: true
//  3. Complete REST signing + order endpoints in rest.go
//  4. Restart; expect EXECUTION MODE: LIVE with venue=gate
package gate
