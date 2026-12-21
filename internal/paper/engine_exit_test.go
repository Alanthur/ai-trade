package paper

import (
	"errors"
	"testing"
	"time"

	"ai-trade/internal/exchange"

	"github.com/shopspring/decimal"
)

type fixedMark struct{ px decimal.Decimal }

func (f fixedMark) Mark(exchange.Symbol) (decimal.Decimal, bool) { return f.px, true }

func TestStopLossAbsBypassesMinClose(t *testing.T) {
	mark := decimal.NewFromInt(100)
	eng := NewEngine(EngineConfig{
		InitialEquity:        decimal.NewFromInt(500),
		Fees:                 FeeConfig{TakerRate: decimal.RequireFromString("0.0004"), SlippageBPS: decimal.Zero},
		Marks:                fixedMark{px: mark},
		MinCloseAbsPnLUSDT:   decimal.NewFromInt(10),
		StopLossAbsPnLUSDT:   decimal.NewFromInt(5),
		MinOpenTargetPnLUSDT: decimal.Zero,
	})
	_, err := eng.Place(exchange.OrderRequest{
		Symbol: "BTCUSDT", Side: exchange.SideBuy, Type: exchange.OrderTypeMarket,
		Qty: "1", Leverage: 5,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Drop mark so unrealized ~ -8 (between stop 5 and min_close 10).
	eng.UpdateMark("BTCUSDT", decimal.NewFromInt(92))
	eng.marks = fixedMark{px: decimal.NewFromInt(92)}
	ack, err := eng.Place(exchange.OrderRequest{
		Symbol: "BTCUSDT", Side: exchange.SideSell, Type: exchange.OrderTypeMarket,
		Qty: "1", ReduceOnly: true,
	})
	if err != nil {
		t.Fatalf("stop should allow close: %v", err)
	}
	if ack.Message != "close" {
		t.Fatalf("want close, got %s", ack.Message)
	}
}

func TestStopLossBPSBypassesMinClose(t *testing.T) {
	// Entry ~100, qty 1 → notional 100. Drop to 96.5 → ~-3.5% = -350 bps >> 30 bps stop,
	// but |realized| ~3.5 USDT < min_close 10 → abs gate would block without bps bypass.
	mark := decimal.NewFromInt(100)
	eng := NewEngine(EngineConfig{
		InitialEquity:        decimal.NewFromInt(500),
		Fees:                 FeeConfig{TakerRate: decimal.Zero, SlippageBPS: decimal.Zero},
		Marks:                fixedMark{px: mark},
		MinCloseAbsPnLUSDT:   decimal.NewFromInt(10),
		StopLossBPS:          decimal.NewFromInt(30),
		MinOpenTargetPnLUSDT: decimal.Zero,
	})
	_, err := eng.Place(exchange.OrderRequest{
		Symbol: "BTCUSDT", Side: exchange.SideBuy, Type: exchange.OrderTypeMarket,
		Qty: "1", Leverage: 5,
	})
	if err != nil {
		t.Fatal(err)
	}
	eng.UpdateMark("BTCUSDT", decimal.RequireFromString("96.5"))
	eng.marks = fixedMark{px: decimal.RequireFromString("96.5")}
	ack, err := eng.Place(exchange.OrderRequest{
		Symbol: "BTCUSDT", Side: exchange.SideSell, Type: exchange.OrderTypeMarket,
		Qty: "1", ReduceOnly: true,
	})
	if err != nil {
		t.Fatalf("bps stop should allow close below min_close: %v", err)
	}
	if ack.Message != "close" {
		t.Fatalf("want close, got %s", ack.Message)
	}
}

func TestScratchStillBlockedWithoutStop(t *testing.T) {
	mark := decimal.NewFromInt(100)
	eng := NewEngine(EngineConfig{
		InitialEquity:        decimal.NewFromInt(500),
		Fees:                 FeeConfig{TakerRate: decimal.RequireFromString("0.0004"), SlippageBPS: decimal.Zero},
		Marks:                fixedMark{px: mark},
		MinCloseAbsPnLUSDT:   decimal.NewFromInt(10),
		StopLossAbsPnLUSDT:   decimal.Zero,
		StopLossBPS:          decimal.Zero,
		MinOpenTargetPnLUSDT: decimal.Zero,
	})
	_, err := eng.Place(exchange.OrderRequest{
		Symbol: "BTCUSDT", Side: exchange.SideBuy, Type: exchange.OrderTypeMarket,
		Qty: "0.01", Leverage: 5,
	})
	if err != nil {
		t.Fatal(err)
	}
	eng.UpdateMark("BTCUSDT", decimal.RequireFromString("100.1"))
	eng.marks = fixedMark{px: decimal.RequireFromString("100.1")}
	_, err = eng.Place(exchange.OrderRequest{
		Symbol: "BTCUSDT", Side: exchange.SideSell, Type: exchange.OrderTypeMarket,
		Qty: "0.01", ReduceOnly: true,
	})
	if err == nil {
		t.Fatal("want SkipCloseError for scratch profit below min_close")
	}
	if _, ok := err.(*SkipCloseError); !ok {
		t.Fatalf("want SkipCloseError, got %T %v", err, err)
	}
}

func TestMinHoldBlocksAllClosesIncludingStop(t *testing.T) {
	clock := &exchange.FixedClock{T: time.Date(2026, 10, 29, 12, 0, 0, 0, time.UTC)}
	mark := decimal.NewFromInt(100)
	eng := NewEngine(EngineConfig{
		InitialEquity:        decimal.NewFromInt(500),
		Fees:                 FeeConfig{TakerRate: decimal.Zero, SlippageBPS: decimal.Zero},
		Marks:                fixedMark{px: mark},
		Clock:                clock,
		MinCloseAbsPnLUSDT:   decimal.NewFromInt(10),
		StopLossBPS:          decimal.NewFromInt(30),
		MinHold:              60 * time.Second,
		MinOpenTargetPnLUSDT: decimal.Zero,
	})
	_, err := eng.Place(exchange.OrderRequest{
		Symbol: "BTCUSDT", Side: exchange.SideBuy, Type: exchange.OrderTypeMarket,
		Qty: "1", Leverage: 5,
	})
	if err != nil {
		t.Fatal(err)
	}
	pos, ok := eng.Account().Position("BTCUSDT")
	if !ok || pos.OpenedAt.IsZero() {
		t.Fatal("want OpenedAt set on open")
	}

	// Deep loss that would trip bps stop — still blocked before min_hold.
	eng.UpdateMark("BTCUSDT", decimal.NewFromInt(90))
	eng.marks = fixedMark{px: decimal.NewFromInt(90)}
	clock.Advance(5 * time.Second) // classic flash-close window from 10-28 autopsy
	_, err = eng.Place(exchange.OrderRequest{
		Symbol: "BTCUSDT", Side: exchange.SideSell, Type: exchange.OrderTypeMarket,
		Qty: "1", ReduceOnly: true,
	})
	if err == nil {
		t.Fatal("want SkipMinHoldError within min_hold even for stop")
	}
	var hold *SkipMinHoldError
	if !errors.As(err, &hold) {
		t.Fatalf("want SkipMinHoldError, got %T %v", err, err)
	}
	if _, ok := eng.Account().Position("BTCUSDT"); !ok {
		t.Fatal("position must remain")
	}

	// After min_hold, bps stop may close even though |realized| < min_close.
	clock.Advance(60 * time.Second)
	ack, err := eng.Place(exchange.OrderRequest{
		Symbol: "BTCUSDT", Side: exchange.SideSell, Type: exchange.OrderTypeMarket,
		Qty: "1", ReduceOnly: true,
	})
	if err != nil {
		t.Fatalf("after min_hold stop should close: %v", err)
	}
	if ack.Message != "close" {
		t.Fatalf("want close, got %s", ack.Message)
	}
}

func TestPnLBPS(t *testing.T) {
	got := PnLBPS(decimal.NewFromInt(100), decimal.NewFromInt(1), decimal.NewFromInt(-3))
	want := decimal.NewFromInt(-300)
	if !got.Equal(want) {
		t.Fatalf("got %s want %s", got, want)
	}
	if !PnLBPS(decimal.Zero, decimal.NewFromInt(1), decimal.NewFromInt(1)).IsZero() {
		t.Fatal("zero notional → 0 bps")
	}
}

func TestOnlyProtectiveStopMayBypassHold(t *testing.T) {
	e := NewEngine(EngineConfig{MinHold: time.Hour, StopBypassMinHold: true, StopLossBPS: decimal.NewFromInt(40), TakeProfitBPS: decimal.NewFromInt(80), MinCloseAbsPnLUSDT: decimal.NewFromInt(10)})
	req := exchange.OrderRequest{Symbol: "BTCUSDT", Side: exchange.SideBuy, Qty: "1"}
	e.UpdateMark(req.Symbol, decimal.NewFromInt(100))
	if _, err := e.Place(req); err != nil {
		t.Fatal(err)
	}
	req.Side = exchange.SideSell
	req.ReduceOnly = true
	for _, px := range []string{"100", "102"} {
		e.UpdateMark(req.Symbol, decimal.RequireFromString(px))
		var wait *SkipMinHoldError
		if _, err := e.Place(req); !errors.As(err, &wait) {
			t.Fatalf("premature close at %s: %v", px, err)
		}
	}
	e.UpdateMark(req.Symbol, decimal.RequireFromString("99.74"))
	p, _ := e.Account().Position(req.Symbol)
	net := e.Fees().ProjectedNet(p, p.Qty)
	ack, err := e.Place(req)
	if err != nil || ack.Message != "close" {
		t.Fatalf("protective close: %v", err)
	}
	if !net.Equal(e.Account().Equity().Sub(decimal.NewFromInt(500))) {
		t.Fatal("net exit and filled cost disagree")
	}
}

func TestDiscountCannotBeResizedBackUp(t *testing.T) {
	d := decimal.NewFromInt
	p := PlanOpenForMinMove(decimal.NewFromFloat(.001), d(100), d(500), d(5), decimal.NewFromFloat(.005), DefaultFees(), 10, 10, d(2000))
	p.ApplyDiscount(decimal.NewFromFloat(.4))
	if !p.Skip || p.QtyCapped.String() != "4" || p.MoveAtQty.String() != "2" {
		t.Fatalf("below floor: %+v", p)
	}
	p = PlanOpenForMinMove(d(30), d(100), d(500), d(5), decimal.NewFromFloat(.005), DefaultFees(), 10, 10, d(3000))
	p.ApplyDiscount(decimal.NewFromFloat(.4))
	if p.Skip || p.QtyCapped.String() != "12" {
		t.Fatalf("discount missing: %+v", p)
	}
}
