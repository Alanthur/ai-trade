package market

import (
	"fmt"
	"strconv"
	"sync"
	"time"

	"ai-trade/internal/exchange"
)

// BarAggregator folds live 1m klines (and optional ticks) into higher-interval OHLC.
//
// Retention policy (charts path):
//   - While a bucket is open: only one ephemeral buildingBar per symbol (running O/H/L/C).
//   - On bar close: append a compact OHLCBar, then discard the building buffer immediately.
//   - Closed series is capped at maxBars (lookback); older OHLC is rolled off.
//   - Never retains tick lists, 1m bar history, or raw WS payloads.
type BarAggregator struct {
	mu       sync.Mutex
	interval time.Duration
	maxBars  int // per-symbol closed OHLC cap (= chart lookback)
	building map[exchange.Symbol]*buildingBar
	closed   map[exchange.Symbol][]OHLCBar // oldest → newest
	// OnClosed fires after the building buffer has been discarded (unlocked).
	OnClosed func(b OHLCBar)
}

// NewBarAggregator creates an aggregator. maxBars caps retained closed OHLC (default 48).
func NewBarAggregator(interval time.Duration, maxBars int) *BarAggregator {
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	if maxBars <= 0 {
		maxBars = 48
	}
	return &BarAggregator{
		interval: interval,
		maxBars:  maxBars,
		building: make(map[exchange.Symbol]*buildingBar),
		closed:   make(map[exchange.Symbol][]OHLCBar),
	}
}

// Interval returns the target bar size.
func (a *BarAggregator) Interval() time.Duration { return a.interval }

// MaxBars returns the closed-OHLC retention cap.
func (a *BarAggregator) MaxBars() int { return a.maxBars }

// IntervalLabel returns e.g. "5m".
func (a *BarAggregator) IntervalLabel() exchange.KlineInterval {
	mins := int(a.interval / time.Minute)
	if mins <= 0 {
		return exchange.Interval5m
	}
	if mins == 1 {
		return exchange.Interval1m
	}
	return exchange.KlineInterval(fmt.Sprintf("%dm", mins))
}

func (a *BarAggregator) bucketStart(t time.Time) time.Time {
	t = t.UTC()
	sec := int64(a.interval / time.Second)
	if sec <= 0 {
		sec = 300
	}
	unix := t.Unix()
	return time.Unix((unix/sec)*sec, 0).UTC()
}

// Ingest1m folds one 1m update into the ephemeral building OHLC.
// The 1m payload itself is not stored — only O/H/L/C are merged into the open bucket.
func (a *BarAggregator) Ingest1m(k exchange.Kline) (closed *OHLCBar) {
	if k.Symbol == "" {
		return nil
	}
	ot := k.OpenTime
	if ot.IsZero() {
		if !k.CloseTime.IsZero() {
			ot = k.CloseTime.Add(-time.Minute)
		} else {
			ot = time.Now().UTC().Truncate(time.Minute)
		}
	}
	return a.fold(k.Symbol, ot, k.Open, k.High, k.Low, k.Close, k.Closed)
}

// IngestTick merges a trade into the building OHLC only (tick is not retained).
func (a *BarAggregator) IngestTick(t exchange.Tick) {
	if t.Symbol == "" || t.Price == "" {
		return
	}
	et := t.EventTime
	if et.IsZero() {
		et = time.Now().UTC()
	}
	_ = a.fold(t.Symbol, et, t.Price, t.Price, t.Price, t.Price, false)
}

