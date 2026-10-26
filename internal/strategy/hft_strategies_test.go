package strategy

import (
	"context"
	"fmt"
	"testing"

	"ai-trade/internal/exchange"
)

func TestTickMomentumBurst(t *testing.T) {
	s := NewTickMomentum(TickMomentumConfig{
		Qty: "0.001", Leverage: 5, TickWindow: 5, MomentumBPS: 10,
	})
	base := 100.0
	seed := make([]float64, 4)
	for i := range seed {
		seed[i] = base
	}
	s.SeedTicks("BTCUSDT", seed)

	ctx := context.Background()
	// +20 bps move over window → buy
	sigs, err := s.OnTick(ctx, exchange.Tick{Symbol: "BTCUSDT", Price: fmt.Sprintf("%.4f", base*1.002)})
	if err != nil {
		t.Fatal(err)
	}
	if len(sigs) != 1 || sigs[0].Side != exchange.SideBuy {
		t.Fatalf("want buy, got %+v", sigs)
	}
	// Same direction again → no re-fire
	sigs, err = s.OnTick(ctx, exchange.Tick{Symbol: "BTCUSDT", Price: fmt.Sprintf("%.4f", base*1.003)})
	if err != nil {
		t.Fatal(err)
	}
	if len(sigs) != 0 {
		t.Fatalf("want no re-fire, got %+v", sigs)
	}
}

func TestMeanReversionFade(t *testing.T) {
	s := NewMeanReversion(MeanReversionConfig{
		Qty: "0.001", Leverage: 5, MarkWindow: 5, ReversionBPS: 10,
	})
	s.SeedMarks("ETHUSDT", []float64{100, 100, 100, 100})
	ctx := context.Background()
	// Stretch high → short
	sigs, err := s.OnMark(ctx, exchange.MarkPrice{Symbol: "ETHUSDT", Price: "100.20"})
	if err != nil {
		t.Fatal(err)
	}
	if len(sigs) != 1 || sigs[0].Side != exchange.SideSell {
		t.Fatalf("want sell fade, got %+v", sigs)
	}
}

func TestRangeBreakoutUp(t *testing.T) {
	s := NewRangeBreakout(RangeBreakoutConfig{
		Qty: "0.001", Leverage: 5, RangeBars: 3, BreakoutBPS: 0,
	})
	s.SeedBars("BTCUSDT",
		[]float64{101, 102, 103},
		[]float64{99, 98, 97},
		[]float64{100, 100, 100},
	)
	ctx := context.Background()
	sigs, err := s.OnKline(ctx, exchange.Kline{
		Symbol: "BTCUSDT", Interval: exchange.Interval1m,
		High: "105", Low: "100", Close: "104", Closed: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sigs) != 1 || sigs[0].Side != exchange.SideBuy {
		t.Fatalf("want breakout buy, got %+v", sigs)
	}
}
