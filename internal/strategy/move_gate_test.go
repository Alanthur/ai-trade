package strategy

import (
	"context"
	"fmt"
	"testing"

	"ai-trade/internal/exchange"
)

func TestQtyNeededForMinMoveBTC100xExample(t *testing.T) {
	// 12 bps @ BTC 100k: qty_needed for 10 USDT = 10 / (0.0012 * 100000) ~= 0.08333
	// At 500U * 100x, max notional ~= 50k => max_qty ~= 0.5 >> needed
	q := QtyNeededForMinMove(BPSToFrac(12), 100000, 10)
	if q < 0.083 || q > 0.084 {
		t.Fatalf("qty_needed=%.6f want ~0.0833", q)
	}
	move := MoveUSDT(BPSToFrac(12), 100000, q)
	if move < 9.99 || move > 10.01 {
		t.Fatalf("move at needed=%.6f want 10", move)
	}
}

func TestEvaluateOpenMoveGateSkipSmall(t *testing.T) {
	// 12 bps on BTC @ 100000 with qty 0.001 → move = 0.0012 * 100000 * 0.001 = 0.12 << 10
	sig := Signal{MoveFrac: BPSToFrac(12), MoveKnown: true, Qty: "0.001"}
	dec := EvaluateOpenMoveGate(sig, 100000, 0.001, 10, 10)
	if dec.OK {
		t.Fatalf("expected skip, got OK move=%.6f", dec.MoveUSDT)
	}
	if dec.MoveUSDT < 0.11 || dec.MoveUSDT > 0.13 {
		t.Fatalf("move_usdt=%.6f want ~0.12", dec.MoveUSDT)
	}
}

func TestEvaluateOpenMoveGateAllowLarge(t *testing.T) {
	// Same 12 bps but qty 0.1 → move = 12 USDT >= 10
	sig := Signal{MoveFrac: BPSToFrac(12), MoveKnown: true}
	dec := EvaluateOpenMoveGate(sig, 100000, 0.1, 10, 10)
	if !dec.OK {
		t.Fatalf("expected allow: %s", dec.Reason)
	}
	if dec.MoveUSDT < 11.9 || dec.MoveUSDT > 12.1 {
		t.Fatalf("move_usdt=%.6f want ~12", dec.MoveUSDT)
	}
}

func TestEvaluateOpenMoveGateDisabled(t *testing.T) {
	sig := Signal{MoveFrac: BPSToFrac(1), MoveKnown: true}
	dec := EvaluateOpenMoveGate(sig, 100000, 0.001, 0, 10)
	if !dec.OK {
		t.Fatal("threshold 0 should disable gate")
	}
}

func TestEvaluateOpenMoveGatePolyNewsUsesEdgeProxy(t *testing.T) {
	// MoveKnown=false → proxy with 10 bps; qty 0.001 → 0.1 USDT << 10 → skip
	sig := Signal{MoveKnown: false}
	dec := EvaluateOpenMoveGate(sig, 100000, 0.001, 10, 10)
	if dec.OK {
		t.Fatalf("poly_news proxy should skip small move, got OK move=%.6f", dec.MoveUSDT)
	}
	// qty 0.1 → 10 USDT exactly → allow
	dec = EvaluateOpenMoveGate(sig, 100000, 0.1, 10, 10)
	if !dec.OK {
		t.Fatalf("expected allow at edge*qty: %s", dec.Reason)
	}
}

func TestMeanReversionSetsMoveFrac(t *testing.T) {
	s := NewMeanReversion(MeanReversionConfig{
		Qty: "0.001", Leverage: 5, MarkWindow: 5, ReversionBPS: 10,
		CooldownSec: -1, LossCooldownSec: -1, DisableRegimeGate: true,
	})
	s.SeedMarks("ETHUSDT", []float64{100, 100, 100, 100})
	sigs, err := s.OnMark(context.Background(), exchange.MarkPrice{Symbol: "ETHUSDT", Price: "100.20"})
	if err != nil {
		t.Fatal(err)
	}
	if len(sigs) != 1 || !sigs[0].MoveKnown {
		t.Fatalf("want MoveKnown signal, got %+v", sigs)
	}
	// ~20 bps stretch
	if sigs[0].MoveFrac < 0.0015 || sigs[0].MoveFrac > 0.0025 {
		t.Fatalf("MoveFrac=%v want ~0.002", sigs[0].MoveFrac)
	}
}

func TestTickMomentumSetsMoveFrac(t *testing.T) {
	s := NewTickMomentum(TickMomentumConfig{
		Qty: "0.001", Leverage: 5, TickWindow: 5, MomentumBPS: 10,
		CooldownSec: -1, LossCooldownSec: -1, DisableRegimeGate: true,
	})
	base := 100.0
	seed := make([]float64, 4)
	for i := range seed {
		seed[i] = base
	}
	s.SeedTicks("BTCUSDT", seed)
	sigs, err := s.OnTick(context.Background(), exchange.Tick{
		Symbol: "BTCUSDT", Price: fmt.Sprintf("%.4f", base*1.002),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sigs) != 1 || !sigs[0].MoveKnown || sigs[0].MoveFrac < 0.0015 {
		t.Fatalf("want MoveFrac~0.002, got %+v", sigs)
	}
}

func TestRangeBreakoutMoveIsDistanceTimesQty(t *testing.T) {
	s := NewRangeBreakout(RangeBreakoutConfig{
		Qty: "0.001", Leverage: 5, RangeBars: 3, BreakoutBPS: 0,
		CooldownSec: -1, LossCooldownSec: -1, DisableRegimeGate: true,
	})
	s.SeedBars("BTCUSDT",
		[]float64{101, 102, 103},
		[]float64{99, 98, 97},
		[]float64{100, 100, 100},
	)
	sigs, err := s.OnKline(context.Background(), exchange.Kline{
		Symbol: "BTCUSDT", Interval: exchange.Interval1m,
		High: "105", Low: "100", Close: "104", Closed: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sigs) != 1 || !sigs[0].MoveKnown {
		t.Fatalf("got %+v", sigs)
	}
	// dist = 104-103 = 1; frac = 1/104
	wantFrac := 1.0 / 104.0
	if abs(sigs[0].MoveFrac-wantFrac) > 1e-9 {
		t.Fatalf("MoveFrac=%v want %v", sigs[0].MoveFrac, wantFrac)
	}
	move := MoveUSDT(sigs[0].MoveFrac, 104, 0.001)
	// ≈ 0.001 USDT — well below default 10 gate
	if move >= 10 {
		t.Fatalf("fixture move should be tiny, got %v", move)
	}
}

func TestMACrossoverSetsMoveFrac(t *testing.T) {
	s := NewMACrossover(MACrossoverConfig{
		Qty: "0.001", Leverage: 5, FastPeriod: 2, SlowPeriod: 4,
		DisableRegimeGate: true,
	})
	// Seed so prevRel is short, then push a golden cross.
	s.SeedCloses("BTCUSDT", []float64{100, 99, 98, 97})
	ctx := context.Background()
	// Drive closes upward to cross.
	var got []Signal
	for _, c := range []string{"100", "102", "104", "106"} {
		sigs, err := s.OnKline(ctx, exchange.Kline{
			Symbol: "BTCUSDT", Interval: exchange.Interval1m, Close: c, Closed: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(sigs) > 0 {
			got = sigs
		}
	}
	if len(got) != 1 || !got[0].MoveKnown || got[0].MoveFrac <= 0 {
		t.Fatalf("want crossover with MoveFrac, got %+v", got)
	}
}

func abs(x float64) float64 {
	if x < 0 {
		return -x
	}
	return x
}
