package paper

import (
	"errors"
	"testing"

	"ai-trade/internal/exchange"
	"ai-trade/internal/risk"

	"github.com/shopspring/decimal"
)

func TestOpenCloseRoundTrip(t *testing.T) {
	marks := NewMapMarks()
	marks.Set("BTCUSDT", decimal.NewFromInt(100000))
	guard := risk.NewGuard(risk.Default())
	eng := NewEngine(EngineConfig{
		InitialEquity: decimal.NewFromInt(500),
		Marks:         marks,
		Risk:          guard,
		MaxLeverage:   100,
		// Tiny fixture move; gates covered by dedicated tests below.
		MinCloseAbsPnLUSDT:   decimal.Zero,
		MinOpenTargetPnLUSDT: decimal.Zero,
	})

	ack, err := eng.Place(exchange.OrderRequest{
		Symbol:   "BTCUSDT",
		Side:     exchange.SideBuy,
		Type:     exchange.OrderTypeMarket,
		Qty:      "0.001",
		Leverage: 5,
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if ack.Status != "filled" {
		t.Fatalf("status=%s", ack.Status)
	}
	pos, ok := eng.Account().Position("BTCUSDT")
	if !ok || !pos.Qty.Equal(decimal.RequireFromString("0.001")) {
		t.Fatalf("position after open: ok=%v qty=%v", ok, pos.Qty)
	}

	if ack.RealizedPnL == "" {
		t.Fatal("open ack missing RealizedPnL")
	}
	if ack.Fee == "" {
		t.Fatal("open ack missing Fee")
	}
	if ack.Message != "open" {
		t.Fatalf("open action=%s", ack.Message)
	}

	marks.Set("BTCUSDT", decimal.NewFromInt(100100))
	eng.UpdateMark("BTCUSDT", decimal.NewFromInt(100100))

	ack2, err := eng.Place(exchange.OrderRequest{
		Symbol:     "BTCUSDT",
		Side:       exchange.SideSell,
		Type:       exchange.OrderTypeMarket,
		Qty:        "0.001",
		ReduceOnly: true,
	})
	if err != nil {
		t.Fatalf("close: %v", err)
	}
	if ack2.Message != "close" {
		t.Fatalf("close action=%s", ack2.Message)
	}
	if ack2.RealizedPnL == "" {
		t.Fatal("close ack missing RealizedPnL")
	}
	pnl, err := decimal.NewFromString(ack2.RealizedPnL)
	if err != nil {
		t.Fatalf("parse realized: %v", err)
	}
	if pnl.IsZero() {
		t.Fatalf("expected non-zero realized on close, got %s", ack2.RealizedPnL)
	}
	if _, ok := eng.Account().Position("BTCUSDT"); ok {
		t.Fatal("expected no position after close")
	}
	if eng.Account().Equity().LessThanOrEqual(decimal.Zero) {
		t.Fatalf("equity vanished: %s", eng.Account().Equity())
	}
}

func TestDrawdownBlocksOpen(t *testing.T) {
	marks := NewMapMarks()
	marks.Set("BTCUSDT", decimal.NewFromInt(100000))
	guard := risk.NewGuard(risk.Config{
		MaxDrawdownPct: decimal.NewFromInt(20),
		MaxLeverage:    100,
	})
	eng := NewEngine(EngineConfig{
		InitialEquity:        decimal.NewFromInt(500),
		Marks:                marks,
		Risk:                 guard,
		MaxLeverage:          100,
		MinCloseAbsPnLUSDT:   decimal.Zero,
		MinOpenTargetPnLUSDT: decimal.Zero,
	})

	// Force peak high then crash equity via balance haircut.
	eng.Account().mu.Lock()
	eng.Account().PeakEquity = decimal.NewFromInt(500)
	eng.Account().Balance = decimal.NewFromInt(390) // 22% DD from 500
	eng.Account().mu.Unlock()

	_, err := eng.Place(exchange.OrderRequest{
		Symbol:   "BTCUSDT",
		Side:     exchange.SideBuy,
		Type:     exchange.OrderTypeMarket,
		Qty:      "0.001",
		Leverage: 5,
	})
	if err == nil {
		t.Fatal("expected drawdown block")
	}
}

func TestLeverageCap(t *testing.T) {
	marks := NewMapMarks()
	marks.Set("ETHUSDT", decimal.NewFromInt(3000))
	eng := NewEngine(EngineConfig{
		InitialEquity:        decimal.NewFromInt(500),
		Marks:                marks,
		Risk:                 risk.NewGuard(risk.Default()),
		MaxLeverage:          100,
		MinCloseAbsPnLUSDT:   decimal.Zero,
		MinOpenTargetPnLUSDT: decimal.Zero,
	})
	_, err := eng.Place(exchange.OrderRequest{
		Symbol:   "ETHUSDT",
		Side:     exchange.SideBuy,
		Type:     exchange.OrderTypeMarket,
		Qty:      "0.01",
		Leverage: 101,
	})
	if err == nil {
		t.Fatal("expected leverage rejection")
	}
}

func TestSkipCloseBelowMinAbsPnL(t *testing.T) {
	marks := NewMapMarks()
	marks.Set("BTCUSDT", decimal.NewFromInt(100000))
	eng := NewEngine(EngineConfig{
		InitialEquity:        decimal.NewFromInt(5000),
		Marks:                marks,
		Risk:                 risk.NewGuard(risk.Default()),
		MaxLeverage:          100,
		MinCloseAbsPnLUSDT:   decimal.NewFromInt(10),
		MinOpenTargetPnLUSDT: decimal.Zero, // open with exact qty for this test
		MinEdgeBPS:           decimal.Zero,
	})

	_, err := eng.Place(exchange.OrderRequest{
		Symbol: "BTCUSDT", Side: exchange.SideBuy, Type: exchange.OrderTypeMarket,
		Qty: "0.01", Leverage: 5,
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}

	// Scratch move: 0.01 * 50 = 0.5 USDT gross << 10.
	marks.Set("BTCUSDT", decimal.NewFromInt(100050))
	eng.UpdateMark("BTCUSDT", decimal.NewFromInt(100050))

	_, err = eng.Place(exchange.OrderRequest{
		Symbol: "BTCUSDT", Side: exchange.SideSell, Type: exchange.OrderTypeMarket,
		Qty: "0.01", ReduceOnly: true,
	})
	if err == nil {
		t.Fatal("expected skip-close below min abs PnL")
	}
	var skip *SkipCloseError
	if !errors.As(err, &skip) {
		t.Fatalf("want SkipCloseError, got %T %v", err, err)
	}
	if _, ok := eng.Account().Position("BTCUSDT"); !ok {
		t.Fatal("position should still be held after skip")
	}

	// Large enough move: 0.01 * 2000 = 20 USDT gross > 10.
	marks.Set("BTCUSDT", decimal.NewFromInt(102000))
	eng.UpdateMark("BTCUSDT", decimal.NewFromInt(102000))
	ack, err := eng.Place(exchange.OrderRequest{
		Symbol: "BTCUSDT", Side: exchange.SideSell, Type: exchange.OrderTypeMarket,
		Qty: "0.01", ReduceOnly: true,
	})
	if err != nil {
		t.Fatalf("close after large move: %v", err)
	}
	if ack.Message != "close" {
		t.Fatalf("action=%s", ack.Message)
	}
}

func TestOpenSoftSizingWithinMargin(t *testing.T) {
	marks := NewMapMarks()
	marks.Set("BTCUSDT", decimal.NewFromInt(100000))
	eng := NewEngine(EngineConfig{
		InitialEquity:        decimal.NewFromInt(5000),
		Marks:                marks,
		Risk:                 risk.NewGuard(risk.Default()),
		MaxLeverage:          100,
		MinCloseAbsPnLUSDT:   decimal.Zero,
		MinOpenTargetPnLUSDT: decimal.NewFromInt(10),
		MinEdgeBPS:           decimal.NewFromInt(10), // 10 bps
	})

	// Request dust qty; soft size-up to qty = 10 / (100000 * 0.001) = 0.1 (fits in 5000 equity).
	ack, err := eng.Place(exchange.OrderRequest{
		Symbol: "BTCUSDT", Side: exchange.SideBuy, Type: exchange.OrderTypeMarket,
		Qty: "0.001", Leverage: 5,
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	got, err := decimal.NewFromString(ack.FilledQty)
	if err != nil {
		t.Fatal(err)
	}
	want := MinOpenQty(decimal.NewFromInt(100000), decimal.NewFromInt(10), decimal.NewFromInt(10))
	if !got.Equal(want) {
		t.Fatalf("sized qty=%s want %s", got, want)
	}
}

func TestOpenSoftSizingCapsAtMargin(t *testing.T) {
	marks := NewMapMarks()
	marks.Set("BTCUSDT", decimal.NewFromInt(100000))
	// 500U book: target size-up to 0.1 needs ~2000 margin — must cap, not blow up.
	eng := NewEngine(EngineConfig{
		InitialEquity:        decimal.NewFromInt(500),
		Marks:                marks,
		Risk:                 risk.NewGuard(risk.Default()),
		MaxLeverage:          100,
		MinCloseAbsPnLUSDT:   decimal.Zero,
		MinOpenTargetPnLUSDT: decimal.NewFromInt(10),
		MinEdgeBPS:           decimal.NewFromInt(10),
	})
	ack, err := eng.Place(exchange.OrderRequest{
		Symbol: "BTCUSDT", Side: exchange.SideBuy, Type: exchange.OrderTypeMarket,
		Qty: "0.001", Leverage: 5,
	})
	if err != nil {
		t.Fatalf("open should succeed with soft cap, got: %v", err)
	}
	got, err := decimal.NewFromString(ack.FilledQty)
	if err != nil {
		t.Fatal(err)
	}
	ideal := MinOpenQty(decimal.NewFromInt(100000), decimal.NewFromInt(10), decimal.NewFromInt(10))
	if !got.LessThan(ideal) {
		t.Fatalf("expected soft cap below ideal %s, got %s", ideal, got)
	}
	if !got.GreaterThanOrEqual(decimal.RequireFromString("0.001")) {
		t.Fatalf("qty shrunk below request: %s", got)
	}
}

func TestMinOpenQtyHelper(t *testing.T) {
	q := MinOpenQty(decimal.NewFromInt(100000), decimal.NewFromInt(10), decimal.NewFromInt(10))
	// 10 / (100000 * 0.001) = 0.1
	if !q.Equal(decimal.RequireFromString("0.1")) {
		t.Fatalf("got %s", q)
	}
	if !MinOpenQty(decimal.Zero, decimal.NewFromInt(10), decimal.NewFromInt(10)).IsZero() {
		t.Fatal("zero mark should yield zero")
	}
	maxQ := MaxAffordableQty(
		decimal.NewFromInt(100000), decimal.NewFromInt(500),
		decimal.RequireFromString("0.0004"), decimal.NewFromInt(4), 5,
	)
	if !maxQ.GreaterThan(decimal.Zero) || !maxQ.LessThan(decimal.RequireFromString("0.1")) {
		t.Fatalf("max affordable unexpected: %s", maxQ)
	}
}
