package strategy

import (
	"context"
	"testing"
	"time"

	"ai-trade/internal/exchange"
)

func TestBreakoutNeedsNextCloseOutsideOriginalRange(t *testing.T) {
	for _, tc := range []struct {
		close         string
		minutes, want int
	}{
		{"101.5", 1, 1}, {"99.5", 1, 0}, {"101.5", 2, 0},
	} {
		s := NewRangeBreakout(RangeBreakoutConfig{RangeBars: 3, ConfirmBreakout: true, DisableRegimeGate: true, BreakoutBPS: 10})
		s.SeedBars("ETHUSDT", []float64{100, 100, 100}, []float64{99, 99, 99}, []float64{99, 99, 99})
		k := exchange.Kline{Symbol: "ETHUSDT", Closed: true, High: "102", Low: "100", Close: "102", CloseTime: time.Unix(1800, 0)}
		if first, _ := s.OnKline(context.Background(), k); len(first) != 0 {
			t.Fatal("traded unconfirmed close")
		}
		k.CloseTime = k.CloseTime.Add(time.Duration(tc.minutes) * time.Minute)
		k.Close = tc.close
		second, err := s.OnKline(context.Background(), k)
		if err != nil || len(second) != tc.want {
			t.Fatalf("case %+v: %+v %v", tc, second, err)
		}
	}
}

func TestTickHistoryUpdatesDuringCooldown(t *testing.T) {
	s := NewTickMomentum(TickMomentumConfig{TickWindow: 4, CooldownSec: 10, MomentumBPS: 20, DisableRegimeGate: true})
	now := time.Unix(1800, 0)
	s.SeedTicks("BTCUSDT", []float64{100, 100, 100})
	s.lastFire["BTCUSDT"] = now
	for i := 1; i <= 11; i++ {
		got, err := s.OnTick(context.Background(), exchange.Tick{Symbol: "BTCUSDT", Price: "102", EventTime: now.Add(time.Duration(i) * time.Second)})
		if err != nil || len(got) != 0 {
			t.Fatal("stale pre-cooldown ticks produced an entry", i, got, err)
		}
	}
}
