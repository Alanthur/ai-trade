package paper

import (
	"testing"

	"ai-trade/internal/exchange"

	"github.com/shopspring/decimal"
)

type fixedMark struct{ px decimal.Decimal }

func (f fixedMark) Mark(exchange.Symbol) (decimal.Decimal, bool) { return f.px, true }

func TestStopLossBypassesMinClose(t *testing.T) {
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

func TestScratchStillBlockedWithoutStop(t *testing.T) {
	mark := decimal.NewFromInt(100)
	eng := NewEngine(EngineConfig{
		InitialEquity:        decimal.NewFromInt(500),
		Fees:                 FeeConfig{TakerRate: decimal.RequireFromString("0.0004"), SlippageBPS: decimal.Zero},
		Marks:                fixedMark{px: mark},
		MinCloseAbsPnLUSDT:   decimal.NewFromInt(10),
		StopLossAbsPnLUSDT:   decimal.Zero,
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
