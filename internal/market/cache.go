package market

import (
	"sync"
	"time"

	"ai-trade/internal/exchange"
)

// Snapshot is a point-in-time view of the latest quotes.
type Snapshot struct {
	Marks  map[exchange.Symbol]exchange.MarkPrice
	Klines map[string]exchange.Kline // key: symbol|interval
	Ticks  map[exchange.Symbol]exchange.Tick
}

// Cache is an in-memory store of the latest mark / kline / tick per symbol.
type Cache struct {
	mu     sync.RWMutex
	marks  map[exchange.Symbol]exchange.MarkPrice
	klines map[string]exchange.Kline
	ticks  map[exchange.Symbol]exchange.Tick
}

// NewCache returns an empty quote cache.
func NewCache() *Cache {
	return &Cache{
		marks:  make(map[exchange.Symbol]exchange.MarkPrice),
		klines: make(map[string]exchange.Kline),
		ticks:  make(map[exchange.Symbol]exchange.Tick),
	}
}

func klineKey(sym exchange.Symbol, interval exchange.KlineInterval) string {
	return string(sym) + "|" + string(interval)
}

// UpdateMark stores the latest mark price.
func (c *Cache) UpdateMark(m exchange.MarkPrice) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.marks[m.Symbol] = m
}

// UpdateKline stores the latest kline for its symbol/interval.
func (c *Cache) UpdateKline(k exchange.Kline) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.klines[klineKey(k.Symbol, k.Interval)] = k
}

// UpdateTick stores the latest trade tick.
func (c *Cache) UpdateTick(t exchange.Tick) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ticks[t.Symbol] = t
}

// Mark returns the latest mark for symbol, if any.
func (c *Cache) Mark(symbol exchange.Symbol) (exchange.MarkPrice, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	m, ok := c.marks[symbol]
	return m, ok
}

// Snapshot copies the current cache state.
func (c *Cache) Snapshot() Snapshot {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := Snapshot{
		Marks:  make(map[exchange.Symbol]exchange.MarkPrice, len(c.marks)),
		Klines: make(map[string]exchange.Kline, len(c.klines)),
		Ticks:  make(map[exchange.Symbol]exchange.Tick, len(c.ticks)),
	}
	for k, v := range c.marks {
		out.Marks[k] = v
	}
	for k, v := range c.klines {
		out.Klines[k] = v
	}
	for k, v := range c.ticks {
		out.Ticks[k] = v
	}
	return out
}

// Age returns how old the mark is, or false if missing.
func (c *Cache) Age(symbol exchange.Symbol) (time.Duration, bool) {
	m, ok := c.Mark(symbol)
	if !ok || m.EventTime.IsZero() {
		return 0, false
	}
	return time.Since(m.EventTime), true
}
