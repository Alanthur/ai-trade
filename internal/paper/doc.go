// Package paper implements the simulated account, positions, matching, fees/slippage.
// Phase 1 OrderRouter lives here (no live broker). Pricing uses mark feeds only.
//
// Economic gates:
//   - Open move (daemon): size qty so move_usdt >= paper.min_open_move_usdt within
//     THIS book's available margin * strategy leverage (<= max_leverage); skip only
//     when even max_qty is still below the floor (default 10).
//   - Open size-up (optional, default off): soft scale within margin via min_open_target_pnl_usdt.
//   - Min hold (paper.min_hold_sec, default 60): block ALL reduce/close/flip until the
//     position age (OpenedAt) reaches the floor. Signal / TP / scratch / stop are all
//     blocked. Hard liquidation is not implemented in Phase-1 paper (no emergency bypass).
//   - Close/reduce scratch floor: skip (hold) when |realized| < min_close_abs_pnl_usdt
//     (default 10), UNLESS a bps/abs stop or TP bypass fires:
//       * stop_loss_bps (primary, default 30) — loss/notional in bps; MAY close even when
//         |realized| < min_close (intentional: scale-invariant vs fixed 8 USDT).
//       * stop_loss_abs_pnl_usdt — deprecated primary; optional legacy abs USDT stop (default 0).
//       * take_profit_bps (default 50) / take_profit_abs_pnl_usdt (optional) — same bypass
//         for winners when the daemon force-closes or a signal reduces.
package paper
