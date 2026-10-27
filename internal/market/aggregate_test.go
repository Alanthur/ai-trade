package market

import (
	"testing"
	"time"

	"ai-trade/internal/exchange"
)

func TestAggregate1mTo5m(t *testing.T) {
	agg := NewBarAggregator(5*time.Minute, 100)
	base := time.Date(2026, 10, 27, 10, 0, 0, 0, time.UTC)

	var closedN int
	agg.OnClosed = func(k exchange.Kline) { closedN++ }

	for i := 0; i < 5; i++ {
		ot := base.Add(time.Duration(i) * time.Minute)
		k := exchange.Kline{
			Symbol:   "BTCUSDT",
			Interval: exchange.Interval1m,
			OpenTime: ot,
			Open:     "100",
			High:     "110",
			Low:      "90",
			Close:    "105",
			Volume:   "1",
			Closed:   true,
		}
		if i == 2 {
			k.High = "120"
		}
		if i == 3 {
			k.Low = "80"
		}
		if i == 4 {
			k.Close = "108"
		}
		got := agg.Ingest1m(k)
		if i < 4 && got != nil {
			t.Fatalf("minute %d should not close 5m, got %+v", i, got)
		}
		if i == 4 {
			if got == nil {
				t.Fatal("expected 5m close on 5th 1m bar")
			}
			if got.Open != "100" || got.Close != "108" || got.High != "120" || got.Low != "80" {
				t.Fatalf("ohlc %+v", got)
			}
			if got.Interval != exchange.Interval5m {
				t.Fatalf("interval %s", got.Interval)
			}
		}
	}
	if closedN != 1 {
		t.Fatalf("OnClosed=%d", closedN)
	}
	recent := agg.Recent("BTCUSDT", 10, false)
	if len(recent) != 1 {
		t.Fatalf("recent=%d", len(recent))
	}
}

func TestBucketAlignment(t *testing.T) {
	agg := NewBarAggregator(5*time.Minute, 10)
	// 10:03 should land in 10:00 bucket
	ot := time.Date(2026, 10, 27, 10, 3, 0, 0, time.UTC)
	agg.Ingest1m(exchange.Kline{
		Symbol: "ETHUSDT", Interval: exchange.Interval1m,
		OpenTime: ot, Open: "1", High: "1", Low: "1", Close: "1", Volume: "1", Closed: true,
	})
	open := agg.Recent("ETHUSDT", 5, true)
	if len(open) != 1 || !open[0].OpenTime.Equal(time.Date(2026, 10, 27, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("bucket %+v", open)
	}
}
