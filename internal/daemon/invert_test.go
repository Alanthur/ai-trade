package daemon

import (
	"testing"

	"ai-trade/internal/exchange"
	"ai-trade/internal/strategy"
)

func TestMaybeInvertSignalFlipsSide(t *testing.T) {
	a := &App{}
	b := &book{invert: true}
	sig := strategy.Signal{Side: exchange.SideBuy, Reason: "tick up", Qty: "0.001"}
	got := a.maybeInvertSignal(b, sig)
	if got.Side != exchange.SideSell {
		t.Fatalf("want sell, got %s", got.Side)
	}
	if got.Reason != "tick up [invert]" {
		t.Fatalf("reason=%q", got.Reason)
	}
	got2 := a.maybeInvertSignal(b, strategy.Signal{Side: exchange.SideSell, Reason: "tick down"})
	if got2.Side != exchange.SideBuy {
		t.Fatalf("want buy, got %s", got2.Side)
	}
}

func TestMaybeInvertSignalSkipsReduceOnlyAndNonInvert(t *testing.T) {
	a := &App{}
	sig := strategy.Signal{Side: exchange.SideBuy, ReduceOnly: true, Reason: "flat"}
	got := a.maybeInvertSignal(&book{invert: true}, sig)
	if got.Side != exchange.SideBuy || got.Reason != "flat" {
		t.Fatalf("reduce-only must not flip: %+v", got)
	}
	got2 := a.maybeInvertSignal(&book{invert: false}, strategy.Signal{Side: exchange.SideBuy, Reason: "x"})
	if got2.Side != exchange.SideBuy {
		t.Fatal("non-invert must keep side")
	}
}

func TestInvertSummaryListsMirroredBooks(t *testing.T) {
	a := &App{
		books: []*book{
			{id: "rsi_reversion", invert: false},
			{id: "tick_momentum", invert: true, stopLossBPS: 80, takeProfitBPS: 40},
			{id: "macd_cross", invert: true, stopLossBPS: 80, takeProfitBPS: 40},
		},
	}
	got := a.invertSummary()
	if got != "tick_momentum(sl=80/tp=40),macd_cross(sl=80/tp=40)" {
		t.Fatalf("summary=%q", got)
	}
}
