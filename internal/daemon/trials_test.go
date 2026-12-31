package daemon

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ai-trade/internal/broker"
	"ai-trade/internal/config"
	"ai-trade/internal/exchange"
	"ai-trade/internal/paper"
	"ai-trade/internal/strategy"

	"github.com/shopspring/decimal"
)

func TestTrialConfirmation(t *testing.T) {
	const sym = "BTCUSDT"
	now := time.Now()
	for _, tc := range []struct {
		name          string
		side          exchange.Side
		dir           int
		volume, close float64
		want          bool
	}{
		{"long", exchange.SideBuy, 1, 8, 101, true}, {"short", exchange.SideSell, -1, 10, 99, true},
		{"low volume", exchange.SideBuy, 1, 7, 101, false}, {"touch", exchange.SideSell, -1, 9, 100, false},
		{"reversal", exchange.SideBuy, -1, 10, 102, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := &trialSeries{log: slog.New(slog.DiscardHandler), rule: config.FlipConfirmation{Bars: 2, VolumeRatio: .8},
				pending: &pendingFlip{at: now, level: 100, volume: 10, signal: strategy.Signal{Symbol: sym, Side: tc.side}}}
			if x.confirm(now.Add(time.Minute), tc.dir, 100, tc.close, tc.volume) != nil {
				t.Fatal("early entry")
			}
			dir := tc.dir
			if tc.name == "reversal" {
				dir = 1
			}
			got := x.confirm(now.Add(2*time.Minute), dir, 100, tc.close, tc.volume)
			if (len(got) > 0) != tc.want || x.pending != nil {
				t.Fatalf("got %v", got)
			}
			if tc.want && (got[0].MoveFrac < .009 || got[0].MoveFrac > .011) {
				t.Fatal("stale move")
			}
		})
	}
}

func newTrialParent(t *testing.T, dir string, now time.Time) *App {
	t.Helper()
	cfg, err := config.Load("../../configs/default.yaml")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Daemon.ReviewsDir = filepath.Join(dir, "reviews")
	cfg.Research.MetaLabel.RequireRegimeAlign = new(false) // no market regime fixture
	var sc config.StrategyConfig
	for _, c := range cfg.Strategies {
		if c.Name == "supertrend" {
			sc = c
		}
	}
	sc.DisableRegimeGate = true
	b := &book{id: "supertrend", cfg: sc, engine: paper.NewEngine(paper.EngineConfig{}), stopLossBPS: 40, takeProfitBPS: 80}
	return &App{opts: Options{Clock: &fixedClock{t: now}}, cfg: cfg, execMode: broker.ModePaper, books: []*book{b}, loc: time.Local,
		log: slog.New(slog.DiscardHandler), minHold: cfg.Paper.MinHoldDuration()}
}

func TestTrialModeAndValidation(t *testing.T) {
	dir := t.TempDir()
	a := newTrialParent(t, dir, time.Now())
	a.execMode = broker.ModeLive
	if err := a.initTrials(dir); err != nil || a.trials != nil {
		t.Fatal("live trials")
	}
	a.execMode = broker.ModePaper
	a.opts.SmokeAutoTrade = true
	if err := a.initTrials(dir); err != nil || a.trials != nil {
		t.Fatal("smoke trials")
	}
	a.opts.SmokeAutoTrade = false
	a.cfg.SuperTrendTrials.BTC.Bars = 4
	if err := a.initTrials(dir); err == nil {
		t.Fatal("allowed more than three bars")
	}
	a.cfg.SuperTrendTrials.Enabled = false
	if err := a.initTrials(dir); err != nil || a.trials != nil {
		t.Fatal("disabled trials")
	}
}

func TestTrialClosedBarsAndIsolation(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	a := newTrialParent(t, dir, now)
	if err := a.initTrials(filepath.Join(dir, "paper")); err != nil {
		t.Fatal(err)
	}
	set := a.trials
	if len(set.arms) != 5 || len(a.books) != 1 {
		t.Fatal("unexpected books")
	}
	ctx := context.Background()
	const sym = "BTCUSDT"
	for _, arm := range set.arms {
		if _, ok := arm.book.router.(*paper.Router); !ok || arm.app.tg != nil || arm.app.scores != nil || arm.app.cfg.Paper.AutoResetEnabled() {
			t.Fatal("shared execution")
		}
	}
	if set.arms[4].series[sym].rule.Bars != 2 || set.arms[4].series["ETHUSDT"].rule.Bars != 1 {
		t.Fatal("symbol parameters")
	}
	push := func(i int, price string, closed bool) {
		m := exchange.MarkPrice{Symbol: sym, Price: price, EventTime: now}
		set.mark(ctx, m, decimal.RequireFromString(price))
		set.kline(ctx, a, exchange.Kline{Symbol: sym, Interval: exchange.Interval1m, Closed: closed, CloseTime: now.Add(time.Duration(i-22) * time.Minute),
			High: price, Low: price, Close: price, Volume: "10"})
	}
	for i := 0; i < 20; i++ {
		push(i, "100", true)
	}
	// Large enough to clear the fixed-risk 5 USDT floor even after ATR decay.
	push(20, "103", true)
	for i, arm := range set.arms {
		_, held := arm.book.engine.Account().Position(sym)
		if held != (i == 0 || i == 2 || i == 3) {
			t.Fatalf("arm %s initial held=%v outcomes=%v", arm.name, held, arm.book.activity.outcomes)
		}
	}
	b := set.arms[1]
	push(21, "103.1", true)
	push(21, "103.1", true)
	push(22, "103.2", false)
	if b.app.orderCount.Load() != 0 || b.series[sym].pending == nil {
		t.Fatal("duplicate or partial counted")
	}
	push(22, "103.2", true)
	for _, arm := range set.arms {
		if arm.app.orderCount.Load() != 1 {
			t.Fatalf("%s orders %d outcomes %v", arm.name, arm.app.orderCount.Load(), arm.book.activity.outcomes)
		}
	}
	if a.orderCount.Load() != 0 || len(a.books[0].engine.Account().Snapshot().Positions) != 0 {
		t.Fatal("main ledger mutated")
	}
	b.series[sym].pending = &pendingFlip{at: now, level: 100, volume: 10, signal: strategy.Signal{Side: exchange.SideBuy}}
	push(24, "103.2", true)
	if b.series[sym].pending != nil {
		t.Fatal("missing bar ignored")
	}
}

