// Package paper implements the simulated account, positions, matching, fees/slippage.
// Phase 1 OrderRouter lives here (no live broker). Pricing uses mark feeds only.
//
// Min-PnL gates (config defaults 10 USDT):
//   - Open: scale qty so qty*mark*(min_edge_bps/1e4) >= min_open_target_pnl_usdt
//   - Close/reduce: skip (hold) when |realized| < min_close_abs_pnl_usdt
package paper
