package market

import (
	"testing"
	"time"

	"ai-trade/internal/exchange"
)

func TestAggregate1mTo5mDiscardsBuilding(t *testing.T) {
	agg := NewBarAggregator(5*time.Minute, 48)
	base := time.Date(2026, 10, 27, 10, 0, 0, 0, time.UTC)

	var closedN int
	agg.OnClosed = func(b OHLCBar) { closedN++ }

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
		if i < 4 {
			if got != nil {
				t.Fatalf("minute %d should not close 5m, got %+v", i, got)
			}
			if !agg.BuildingOpen("BTCUSDT") {
				t.Fatal("building buffer should exist mid-bucket")
			}
		}
		if i == 4 {
			if got == nil {
				t.Fatal("expected 5m close on 5th 1m bar")
			}
			if got.Open != "100" || got.Close != "108" || got.High != "120" || got.Low != "80" {
				t.Fatalf("ohlc %+v", got)
			}
			// Temp 1m/building buffer must be gone after close.
			if agg.BuildingOpen("BTCUSDT") {
				t.Fatal("building buffer must be discarded after 5m close")
			}
		}
	}
	if closedN != 1 {
		t.Fatalf("OnClosed=%d", closedN)
	}
	recent := agg.RecentOHLC("BTCUSDT", 10, false)
	if len(recent) != 1 {
		t.Fatalf("recent=%d", len(recent))
	}
}

func TestLookbackRollsOffOldOHLC(t *testing.T) {
	agg := NewBarAggregator(5*time.Minute, 3)
	base := time.Date(2026, 10, 27, 10, 0, 0, 0, time.UTC)
	for bucket := 0; bucket < 5; bucket++ {
		for m := 0; m < 5; m++ {
			ot := base.Add(time.Duration(bucket*5+m) * time.Minute)
			agg.Ingest1m(exchange.Kline{
				Symbol: "ETHUSDT", Interval: exchange.Interval1m,
				OpenTime: ot, Open: "1", High: "2", Low: "0.5", Close: "1.5", Closed: true,
			})
		}
	}
	got := agg.RecentOHLC("ETHUSDT", 100, false)
	if len(got) != 3 {
		t.Fatalf("want lookback 3, got %d", len(got))
	}
	wantStart := base.Add(2 * 5 * time.Minute) // buckets 0,1 rolled off
	if !got[0].OpenTime.Equal(wantStart) {
		t.Fatalf("oldest kept=%s want %s", got[0].OpenTime, wantStart)
	}
}

func TestBucketAlignment(t *testing.T) {
	agg := NewBarAggregator(5*time.Minute, 10)
	ot := time.Date(2026, 10, 27, 10, 3, 0, 0, time.UTC)
	agg.Ingest1m(exchange.Kline{
		Symbol: "ETHUSDT", Interval: exchange.Interval1m,
		OpenTime: ot, Open: "1", High: "1", Low: "1", Close: "1", Closed: true,
	})
	open := agg.RecentOHLC("ETHUSDT", 5, true)
	if len(open) != 1 || !open[0].OpenTime.Equal(time.Date(2026, 10, 27, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("bucket %+v", open)
	}
}
