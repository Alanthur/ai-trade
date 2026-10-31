package strategy

import (
	"context"
	"fmt"
	"testing"

	"ai-trade/internal/exchange"
)

func TestMACrossoverGoldenCross(t *testing.T) {
	s := NewMACrossover(MACrossoverConfig{
		Qty:               "0.001",
		Leverage:          5,
		FastPeriod:        3,
		SlowPeriod:        5,
		DisableRegimeGate: true,
	})
	// Declining then rising so fast crosses above slow.
	s.SeedCloses("BTCUSDT", []float64{10, 9, 8, 7, 6})

	ctx := context.Background()
	var got []Signal
	for i, c := range []float64{8, 10, 12} {
		sigs, err := s.OnKline(ctx, exchange.Kline{
			Symbol:   "BTCUSDT",
			Interval: exchange.Interval1m,
			Close:    fmt.Sprintf("%.4f", c),
			Closed:   true,
		})
		if err != nil {
			t.Fatalf("kline %d: %v", i, err)
		}
		got = append(got, sigs...)
	}
	if len(got) == 0 {
		t.Fatal("want golden-cross buy signal")
	}
	if got[0].Side != exchange.SideBuy {
		t.Fatalf("want buy, got %s", got[0].Side)
	}
}

func TestMACrossoverDeathCross(t *testing.T) {
	s := NewMACrossover(MACrossoverConfig{
		Qty:               "0.001",
		Leverage:          5,
		FastPeriod:        3,
		SlowPeriod:        5,
		DisableRegimeGate: true,
	})
	s.SeedCloses("BTCUSDT", []float64{6, 7, 8, 9, 10})

	ctx := context.Background()
	var got []Signal
	for _, c := range []float64{8, 6, 4} {
		sigs, err := s.OnKline(ctx, exchange.Kline{
			Symbol:   "BTCUSDT",
			Interval: exchange.Interval1m,
			Close:    fmt.Sprintf("%.4f", c),
			Closed:   true,
		})
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, sigs...)
	}
	if len(got) == 0 {
		t.Fatal("want death-cross signal")
	}
	if got[0].Side != exchange.SideSell {
		t.Fatalf("want sell, got %s", got[0].Side)
	}
}