func (a *BarAggregator) fold(sym exchange.Symbol, t time.Time, open, high, low, close string, srcClosed bool) *OHLCBar {
	bucket := a.bucketStart(t)
	var out OHLCBar
	var hasClosed bool

	a.mu.Lock()
	cur := a.building[sym]
	if cur == nil || !cur.OpenTime.Equal(bucket) {
		if cur != nil && !cur.OpenTime.Equal(bucket) {
			// Bucket rolled → seal previous OHLC and drop building buffer.
			out = cur.toOHLC()
			a.appendClosedLocked(out)
			delete(a.building, sym)
			hasClosed = true
		}
		a.building[sym] = &buildingBar{
			Symbol:   sym,
			OpenTime: bucket,
			Open:     open,
			High:     high,
			Low:      low,
			Close:    close,
		}
		cur = a.building[sym]
	} else {
		cur.foldOHLC(open, high, low, close, false)
	}

	if srcClosed {
		nextBucket := bucket.Add(a.interval)
		minuteEnd := t.UTC().Truncate(time.Minute).Add(time.Minute)
		if !minuteEnd.Before(nextBucket) {
			out = cur.toOHLC()
			a.appendClosedLocked(out)
			delete(a.building, sym) // discard temp buffer immediately
			hasClosed = true
		}
	}
	onClosed := a.OnClosed
	a.mu.Unlock()

	if hasClosed {
		if onClosed != nil {
			onClosed(out)
		}
		return &out
	}
	return nil
}

// BuildingOpen reports whether a temp buffer exists for symbol (tests / diagnostics).
func (a *BarAggregator) BuildingOpen(symbol exchange.Symbol) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, ok := a.building[symbol]
	return ok
}

// SeedClosed replaces closed OHLC for symbol (reload from disk). Trimmed to maxBars.
func (a *BarAggregator) SeedClosed(symbol exchange.Symbol, bars []OHLCBar) {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]OHLCBar, 0, len(bars))
	for _, b := range bars {
		b.Symbol = symbol
		out = append(out, b)
	}
	a.closed[symbol] = out
	a.trimLocked(symbol)
}

// RecentOHLC returns up to n most-recent closed bars (+ optional in-progress), oldest first.
func (a *BarAggregator) RecentOHLC(symbol exchange.Symbol, n int, includeOpen bool) []OHLCBar {
	a.mu.Lock()
	defer a.mu.Unlock()
	if n <= 0 {
		n = a.maxBars
	}
	src := a.closed[symbol]
	out := make([]OHLCBar, len(src))
	copy(out, src)
	if includeOpen {
		if cur := a.building[symbol]; cur != nil {
			out = append(out, cur.toOHLC())
		}
	}
	if len(out) > n {
		out = out[len(out)-n:]
	}
	return out
}

// RecentKlines is a convenience for the PNG renderer (OHLC only → Kline adapter).
func (a *BarAggregator) RecentKlines(symbol exchange.Symbol, n int, includeOpen bool) []exchange.Kline {
	bars := a.RecentOHLC(symbol, n, includeOpen)
	label := a.IntervalLabel()
	out := make([]exchange.Kline, len(bars))
	for i, b := range bars {
		out[i] = b.ToKline(label, a.interval)
	}
	return out
}

func (a *BarAggregator) appendClosedLocked(b OHLCBar) {
	sym := b.Symbol
	bars := a.closed[sym]
	if n := len(bars); n > 0 && bars[n-1].OpenTime.Equal(b.OpenTime) {
		bars[n-1] = b
		a.closed[sym] = bars
		a.trimLocked(sym)
		return
	}
	a.closed[sym] = append(bars, b)
	a.trimLocked(sym)
}

func (a *BarAggregator) trimLocked(sym exchange.Symbol) {
	bars := a.closed[sym]
	if len(bars) > a.maxBars {
		// Drop references to old bars so GC can reclaim; keep only lookback window.
		kept := make([]OHLCBar, a.maxBars)
		copy(kept, bars[len(bars)-a.maxBars:])
		a.closed[sym] = kept
	}
}

func parseF(s string) float64 {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0
	}
	return f
}

func maxDecStr(a, b string) string {
	if parseF(b) > parseF(a) {
		return b
	}
	return a
}

func minDecStr(a, b string) string {
	fa, fb := parseF(a), parseF(b)
	if a == "" || (b != "" && fb < fa) {
		return b
	}
	return a
}
