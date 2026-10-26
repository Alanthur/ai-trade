// Package daemon wires the single long-running ai-trade process:
// Binance public market data (mark + 1m kline + aggTrade) → one or more short-horizon
// strategies, each with an isolated paper book, shared global drawdown/leverage risk,
// plus a local-timezone scheduler that writes yesterday's multi-strategy review.
package daemon
