// Package strategy defines the replaceable strategy interface and short-horizon
// paper strategies (WS mark / aggTrade / 1m kline). This is paper HFT for
// same-day review comparison - not co-located exchange microsecond HFT.
//
// Built-ins: ma_crossover, tick_momentum, mean_reversion, range_breakout,
// poly_news (news+Polymarket alignment -> Binance-perp paper only),
// rsi_reversion, bollinger_bounce, ema_cross, macd_cross, donchian_breakout,
// supertrend (quant pack; pure-Go indicators, no BBGO vendor),
// us_session_track (US RTH SPY/QQQ Yahoo lead → crypto paper only),
// short_term_reversal (US-open impulse fade / ORR-style; flow confirm optional; own book),
// overnight_fade (prior ET-day large-move next-day / weekend fade; own book),
// manual.
//
// Each open Signal carries MoveFrac (or MoveKnown=false for poly_news) so the
// daemon can size qty for paper.min_open_move_usdt within book margin*leverage:
// move_usdt = MoveFrac*mark*qty.
//
// Cross-strategy enable/weight/size steering lives in strategy/steering and is
// driven by internal/signals (news + Polymarket public HTTP). Still paper-only.
package strategy
