// Package strategy defines the replaceable strategy interface and short-horizon
// paper strategies (WS mark / aggTrade / 1m kline). This is paper HFT for
// same-day review comparison — not co-located exchange microsecond HFT.
//
// Built-ins: ma_crossover, tick_momentum, mean_reversion, range_breakout, manual.
// News / AI-driven preference shifts remain out of scope for this phase.
package strategy
