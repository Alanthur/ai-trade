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

func TestComputePoolEndEquitySumsStrategyBooks(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	day := time.Date(2026, 11, 1, 12, 0, 0, 0, loc)

	// Interleaved books: last chronological row is ma_crossover=500 flat — old bug
	// would report end_equity=500 / no positions and miss mean_reversion's open.
	eq := []paper.EquityRecord{
		{
			StrategyID: "mean_reversion",
			Snapshot: paper.Snapshot{
				Equity: "480", Balance: "470", UnrealizedPnL: "10",
				Positions: []paper.PositionView{{Symbol: "BTCUSDT", Side: "long", Qty: "0.001"}},
			},
			RecordedAt: time.Date(2026, 11, 1, 20, 17, 0, 0, loc),
		},
		{
			StrategyID: "ma_crossover",
			Snapshot:   paper.Snapshot{Equity: "500", Balance: "500", UnrealizedPnL: "0"},
			RecordedAt: time.Date(2026, 11, 1, 21, 0, 0, 0, loc),
		},
		{
			StrategyID: "rsi_reversion",
			Snapshot:   paper.Snapshot{Equity: "490", Balance: "490", UnrealizedPnL: "0"},
			RecordedAt: time.Date(2026, 11, 1, 18, 0, 0, 0, loc),
		},
	}

	m := Compute(Input{Equity: eq, Date: day, Loc: loc, DayCut: "local"})
	if m.EndEquity != "1470.00000000" { // 480+500+490
		t.Fatalf("pool end_equity=%s want 1470", m.EndEquity)
	}
	if len(m.OpenPositions) != 1 || m.OpenPositions[0].Symbol != "BTCUSDT" || m.OpenPositions[0].StrategyID != "mean_reversion" {
		t.Fatalf("open positions: %+v", m.OpenPositions)
	}
	if len(m.ByStrategyEnd) != 3 {
		t.Fatalf("by_strategy_end=%d want 3: %+v", len(m.ByStrategyEnd), m.ByStrategyEnd)
	}
}

func TestComputePoolFallsBackToAllLatestBooks(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	day := time.Date(2026, 11, 1, 12, 0, 0, 0, loc)
	books := []paper.BookLatest{
		{StrategyID: "a", Snapshot: paper.Snapshot{Equity: "500", Balance: "500"}},
		{StrategyID: "b", Snapshot: paper.Snapshot{
			Equity: "450", Balance: "440", UnrealizedPnL: "10",
			Positions: []paper.PositionView{{Symbol: "ETHUSDT", Side: "short", Qty: "0.01"}},
		}},
	}
	m := Compute(Input{LatestBooks: books, Date: day, Loc: loc})
	if m.EndEquity != "950.00000000" {
		t.Fatalf("end=%s", m.EndEquity)
	}
	if len(m.OpenPositions) != 1 || m.OpenPositions[0].StrategyID != "b" {
		t.Fatalf("opens: %+v", m.OpenPositions)
	}
}

