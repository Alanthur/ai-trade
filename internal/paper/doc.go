// Package paper implements the simulated account, positions, matching, fees/slippage.
// Phase 1 OrderRouter lives here (no live broker). Pricing uses mark feeds only.
//
// Economic gates:
//   - Open move (daemon): skip when signal move_usdt < paper.min_open_move_usdt (default 10).
//   - Open size-up (optional, default off): soft scale within margin via min_open_target_pnl_usdt.
//   - Close/reduce: skip (hold) when |realized| < min_close_abs_pnl_usdt (default 10).
package paper
