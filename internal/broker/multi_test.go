package broker

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"ai-trade/internal/exchange"
	"ai-trade/internal/paper"

	"github.com/shopspring/decimal"
)

func TestMultiBrokerPaperPlaceOnce(t *testing.T) {
	marks := paper.NewMapMarks()
	marks.Set("BTCUSDT", decimal.NewFromInt(50000))
	eng := paper.NewEngine(paper.EngineConfig{
		InitialEquity: decimal.NewFromInt(500),
		Fees:          paper.FeeConfig{TakerRate: decimal.RequireFromString("0.0004"), SlippageBPS: decimal.NewFromInt(4)},
		Marks:         marks,
		MaxLeverage:   100,
		StrategyID:    "test",
		Log:           slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	mb, err := NewMultiBroker(MultiConfig{
		Mode:       ModePaper,
		Configured: []string{"binance", "gate"},
		Engine:     eng,
		Log:        slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = mb.Place(context.Background(), exchange.OrderRequest{
		Symbol: "BTCUSDT", Side: exchange.SideBuy, Type: exchange.OrderTypeMarket, Qty: "0.001", Leverage: 5,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Shared ledger: one open only (not 2× fan-out).
	pos, ok := eng.Account().Position("BTCUSDT")
	if !ok || pos.Qty.IsZero() {
		t.Fatal("expected one paper position")
	}
}

func TestMultiBrokerStrategyAllowlist(t *testing.T) {
	marks := paper.NewMapMarks()
	marks.Set("BTCUSDT", decimal.NewFromInt(50000))
	eng := paper.NewEngine(paper.EngineConfig{
		InitialEquity: decimal.NewFromInt(500),
		Fees:          paper.FeeConfig{TakerRate: decimal.RequireFromString("0.0004"), SlippageBPS: decimal.NewFromInt(4)},
		Marks:         marks,
		MaxLeverage:   100,
		StrategyID:    "str",
		Log:           slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	mb, err := NewMultiBroker(MultiConfig{
		Mode:          ModePaper,
		Configured:    []string{"binance", "gate"},
		StrategyAllow: []string{"binance"},
		Engine:        eng,
		Log:           slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	got := mb.TargetsFor("BTCUSDT")
	if len(got) != 1 || got[0] != NameBinance {
		t.Fatalf("targets=%v", got)
	}
	got = mb.TargetsFor("SPYUSDT")
	if len(got) != 0 {
		t.Fatalf("binance-only allow must not route SPY, got %v", got)
	}
	_, err = mb.Place(context.Background(), exchange.OrderRequest{
		Symbol: "BTCUSDT", Side: exchange.SideBuy, Type: exchange.OrderTypeMarket, Qty: "0.001", Leverage: 5,
	})
	if err != nil {
		t.Fatal(err)
	}
}
