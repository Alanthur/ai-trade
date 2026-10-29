// Package daemon wires the single long-running ai-trade process:
// Binance public market data (mark + 1m kline + aggTrade) → one or more short-horizon
// strategies, each with an isolated paper book, shared global drawdown/leverage risk,
// plus a local-timezone scheduler that writes yesterday's multi-strategy review.
//
// Graceful shutdown: cmd/aitrade uses signal.NotifyContext (SIGINT/SIGTERM) and, on
// Windows, RegisterConsoleClose. App.Run cancels loops, closes the market feed,
// flushes quote/paper writers, waits up to ShutdownTimeout, then returns so main
// can log「程序成功退出」or force-exit on hang.
package daemon
