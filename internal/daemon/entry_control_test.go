package daemon

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ai-trade/internal/config"
	"ai-trade/internal/exchange"
	"ai-trade/internal/market"
	"ai-trade/internal/paper"
	"ai-trade/internal/strategy"
	"github.com/shopspring/decimal"
)

func TestEntryControlDefaults(t *testing.T) {
	cfg, err := config.Load("../../configs/default.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Risk.MaxConsecutiveLosses != 3 || cfg.Risk.LossPauseHours != 24 || cfg.Research.MetaLabel.MinEdgeOverCostBPS != 12 {
		t.Fatal("entry limits missing")
	}
	off := false
	cfg.Research.MetaLabel.RequireRegimeAlign = &off
	a := &App{cfg: cfg}
	sig := strategy.Signal{Symbol: "BTCUSDT", Side: exchange.SideBuy, MoveKnown: true, MoveFrac: 0.0025}
	checked := 0
	for _, c := range cfg.Strategies {
		b := &book{id: c.Name, cfg: c}
		switch c.Name {
		case "tick_momentum":
			if !observeOnly(b, "BTCUSDT") || !observeOnly(b, "ETHUSDT") {
				t.Fatal("tick should be observation only")
			}
			checked++
		case "supertrend", "range_breakout":
			blocked, _ := a.metaLabelBlocks(b, sig, 0, false)
			if blocked != (c.Name != "supertrend") {
				t.Fatalf("25 bps, %s blocked=%v", b.id, blocked)
			}
			checked++
		}
	}
	if checked != 3 {
		t.Fatal("missing books")
	}
	for _, bad := range []string{"risk: {max_consecutive_losses: 3}", "risk: {max_consecutive_losses: -1, loss_pause_hours: 1}", "strategies: [{name: supertrend, min_edge_over_cost_bps: -2}]"} {
		file := filepath.Join(t.TempDir(), "bad.yaml")
		if err := os.WriteFile(file, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := config.Load(file); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}

func TestLossWindowResetAndPartial(t *testing.T) {
	cfg := config.RiskConfig{MaxConsecutiveLosses: 3, LossPauseHours: 24}
	var w lossWindow
	at := time.Now()
	add := func(h int, action string, pnl int64) bool {
		return w.record(cfg, "BTCUSDT", action, decimal.NewFromInt(pnl), at.Add(time.Hour*time.Duration(h)))
	}
	if add(0, "close", -1) || add(1, "close", -1) || add(2, "reduce", -5) || add(2, "close", 6) || len(w.losses) != 0 {
		t.Fatal("profitable round trip must reset losses")
	}
	if add(3, "close", -1) || add(26, "close", -1) || add(27, "close", -1) {
		t.Fatal("counted expired loss")
	}
	if add(28, "reduce", -2) || !add(28, "close", 1) {
		t.Fatal("reductions should count once per completed trade")
	}
	if add(29, "close", 5) || !w.until.Equal(at.Add(52*time.Hour)) {
		t.Fatal("existing exit cleared active pause")
	}
}

func TestStreakRestoreAcrossResetAndMidnight(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 26, 1, 0, 0, 0, time.Local)
	id := "supertrend"
	for i := 0; i < 3; i++ {
		dir := root
		if i < 2 {
			dir = filepath.Join(root, paper.ArchiveName, "20261225_223000")
		}
		s, err := paper.NewJSONStore(filepath.Join(dir, id))
		if err != nil {
			t.Fatal(err)
		}
		closeAt := now.Add(time.Duration(i-4) * time.Hour)
		sym := exchange.Symbol("BTCUSDT")
		if i == 1 {
			sym = "ETHUSDT"
		}
		for _, f := range []paper.Fill{
			{Action: "open", Symbol: sym, Time: closeAt.Add(-time.Minute), Fee: "0.5"},
			{Action: "close", Symbol: sym, Time: closeAt, Realized: "0.1"},
		} {
			if err := s.AppendFill(f); err != nil {
				t.Fatal(err)
			}
		}
	}
	cfg := config.Default()
	cfg.Risk = config.RiskConfig{MaxConsecutiveLosses: 3, LossPauseHours: 24}
	clock := &fixedClock{t: now}
	b := &book{id: id, engine: paper.NewEngine(paper.EngineConfig{InitialEquity: decimal.NewFromInt(500)})}
	a := &App{cfg: cfg, loc: time.Local, opts: Options{Clock: clock}, books: []*book{b}, log: slog.Default()}
	if err := a.restoreDay(root); err != nil {
		t.Fatal(err)
	}
	sig := strategy.Signal{Symbol: "ETHUSDT", Side: exchange.SideBuy}
	if !strings.HasPrefix(a.openRiskBlock(b, sig), "loss_streak_until=") || !b.dayPnL().IsZero() {
		t.Fatal("archived net losses not recovered or counted against wrong day")
	}
	if a.openRiskBlock(b, strategy.Signal{ReduceOnly: true}) != "" {
		t.Fatal("blocked exit")
	}
	other := &book{id: "other", engine: b.engine}
	if a.openRiskBlock(other, sig) != "" {
		t.Fatal("blocked independent strategy")
	}
	clock.t = now.Add(22 * time.Hour)
	if why := a.openRiskBlock(b, sig); why != "" {
		t.Fatal("paused after expiry", why)
	}
}

func TestFlipTripsStreakBeforeReopening(t *testing.T) {
	cfg := config.Default()
	cfg.Risk = config.RiskConfig{MaxConsecutiveLosses: 1, LossPauseHours: 24}
	a := &App{cfg: cfg, cache: market.NewCache(), log: slog.Default(), loc: time.Local, openScores: map[string]openScoreRecord{}}
	e := paper.NewEngine(paper.EngineConfig{StrategyID: "supertrend", InitialEquity: decimal.NewFromInt(500)})
	b := &book{id: "supertrend", engine: e, router: paper.NewRouter(e)}
	a.books = []*book{b}
	sig := strategy.Signal{Symbol: "BTCUSDT", Side: exchange.SideBuy, Qty: "1", Leverage: 10}
	e.UpdateMark(sig.Symbol, decimal.NewFromInt(100))
	if err := a.executeSignal(context.Background(), b, sig); err != nil {
		t.Fatal(err)
	}
	sig.Side = exchange.SideSell
	e.UpdateMark(sig.Symbol, decimal.NewFromInt(99))
	if err := a.executeSignal(context.Background(), b, sig); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.Account().Position(sig.Symbol); ok || a.orderCount.Load() != 2 || b.activity.outcomes["loss_streak_until"] != 1 {
		t.Fatal("opened flip immediately after triggering pause")
	}
}

func TestObserveOnlySignalAndActivity(t *testing.T) {
	var buf bytes.Buffer
	now := time.Now()
	clock := &fixedClock{t: now}
	b := &book{id: "tick_momentum", invert: true, cfg: config.StrategyConfig{ObserveOnlySymbols: []string{"BTCUSDT"}}}
	a := &App{cfg: config.Default(), cache: market.NewCache(), log: slog.New(slog.NewTextHandler(&buf, nil)), opts: Options{Clock: clock}, books: []*book{b, {id: "quiet"}}}
	sig := strategy.Signal{Symbol: "BTCUSDT", Side: exchange.SideBuy}
	a.cache.UpdateMark(exchange.MarkPrice{Symbol: sig.Symbol, Price: "100", EventTime: now})
	a.applySignals(context.Background(), b, []strategy.Signal{sig}, nil)
	if a.orderCount.Load() != 0 || len(a.observations.pending) != 1 || a.observations.pending[0].side != exchange.SideSell {
		t.Fatal("shadow signal lost or placed")
	}
	clock.t = now.Add(5 * time.Minute)
	a.cache.UpdateMark(exchange.MarkPrice{Symbol: sig.Symbol, Price: "101", EventTime: clock.t})
	a.evaluateSignals(clock.t)
	b.activity.ticks.Add(13)
	b.activity.note(strategy.Signal{ReduceOnly: true}, "ignored")
	a.logActivity(time.Minute)
	for _, part := range []string{"opposite_estimated_net_bps=84", "estimated_net_bps=-116", "ticks=13", "entry_signals=1 opened=0", "observe_only:1", "strategy=quiet", "entry_signals=0"} {
		if !strings.Contains(buf.String(), part) {
			t.Fatalf("missing %q: %s", part, buf.String())
		}
	}
	if b.activity.ticks.Load() != 0 || b.activity.outcomes != nil {
		t.Fatal("stats not reset")
	}
	a.opts.SmokeAutoTrade = true
	a.applySignals(context.Background(), b, []strategy.Signal{sig}, nil)
	if b.activity.outcomes["observe_only"] != 1 || a.orderCount.Load() != 0 || len(a.observations.pending) != 2 {
		t.Fatal("smoke must honor observation-only symbols")
	}
}