func TestTrialTrailRestored(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	initArm := func() *superTrial {
		a := newTrialParent(t, dir, now)
		if err := a.initTrials(filepath.Join(dir, "paper")); err != nil {
			t.Fatal(err)
		}
		return a.trials.arms[3]
	}
	d := initArm()
	ctx := context.Background()
	const sym = "ETHUSDT"
	mark := func(px string) {
		m := exchange.MarkPrice{Symbol: sym, Price: px, EventTime: now}
		d.app.cache.UpdateMark(m)
		d.book.engine.UpdateMark(sym, decimal.RequireFromString(px))
		d.app.maybeManageExits(ctx, sym)
	}
	mark("100")
	if err := d.app.executeSignal(ctx, d.book, strategy.Signal{Symbol: sym, Side: exchange.SideSell, Qty: "1", Leverage: 10}); err != nil {
		t.Fatal(err)
	}
	pos, ok := d.book.engine.Account().Position(sym)
	if !ok {
		t.Fatal("no short")
	}
	d.series[sym].atr = .10
	mark("99.40")
	if f, ok := d.floor(pos); !ok || !f.IsZero() {
		t.Fatal("breakeven")
	}
	mark("99.20")
	if f, _ := d.floor(pos); !f.Equal(decimal.NewFromInt(20)) {
		t.Fatal("lock")
	}
	mark("98.95")
	floor, ok := d.floor(pos)
	if !ok || floor.LessThan(decimal.NewFromInt(70)) {
		t.Fatalf("trail %s", floor)
	}
	d.series[sym].atr = 1
	mark("99.00")
	if f, _ := d.floor(pos); !f.Equal(floor) {
		t.Fatal("stop loosened")
	}
	d = initArm()
	if f, ok := d.floor(pos); !ok || !f.Equal(floor) {
		t.Fatal("lost floor on restart")
	}
	mark("99.30")
	if _, ok := d.book.engine.Account().Position(sym); ok {
		t.Fatal("min hold or close floor prevented protective exit")
	}
	rows, err := paper.LoadFills(paper.DefaultFillsPath(d.dir))
	if err != nil || len(rows) != 2 || rows[1].Action != "close" {
		t.Fatalf("fills %v %v", rows, err)
	}
	d = initArm()
	if _, ok := d.floor(pos); ok {
		t.Fatal("old protection carried forward")
	}
	set := &trialSet{arms: []*superTrial{d}, reviews: filepath.Join(dir, "reviews")}
	set.daily(now)
	data, err := os.ReadFile(filepath.Join(dir, "reviews", "experiment-"+now.Format("2006-01-02")+".md"))
	if err != nil || !strings.Contains(string(data), "| D | 1 |") || strings.Contains(string(data), "当前账户") {
		t.Fatal("daily report", err)
	}
}

func TestTrialMetricsOvernight(t *testing.T) {
	start := time.Now()
	fills := []paper.Fill{
		{Time: start.Add(-time.Hour), Symbol: "BTCUSDT", Action: "open", Fee: "1", Slippage: "1"},
		{Time: start, Symbol: "BTCUSDT", Action: "close", Realized: "3", Fee: "1", Slippage: "2"},
		{Time: start, Symbol: "ETHUSDT", Action: "open", Fee: "1", Slippage: "1"},
		{Time: start, Symbol: "ETHUSDT", Action: "close", Realized: "0.5", Fee: "1", Slippage: "1"},
		{Time: start, Symbol: "BTCUSDT", Action: "open", Fee: "1", Slippage: "1"},
		{Time: start.Add(24 * time.Hour), Symbol: "BTCUSDT", Action: "close", Realized: "9", Fee: "1", Slippage: "1"},
	}
	day, total, by, err := trialMetrics(fills, start, start.Add(24*time.Hour))
	if err != nil || day.count != 2 || day.wins != 1 || day.net.String() != "1.5" || day.fees.String() != "4" ||
		total.slip.String() != "5" || total.drawdown.String() != "0.5" || by["ETHUSDT"].losses != 1 {
		t.Fatalf("%+v %v", day, err)
	}
}
