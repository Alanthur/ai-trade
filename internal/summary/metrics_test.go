package summary

import (
	"testing"
	"time"

	"ai-trade/internal/exchange"
	"ai-trade/internal/paper"
)

func TestComputeWinRateAndFees(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	day := time.Date(2026, 10, 26, 12, 0, 0, 0, loc)

	fills := []paper.Fill{
		{
			StrategyID: "ma_crossover", Symbol: "BTCUSDT", Side: exchange.SideBuy, Action: "open",
			Fee: "0.10", Slippage: "0.01", Realized: "0",
			Time: time.Date(2026, 10, 26, 10, 0, 0, 0, loc),
		},
		{
			StrategyID: "ma_crossover", Symbol: "BTCUSDT", Side: exchange.SideSell, Action: "close",
			Fee: "0.10", Slippage: "0.01", Realized: "1.50",
			Time: time.Date(2026, 10, 26, 11, 0, 0, 0, loc),
		},
		{
			StrategyID: "tick_momentum", Symbol: "ETHUSDT", Side: exchange.SideSell, Action: "close",
			Fee: "0.05", Slippage: "0.02", Realized: "-0.50",
			Time: time.Date(2026, 10, 26, 12, 0, 0, 0, loc),
		},
		// Outside day — ignored
		{
			Symbol: "BTCUSDT", Action: "close", Fee: "9", Realized: "9",
			Time: time.Date(2026, 10, 25, 23, 0, 0, 0, loc),
		},
	}

	eq := []paper.EquityRecord{
		{Snapshot: paper.Snapshot{Equity: "500", Balance: "500"}, RecordedAt: time.Date(2026, 10, 26, 10, 0, 0, 0, loc)},
		{Snapshot: paper.Snapshot{Equity: "480", Balance: "480"}, RecordedAt: time.Date(2026, 10, 26, 11, 0, 0, 0, loc)},
		{Snapshot: paper.Snapshot{
			Equity: "490", Balance: "490",
			Positions: []paper.PositionView{{Symbol: "ETHUSDT", Side: "long", Qty: "0.1"}},
		}, RecordedAt: time.Date(2026, 10, 26, 12, 0, 0, 0, loc)},
	}

	m := Compute(Input{Fills: fills, Equity: eq, Date: day, Loc: loc, DayCut: "local"})
	if m.FillCount != 3 {
		t.Fatalf("fill_count=%d want 3", m.FillCount)
	}
	if m.ClosedTradeCount != 2 {
		t.Fatalf("closed=%d want 2", m.ClosedTradeCount)
	}
	if m.WinCount != 1 || m.LossCount != 1 {
		t.Fatalf("wins=%d losses=%d", m.WinCount, m.LossCount)
	}
	if m.WinRate != "0.5000" {
		t.Fatalf("win_rate=%s want 0.5000", m.WinRate)
	}
	if m.TotalFees != "0.25000000" {
		t.Fatalf("fees=%s", m.TotalFees)
	}
	// Peak 500 → trough 480 = 4% DD
	if m.MaxDrawdownPct != "4.0000" {
		t.Fatalf("max_dd=%s want 4.0000", m.MaxDrawdownPct)
	}
	if len(m.OpenPositions) != 1 || m.OpenPositions[0].Symbol != "ETHUSDT" {
		t.Fatalf("open positions: %+v", m.OpenPositions)
	}
	if len(m.ByStrategy) != 2 {
		t.Fatalf("by_strategy=%d want 2: %+v", len(m.ByStrategy), m.ByStrategy)
	}
}

func TestDayWindowLocal(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	start, end := DayWindow(time.Date(2026, 10, 26, 19, 30, 0, 0, loc), loc)
	if start.Hour() != 0 || end.Sub(start) != 24*time.Hour {
		t.Fatalf("window %s — %s", start, end)
	}
	if FormatDate(start, loc) != "2026-10-26" {
		t.Fatalf("date=%s", FormatDate(start, loc))
	}
}
