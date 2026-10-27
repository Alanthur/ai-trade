package market

import (
	"fmt"
	"strconv"
	"sync"
	"time"

	"ai-trade/internal/exchange"
)

// BarAggregator builds higher-interval OHLC bars from 1m klines (and optional ticks).
// Default target is 5m. Closed bars are retained in memory (capped) and optionally persisted.
type BarAggregator struct {
	mu       sync.Mutex
	interval time.Duration
	maxBars  int // per symbol retention
	// open[symbol] is the in-progress higher-interval bar (may be incomplete).
	open map[exchange.Symbol]*exchange.Kline
	// closed[symbol] oldest → newest closed bars.
	closed map[exchange.Symbol][]exchange.Kline
	// OnClosed is invoked (unlocked) whenever a higher-interval bar closes.
	OnClosed func(k exchange.Kline)
}

// NewBarAggregator creates an aggregator. interval must be a multiple of 1m (e.g. 5m).
// maxBars caps retained closed bars per symbol (default 288 ≈ 24h of 5m).
func NewBarAggregator(interval time.Duration, maxBars int) *BarAggregator {
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	if maxBars <= 0 {
		maxBars = 288
	}
	return &BarAggregator{
		interval: interval,
		maxBars:  maxBars,
		open:     make(map[exchange.Symbol]*exchange.Kline),
		closed:   make(map[exchange.Symbol][]exchange.Kline),
	}
}

// Interval returns the target bar size.
func (a *BarAggregator) Interval() time.Duration {
	return a.interval
}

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

// bucketStart floors t to the aggregator interval in UTC (Binance kline open times are UTC-aligned).
func (a *BarAggregator) bucketStart(t time.Time) time.Time {
	t = t.UTC()
	sec := int64(a.interval / time.Second)
	if sec <= 0 {
		sec = 300
	}
	unix := t.Unix()
	return time.Unix((unix/sec)*sec, 0).UTC()
}

// Ingest1m folds a 1-minute kline into the higher-interval series.
// Open (non-closed) 1m updates refresh the in-progress higher bar; bucket rolls close it.
func (a *BarAggregator) Ingest1m(k exchange.Kline) (closed *exchange.Kline) {
	if k.Symbol == "" {
		return nil
	}
	ot := k.OpenTime
	if ot.IsZero() {
		// Fall back to CloseTime − 1m when OpenTime missing.
		if !k.CloseTime.IsZero() {
			ot = k.CloseTime.Add(-time.Minute)
		} else {
			ot = time.Now().UTC().Truncate(time.Minute)
		}
	}
	bucket := a.bucketStart(ot)

	var cb exchange.Kline
	var hasClosed bool

	a.mu.Lock()
	cur := a.open[k.Symbol]
	if cur == nil || !cur.OpenTime.Equal(bucket) {
		// Close previous bar when bucket rolls.
		if cur != nil && !cur.OpenTime.Equal(bucket) {
			done := *cur
			done.Closed = true
			done.CloseTime = cur.OpenTime.Add(a.interval).Add(-time.Millisecond)
			a.appendClosedLocked(done)
			cb, hasClosed = done, true
		}
		nk := exchange.Kline{
			Symbol:    k.Symbol,
			Interval:  a.IntervalLabel(),
			OpenTime:  bucket,
			CloseTime: bucket.Add(a.interval).Add(-time.Millisecond),
			Open:      k.Open,
			High:      k.High,
			Low:       k.Low,
			Close:     k.Close,
			Volume:    k.Volume,
			Closed:    false,
		}
		a.open[k.Symbol] = &nk
		cur = &nk
	} else {
		cur.High = maxDecStr(cur.High, k.High)
		cur.Low = minDecStr(cur.Low, k.Low)
		cur.Close = k.Close
		cur.Volume = addDecStr(cur.Volume, k.Volume)
	}

	if k.Closed {
		// Last 1m of the bucket → close the higher-interval bar.
		nextBucket := bucket.Add(a.interval)
		minuteEnd := ot.UTC().Truncate(time.Minute).Add(time.Minute)
		if !minuteEnd.Before(nextBucket) {
			done := *cur
			done.Closed = true
			done.CloseTime = nextBucket.Add(-time.Millisecond)
			a.appendClosedLocked(done)
			delete(a.open, k.Symbol)
			cb, hasClosed = done, true
		}
	}
	onClosed := a.OnClosed
	a.mu.Unlock()

	if hasClosed {
		if onClosed != nil {
			onClosed(cb)
		}
		return &cb
	}
	return nil
}

