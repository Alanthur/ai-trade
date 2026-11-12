// Package gate is a Gate.io TradingVenue adapter with product split:
//
//   - Crypto BTC/ETH (and other *USDT perps) → USDT perpetual futures (普通合约)
//   - US index SPYUSDT/QQQUSDT/DIAUSDT → TradFi CFD /tradfi/* (差价合约)
//
// Symbol map (official Gate CFD index codes):
//
//	SPYUSDT → US500, QQQUSDT → NAS100, DIAUSDT → US30
//	BTCUSDT → BTC_USDT, ETHUSDT → ETH_USDT
//
// CFDFeed polls public /tradfi/symbols/{code}/tickers so DIAUSDT has marks for
// paper MTM (Binance has no equity Dow TradFi).
//
// Enable path:
//  1. Keep or add gate in exchange.venues (and exchange.gate.enabled: true)
//  2. Optional: exchange.gate.cfd_enabled: true (default) for US-index LIVE CFD
//  3. Set GATE_API_KEY / GATE_API_SECRET (env; never commit)
//  4. YAML: live_trading_enabled: true (and mode auto|live)
//  5. Restart; expect LIVE with live venues including gate
//
// Without keys (or with latch off) Gate still participates in PAPER routing /
// symbol mapping when listed in venues — safe default. Does not force LIVE.
package gate