func TestComputePoolCarriesIdleBooksWithoutDaySnapshot(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	day := time.Date(2026, 11, 2, 12, 0, 0, 0, loc)

	// Reproduces 2026-11-02 undercount: only some books wrote equity that day;
	// idle books must still enter the pool via prior JSONL / latest_equity.
	eq := []paper.EquityRecord{
		{
			StrategyID: "ma_crossover",
			Snapshot:   paper.Snapshot{Equity: "500", Balance: "500", InitialEquity: "500"},
			RecordedAt: time.Date(2026, 11, 1, 3, 0, 0, 0, loc),
		},
		{
			StrategyID: "rsi_reversion",
			Snapshot:   paper.Snapshot{Equity: "473.81140414", Balance: "473.81140414", InitialEquity: "500"},
			RecordedAt: time.Date(2026, 11, 1, 10, 4, 0, 0, loc),
		},
		{
			StrategyID: "mean_reversion",
			Snapshot:   paper.Snapshot{Equity: "479.44631018", Balance: "479.44631018", InitialEquity: "500"},
			RecordedAt: time.Date(2026, 11, 1, 23, 0, 0, 0, loc),
		},
		{
			StrategyID: "donchian_breakout",
			Snapshot:   paper.Snapshot{Equity: "414.74377753", Balance: "414.74377753"},
			RecordedAt: time.Date(2026, 11, 2, 23, 58, 0, 0, loc),
		},
		{
			StrategyID: "mean_reversion",
			Snapshot:   paper.Snapshot{Equity: "458.48149186", Balance: "458.48149186"},
			RecordedAt: time.Date(2026, 11, 2, 6, 21, 0, 0, loc),
		},
		// Post-window row must NOT replace 11-02 EOD for mean_reversion when re-running later.
		{
			StrategyID: "mean_reversion",
			Snapshot:   paper.Snapshot{Equity: "435.87557493", Balance: "435.87557493"},
			RecordedAt: time.Date(2026, 11, 3, 0, 11, 0, 0, loc),
		},
	}
	books := []paper.BookLatest{
		{StrategyID: "poly_news", Snapshot: paper.Snapshot{
			Equity: "500", Balance: "500", InitialEquity: "500",
			UpdatedAt: time.Date(2026, 11, 1, 3, 0, 0, 0, loc),
		}},
		{StrategyID: "ema_cross", Snapshot: paper.Snapshot{
			Equity: "500", Balance: "500", InitialEquity: "500",
			UpdatedAt: time.Date(2026, 11, 1, 3, 0, 0, 0, loc),
		}},
		// Stale-after-window latest: ignored for EOD; in-window JSONL (458.48) wins.
		{StrategyID: "mean_reversion", Snapshot: paper.Snapshot{
			Equity: "435.87557493", Balance: "435.87557493", InitialEquity: "500",
			UpdatedAt: time.Date(2026, 11, 3, 0, 11, 0, 0, loc),
		}},
	}

	m := Compute(Input{Equity: eq, LatestBooks: books, Date: day, Loc: loc})
	// 500 + 473.81140414 + 414.74377753 + 458.48149186 + 500 + 500 = 2847.03667353
	if m.EndEquity != "2847.03667353" {
		t.Fatalf("pool end_equity=%s want 2847.03667353 (idle carried)", m.EndEquity)
	}
	if m.CarriedBookCount != 4 { // ma, rsi, poly, ema
		t.Fatalf("carried_book_count=%d want 4: %+v", m.CarriedBookCount, m.ByStrategyEnd)
	}
	if len(m.ByStrategyEnd) != 6 {
		t.Fatalf("by_strategy_end=%d want 6: %+v", len(m.ByStrategyEnd), m.ByStrategyEnd)
	}
	// Start = idle priors + mean_reversion prior (not first intraday partial pool).
	// 500 + 473.81140414 + 479.44631018 + 500 + 500 = 2453.25771432
	if m.StartEquity != "2453.25771432" {
		t.Fatalf("start_equity=%s want 2453.25771432", m.StartEquity)
	}
}

func TestNetClosedPnLIncludesPriorDayFeeAndPartialReductions(t *testing.T) {
	day := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	fills := []paper.Fill{
		{Time: day.Add(-time.Minute), Action: "open", Qty: "3", Fee: "0.6", Symbol: "BTCUSDT", StrategyID: "a"},
		{Time: day, Action: "reduce", Qty: "1", Realized: "0.1", Symbol: "BTCUSDT", StrategyID: "a"},
		{Time: day.Add(time.Minute), Action: "close", Qty: "2", Realized: "1", Symbol: "BTCUSDT", StrategyID: "a"},
		{Time: day.Add(time.Hour), Action: "open", Qty: "1", Fee: "0.3", Symbol: "BTCUSDT", StrategyID: "b"},
	}
	m := Compute(Input{Fills: fills, Date: day, Loc: time.UTC})
	if m.NetClosedPnL != "0.50000000" || m.TradingBalanceDelta != "0.80000000" || m.RealizedPnL != "1.10000000" || m.WinCount != 1 || m.LossCount != 1 || m.ByStrategy[0].NetClosedPnL != m.NetClosedPnL {
		t.Fatalf("%+v", m)
	}
}
