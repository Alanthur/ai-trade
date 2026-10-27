package market

import (
	"time"

	"ai-trade/internal/exchange"
)

// OHLCBar is the only retained form of a higher-interval candle after aggregation.
// No ticks, 1m slices, or raw stream payloads are kept here.
type OHLCBar struct {
	Symbol   exchange.Symbol `json:"symbol"`
	OpenTime time.Time       `json:"open_time"`
	Open     string          `json:"open"`
	High     string          `json:"high"`
	Low      string          `json:"low"`
	Close    string          `json:"close"`
}

// ToKline adapts an OHLCBar for chart rendering (interval label only; no volume).
func (b OHLCBar) ToKline(interval exchange.KlineInterval, barLen time.Duration) exchange.Kline {
	ct := b.OpenTime.Add(barLen).Add(-time.Millisecond)
	return exchange.Kline{
		Symbol:    b.Symbol,
		Interval:  interval,
		OpenTime:  b.OpenTime,
		CloseTime: ct,
		Open:      b.Open,
		High:      b.High,
		Low:       b.Low,
		Close:     b.Close,
		Closed:    true,
	}
}

// buildingBar is the ephemeral in-progress 5m (or N-m) OHLC while the bucket is open.
// Discarded entirely when the bar closes — never persisted as 1m/tick history.
type buildingBar struct {
	Symbol   exchange.Symbol
	OpenTime time.Time
	Open     string
	High     string
	Low      string
	Close    string
}

func (b *buildingBar) toOHLC() OHLCBar {
	return OHLCBar{
		Symbol:   b.Symbol,
		OpenTime: b.OpenTime,
		Open:     b.Open,
		High:     b.High,
		Low:      b.Low,
		Close:    b.Close,
	}
}

func (b *buildingBar) foldOHLC(open, high, low, close string, isFirst bool) {
	if isFirst || b.Open == "" {
		b.Open = open
		b.High = high
		b.Low = low
		b.Close = close
		return
	}
	b.High = maxDecStr(b.High, high)
	b.Low = minDecStr(b.Low, low)
	b.Close = close
}
