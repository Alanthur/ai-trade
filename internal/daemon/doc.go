// Package daemon wires the single long-running ai-trade process:
// Binance public market data → replaceable strategy → paper OrderRouter + risk,
// plus a local-timezone scheduler that writes yesterday's review at the configured hour.
package daemon
