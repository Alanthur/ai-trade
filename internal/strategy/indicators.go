package strategy

import "math"

// Pure Go indicator helpers inspired by common open-source bots (BBGO / cinar-style
// formulas). We do NOT vendor BBGO; only the math needed for paper signals.

// emaLast returns the last EMA value over xs with period n (SMA seed).
func emaLast(xs []float64, n int) float64 {
	if n <= 0 || len(xs) < n {
		return 0
	}
	mult := 2.0 / float64(n+1)
	ema := sma(xs[:n], n)
	for i := n; i < len(xs); i++ {
		ema = xs[i]*mult + ema*(1-mult)
	}
	return ema
}

// emaSeries returns full EMA series aligned to xs (leading zeros until warm).
func emaSeries(xs []float64, n int) []float64 {
	out := make([]float64, len(xs))
	if n <= 0 || len(xs) < n {
		return out
	}
	mult := 2.0 / float64(n+1)
	ema := sma(xs[:n], n)
	out[n-1] = ema
	for i := n; i < len(xs); i++ {
		ema = xs[i]*mult + ema*(1-mult)
		out[i] = ema
	}
	return out
}

// rsiWilder returns Wilder RSI of the last bar (period n). 0 if not warm.
func rsiWilder(closes []float64, n int) float64 {
	if n <= 0 || len(closes) < n+1 {
		return 0
	}
	var gain, loss float64
	for i := len(closes) - n; i < len(closes); i++ {
		d := closes[i] - closes[i-1]
		if d >= 0 {
			gain += d
		} else {
			loss -= d
		}
	}
	avgGain := gain / float64(n)
	avgLoss := loss / float64(n)
	if avgLoss == 0 {
		if avgGain == 0 {
			return 50
		}
		return 100
	}
	rs := avgGain / avgLoss
	return 100 - (100 / (1 + rs))
}

// bollingerLast returns mid, upper, lower, and bandwidth ((upper-lower)/mid) for period n, k stdevs.
func bollingerLast(closes []float64, n int, k float64) (mid, upper, lower, bandwidth float64) {
	if n <= 1 || len(closes) < n || k <= 0 {
		return 0, 0, 0, 0
	}
	window := closes[len(closes)-n:]
	mid = sma(window, n)
	if mid <= 0 {
		return 0, 0, 0, 0
	}
	var sumSq float64
	for _, v := range window {
		d := v - mid
		sumSq += d * d
	}
	stdev := math.Sqrt(sumSq / float64(n))
	upper = mid + k*stdev
	lower = mid - k*stdev
	bandwidth = (upper - lower) / mid
	return mid, upper, lower, bandwidth
}

// macdLast returns MACD line, signal line, and histogram for the last bar.
func macdLast(closes []float64, fast, slow, signal int) (macd, sig, hist float64) {
	if fast <= 0 || slow <= fast || signal <= 0 || len(closes) < slow+signal {
		return 0, 0, 0
	}
	fastEMA := emaSeries(closes, fast)
	slowEMA := emaSeries(closes, slow)
	macdLine := make([]float64, 0, len(closes)-slow+1)
	for i := slow - 1; i < len(closes); i++ {
		macdLine = append(macdLine, fastEMA[i]-slowEMA[i])
	}
	if len(macdLine) < signal {
		return 0, 0, 0
	}
	sigSeries := emaSeries(macdLine, signal)
	macd = macdLine[len(macdLine)-1]
	sig = sigSeries[len(sigSeries)-1]
	hist = macd - sig
	return macd, sig, hist
}

// donchianLast returns highest high / lowest low over the last n bars (excluding current if already appended).
func donchianLast(highs, lows []float64, n int) (hi, lo float64) {
	if n <= 0 || len(highs) < n || len(lows) < n {
		return 0, 0
	}
	hi = maxSlice(highs[len(highs)-n:])
	lo = minSlice(lows[len(lows)-n:])
	return hi, lo
}

// trueRange of bar i given highs/lows/closes (prev close = closes[i-1]).
func trueRange(highs, lows, closes []float64, i int) float64 {
	if i <= 0 || i >= len(closes) {
		return 0
	}
	h, l, pc := highs[i], lows[i], closes[i-1]
	tr := h - l
	if d := math.Abs(h - pc); d > tr {
		tr = d
	}
	if d := math.Abs(l - pc); d > tr {
		tr = d
	}
	return tr
}

// atrWilderLast returns Wilder ATR for the last bar.
func atrWilderLast(highs, lows, closes []float64, n int) float64 {
	if n <= 0 || len(closes) < n+1 || len(highs) != len(closes) || len(lows) != len(closes) {
		return 0
	}
	// Seed with SMA of first n TRs starting at index 1.
	var sum float64
	for i := 1; i <= n; i++ {
		sum += trueRange(highs, lows, closes, i)
	}
	atr := sum / float64(n)
	for i := n + 1; i < len(closes); i++ {
		atr = (atr*float64(n-1) + trueRange(highs, lows, closes, i)) / float64(n)
	}
	return atr
}

// supertrendLast computes the last SuperTrend value and direction (+1 up / -1 down).
// Uses HL2 ± multiplier*ATR with basic band stickiness (common TradingView / cinar formula).
func supertrendLast(highs, lows, closes []float64, period int, multiplier float64) (st float64, dir int) {
	n := len(closes)
	need := period + 2
	if period <= 0 || multiplier <= 0 || n < need || len(highs) != n || len(lows) != n {
		return 0, 0
	}

	finalUpper := make([]float64, n)
	finalLower := make([]float64, n)
	dirs := make([]int, n)
	sts := make([]float64, n)

	atr := 0.0
	// Warm ATR seed over first `period` TRs (indices 1..period).
	var sum float64
	for i := 1; i <= period; i++ {
		sum += trueRange(highs, lows, closes, i)
	}
	atr = sum / float64(period)

	for i := period; i < n; i++ {
		if i > period {
			atr = (atr*float64(period-1) + trueRange(highs, lows, closes, i)) / float64(period)
		}
		hl2 := (highs[i] + lows[i]) / 2
		basicUpper := hl2 + multiplier*atr
		basicLower := hl2 - multiplier*atr

		if i == period {
			finalUpper[i] = basicUpper
			finalLower[i] = basicLower
		} else {
			if basicUpper < finalUpper[i-1] || closes[i-1] > finalUpper[i-1] {
				finalUpper[i] = basicUpper
			} else {
				finalUpper[i] = finalUpper[i-1]
			}
			if basicLower > finalLower[i-1] || closes[i-1] < finalLower[i-1] {
				finalLower[i] = basicLower
			} else {
				finalLower[i] = finalLower[i-1]
			}
		}

		if i == period {
			if closes[i] <= finalUpper[i] {
				dirs[i] = -1
				sts[i] = finalUpper[i]
			} else {
				dirs[i] = 1
				sts[i] = finalLower[i]
			}
			continue
		}

		prevDir := dirs[i-1]
		if prevDir == -1 {
			if closes[i] > finalUpper[i] {
				dirs[i] = 1
				sts[i] = finalLower[i]
			} else {
				dirs[i] = -1
				sts[i] = finalUpper[i]
			}
		} else {
			if closes[i] < finalLower[i] {
				dirs[i] = -1
				sts[i] = finalUpper[i]
			} else {
				dirs[i] = 1
				sts[i] = finalLower[i]
			}
		}
	}
	return sts[n-1], dirs[n-1]
}
