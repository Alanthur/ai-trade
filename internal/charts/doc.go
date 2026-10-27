// Package charts renders candlestick PNG images from OHLC bars using pure Go
// (image/png). No Chrome / headless browser required — works on Windows.
//
// Color convention: A-share style (matches console TRADE PnL colors) —
//   up / close >= open → red
//   down / close < open → green
package charts
