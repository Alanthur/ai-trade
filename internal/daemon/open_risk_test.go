package daemon

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ai-trade/internal/broker"
	"ai-trade/internal/config"
	"ai-trade/internal/exchange"
	"ai-trade/internal/market"
	"ai-trade/internal/paper"
	"ai-trade/internal/strategy"

	"github.com/shopspring/decimal"
)

func TestDefaultPaperDeployment(t *testing.T) {
	cfg, err := config.Load("../../configs/default.yaml")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	cfg.Daemon.PaperDir = dir
	off := false
	cfg.Telegram.Enabled, cfg.Signals.Enabled, cfg.GEX.Enabled = &off, &off, &off
	cfg.Charts.PersistDir = filepath.Join(dir, "bars")
	a, err := New(Options{Config: cfg, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	if a.execMode != broker.ModePaper || len(a.liveVenues) > 0 || len(a.books) != 15 || !cfg.Signals.Steering.PolyObserveOnly ||
		cfg.Risk.MaxBookDrawdownPct != 20 || cfg.Risk.MaxSymbolNotionalUSDT != 3000 || cfg.Risk.MaxMarkAgeSec != 30 || !cfg.Risk.StopBypassMinHold {
		t.Fatal("deployment must resolve to guarded paper mode")
	}
	if a.regimeFor("ETHUSDT") == a.regimeFor("BTCUSDT") {
		t.Fatal("shared crypto regime")
	}
	for _, b := range a.books {
		switch b.id {
		case "tick_momentum":
			if !b.invert || b.stopLossBPS != 40 || b.takeProfitBPS != 80 {
				t.Fatal("wrong tick exits")
			}
		case "range_breakout":
			if !observeOnly(b, "BTCUSDT") || observeOnly(b, "ETHUSDT") || !b.cfg.ConfirmBreakout {
				t.Fatal("wrong shadow config")
			}
		}
	}
}

func TestRiskChecksAndPaperRoundTrip(t *testing.T) {
	cfg := config.Default()
	cfg.Risk.MaxMarkAgeSec, cfg.Risk.MaxBookDrawdownPct, cfg.Risk.MaxSymbolNotionalUSDT = 30, 20, 150
	a := &App{cfg: cfg, cache: market.NewCache(), log: slog.Default(), loc: time.Local, openScores: map[string]openScoreRecord{}}
	sym := exchange.Symbol("BTCUSDT")
	for _, id := range []string{"supertrend", "range_breakout"} {
		e := paper.NewEngine(paper.EngineConfig{StrategyID: id, InitialEquity: decimal.NewFromInt(500)})
		e.UpdateMark(sym, decimal.NewFromInt(100))
		b := &book{id: id, engine: e, router: paper.NewRouter(e), cfg: config.StrategyConfig{Name: id}}
		a.books = append(a.books, b)
	}
	b := a.books[0]
	sig := strategy.Signal{Symbol: sym, Side: exchange.SideBuy, Qty: "1", Leverage: 10, MoveKnown: true, MoveFrac: .01}
	if a.directionAligned(b, exchange.SideBuy, strategy.MarketTrendDown) || !a.directionAligned(b, exchange.SideSell, strategy.MarketTrendDown) {
		t.Fatal("wrong direction")
	}
	b.invert = true
	if !a.directionAligned(b, exchange.SideBuy, strategy.MarketTrendDown) {
		t.Fatal("inverted book must retain pullbacks")
	}
	b.invert = false
	m := exchange.MarkPrice{Symbol: sym, Price: "100", EventTime: time.Now().Add(-time.Minute)}
	a.cache.UpdateMark(m)
	if a.openRiskBlock(b, sig) != "stale_or_missing_mark" {
		t.Fatal("stale mark")
	}
	m.EventTime = time.Now()
	a.cache.UpdateMark(m)
	if why := a.openRiskBlock(b, sig); why != "" {
		t.Fatal(why)
	}
	if err := a.executeSignal(context.Background(), b, sig); err != nil {
		t.Fatal(err)
	}
	if !b.dayPnL().IsNegative() {
		t.Fatal("entry fee missing")
	}
	if !strings.HasPrefix(a.openRiskBlock(a.books[1], sig), "symbol_notional") {
		t.Fatal("same-side cap")
	}
	b.engine.UpdateMark(sym, decimal.NewFromInt(1))
	cfg.Risk.MaxBookDrawdownPct = 10
	a.cfg = cfg
	if !strings.HasPrefix(a.openRiskBlock(b, sig), "book_drawdown") {
		t.Fatal("book DD not enforced")
	}
	sig.ReduceOnly = true
	sig.Side = exchange.SideSell
	if a.openRiskBlock(b, sig) != "" {
		t.Fatal("risk blocked close")
	}
	if err := a.executeSignal(context.Background(), b, sig); err != nil {
		t.Fatal(err)
	}
	if !a.dailyLossPaused(b) {
		t.Fatal("loss limit")
	}
	if _, ok := b.engine.Account().Position(sym); ok {
		t.Fatal("not flat")
	}
	if !b.dayPnL().Equal(b.engine.Account().Equity().Sub(decimal.NewFromInt(500)).Round(8)) {
		t.Fatal("double counted fee")
	}
}

func TestRestoreRiskIncludesSameDayArchive(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	s := "supertrend"
	for i, path := range []string{filepath.Join(root, paper.ArchiveName, now.Format("20060102_150405"), s), filepath.Join(root, s)} {
		store, err := paper.NewJSONStore(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range []paper.Fill{
			{Action: "open", Time: now, Fee: "1", Symbol: "BTCUSDT"},
			{Action: "close", Time: now, Realized: []string{"-29", "10"}[i], Symbol: "BTCUSDT"},
		} {
			if err := store.AppendFill(f); err != nil {
				t.Fatal(err)
			}
		}
	}
	limit := 30.0
	b := &book{id: s, cfg: config.StrategyConfig{MaxDailyLossUSDT: &limit}}
	a := &App{books: []*book{b}, loc: time.Local, log: slog.Default()}
	if err := a.restoreDay(root); err != nil {
		t.Fatal(err)
	}
	if !a.dailyLossPaused(b) || b.dayPnL().String() != "-21" {
		t.Fatalf("day=%s paused=%v", b.dayPnL(), b.dayPaused)
	}
}
