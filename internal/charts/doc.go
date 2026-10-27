// Package charts renders candlestick PNG images from OHLC bars using pure Go
// (image/png). No Chrome / headless browser required — works on Windows.
//
// Each chart covers one wall-clock window (e.g. 15:00–17:00 local); X-axis spans
// that window and places ~24×5m candles by open_time (gaps OK).
//
// Color convention: A-share style (matches console TRADE PnL colors) —
//   up / close >= open → red
//   down / close < open → green
package charts