// IngestTick updates the in-progress bar's high/low/close from a trade tick (optional path).
func (a *BarAggregator) IngestTick(t exchange.Tick) {
	if t.Symbol == "" || t.Price == "" {
		return
	}
	et := t.EventTime
	if et.IsZero() {
		et = time.Now().UTC()
	}
	bucket := a.bucketStart(et)

	a.mu.Lock()
	defer a.mu.Unlock()
	cur := a.open[t.Symbol]
	if cur == nil || !cur.OpenTime.Equal(bucket) {
		nk := exchange.Kline{
			Symbol:    t.Symbol,
			Interval:  a.IntervalLabel(),
			OpenTime:  bucket,
			CloseTime: bucket.Add(a.interval).Add(-time.Millisecond),
			Open:      t.Price,
			High:      t.Price,
			Low:       t.Price,
			Close:     t.Price,
			Volume:    t.Qty,
			Closed:    false,
		}
		if nk.Volume == "" {
			nk.Volume = "0"
		}
		a.open[t.Symbol] = &nk
		return
	}
	cur.High = maxDecStr(cur.High, t.Price)
	cur.Low = minDecStr(cur.Low, t.Price)
	cur.Close = t.Price
	if t.Qty != "" {
		cur.Volume = addDecStr(cur.Volume, t.Qty)
	}
}

// SeedClosed replaces/appends pre-built closed bars (e.g. smoke / reload). Sorted by OpenTime ascending.
func (a *BarAggregator) SeedClosed(symbol exchange.Symbol, bars []exchange.Kline) {
	a.mu.Lock()
	defer a.mu.Unlock()
	label := a.IntervalLabel()
	out := make([]exchange.Kline, 0, len(bars))
	for _, b := range bars {
		b.Symbol = symbol
		b.Interval = label
		b.Closed = true
		out = append(out, b)
	}
	a.closed[symbol] = out
	a.trimLocked(symbol)
}

// Recent returns up to n most-recent bars (closed + optional in-progress), oldest first.
func (a *BarAggregator) Recent(symbol exchange.Symbol, n int, includeOpen bool) []exchange.Kline {
	a.mu.Lock()
	defer a.mu.Unlock()
	if n <= 0 {
		n = 48
	}
	src := a.closed[symbol]
	out := make([]exchange.Kline, len(src))
	copy(out, src)
	if includeOpen {
		if cur := a.open[symbol]; cur != nil {
			out = append(out, *cur)
		}
	}
	if len(out) > n {
		out = out[len(out)-n:]
	}
	return out
}

// SnapshotAll returns a copy of closed bars for every symbol.
func (a *BarAggregator) SnapshotAll() map[exchange.Symbol][]exchange.Kline {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make(map[exchange.Symbol][]exchange.Kline, len(a.closed))
	for sym, bars := range a.closed {
		cp := make([]exchange.Kline, len(bars))
		copy(cp, bars)
		out[sym] = cp
	}
	return out
}

func (a *BarAggregator) appendClosedLocked(k exchange.Kline) {
	sym := k.Symbol
	bars := a.closed[sym]
	// Dedup / replace same OpenTime.
	if n := len(bars); n > 0 && bars[n-1].OpenTime.Equal(k.OpenTime) {
		bars[n-1] = k
		a.closed[sym] = bars
		return
	}
	a.closed[sym] = append(bars, k)
	a.trimLocked(sym)
}

func (a *BarAggregator) trimLocked(sym exchange.Symbol) {
	bars := a.closed[sym]
	if len(bars) > a.maxBars {
		a.closed[sym] = bars[len(bars)-a.maxBars:]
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

func addDecStr(a, b string) string {
	sum := parseF(a) + parseF(b)
	return strconv.FormatFloat(sum, 'f', -1, 64)
}
