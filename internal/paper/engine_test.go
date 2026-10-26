package paper

import (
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
		InitialEquity: decimal.NewFromInt(500),
		Marks:         marks,
		Risk:          guard,
		MaxLeverage:   100,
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
		InitialEquity: decimal.NewFromInt(500),
		Marks:         marks,
		Risk:          risk.NewGuard(risk.Default()),
		MaxLeverage:   100,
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
