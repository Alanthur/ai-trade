package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"ai-trade/internal/broker"
	"ai-trade/internal/config"
	"ai-trade/internal/exchange"
	"ai-trade/internal/market"
	"ai-trade/internal/paper"
	"ai-trade/internal/strategy"

	"github.com/shopspring/decimal"
)

// The five single-book runtimes reuse the normal gates and execution path.
// No runtime has a live broker, a notifier, or access to another arm's wallet.
type trialSet struct {
	mu         sync.Mutex // same ordering of marks and closes across all arms
	arms       []*superTrial
	reviews    string
	lastReport time.Time
}

type superTrial struct {
	name, dir string
	log       *slog.Logger
	app       *App
	book      *book
	series    trialSignals
	budget    float64
	stops     map[exchange.Symbol]trialStop // nil on fixed-TP arms
}

type trialStop struct {
	Opened      time.Time
	Peak, Floor decimal.Decimal
	ATR         float64
}

func (a *App) initTrials(root string) error {
	cfg, o := a.cfg.SuperTrendTrials, a.opts
	if !cfg.Enabled || a.execMode != broker.ModePaper || !a.cfg.Daemon.AutoTradeEnabled() ||
		o.SmokeAutoTrade || o.SmokeSchedule || o.SmokeSignals || o.SmokeChart {
		return nil
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	var base *book
	for _, b := range a.books {
		if b.id == "supertrend" {
			base = b
			break
		}
	}
	if base == nil {
		return nil
	}
	if base.stopLossBPS <= 0 {
		return fmt.Errorf("supertrend trials require a positive net stop_loss_bps")
	}
	// Sibling of the main root: main review, restore and archive never see these fills.
	dir := filepath.Join(filepath.Dir(root), "experiments", "supertrend")
	if filepath.Clean(root) != filepath.Join(filepath.Dir(root), "paper") {
		dir = filepath.Clean(root) + "-experiments"
	}
	set := &trialSet{reviews: resolvePath(a.cfg.Daemon.ReviewsDir)}
	for _, name := range []string{"A", "B", "C", "D", "E"} {
		t := &superTrial{name: name, dir: paper.StrategyBookDir(filepath.Join(dir, name), base.id),
			log: a.log.With("paper_trial", name), series: make(trialSignals)}
		if name == "C" || name == "E" {
			t.budget = cfg.RiskUSDT
		}
		if name == "D" || name == "E" {
			t.stops = make(map[exchange.Symbol]trialStop)
		}
		if err := t.init(a, base); err != nil {
			return fmt.Errorf("supertrend trial %s: %w", name, err)
		}
		set.arms = append(set.arms, t)
	}
	a.trials = set
	a.log.Info("paper trials ready", "arms", "A,B,C,D,E", "root", dir, "risk_usdt", cfg.RiskUSDT, "trail_atr", cfg.TrailATR)
	set.checkpoint(a.nowLocal(), true)
	return nil
}

func (t *superTrial) init(parent *App, base *book) error {
	cfg := parent.cfg
	cfg.Paper.AutoResetOnBlock = new(false)
	c := cfg.SuperTrendTrials
	for sym, params := range map[exchange.Symbol]config.TrialSymbol{"BTCUSDT": c.BTC, "ETHUSDT": c.ETH} {
		if !base.acceptsSymbol(sym) {
			continue
		}
		sc := base.cfg
		var rule config.FlipConfirmation
		switch t.name {
		case "B":
			rule = c.Confirmation
		case "E":
			rule = params.FlipConfirmation
			sc.SuperTrendPeriod, sc.SuperTrendMult = params.ATRPeriod, params.Multiplier
		}
		s, err := strategy.NewFromConfig(sc)
		if err != nil {
			return err
		}
		st, ok := s.(*strategy.SuperTrend)
		if !ok {
			return fmt.Errorf("expected supertrend, got %T", s)
		}
		t.series[sym] = &trialSeries{trend: st, rule: rule, log: t.log.With("symbol", sym)}
	}
	if len(t.series) == 0 {
		return fmt.Errorf("no eligible crypto symbols")
	}
	store, err := paper.NewJSONStore(t.dir)
	if err != nil {
		return err
	}
	b := &book{id: base.id, cfg: base.cfg, strat: t.series, store: store, invert: base.invert,
		stopLossBPS: base.stopLossBPS, stopLoss: base.stopLoss, takeProfitBPS: base.takeProfitBPS, takeProfit: base.takeProfit}
	cache := market.NewCache()
	ec := paper.EngineConfig{
		InitialEquity: decimal.NewFromFloat(cfg.Paper.InitialEquityUSDT), Fees: base.engine.Fees(),
		Marks: paper.CacheMarks{Cache: cache}, Store: store, MaxLeverage: cfg.Paper.MaxLeverage,
		StrategyID: b.id, Clock: parent.opts.Clock, Log: t.log,
		MinCloseAbsPnLUSDT: decimal.NewFromFloat(cfg.Paper.CloseAbsPnLFloor()),
		StopLossBPS:        decimal.NewFromFloat(b.stopLossBPS), StopLossAbsPnLUSDT: decimal.NewFromFloat(b.stopLoss),
		MinHold: parent.minHold, StopBypassMinHold: cfg.Risk.StopBypassMinHold,
	}
	if t.stops != nil {
		b.takeProfitBPS, b.takeProfit = 0, 0
		ec.ProfitFloor = t.floor
	} else {
		ec.TakeProfitBPS = decimal.NewFromFloat(b.takeProfitBPS)
		ec.TakeProfitAbsPnLUSDT = decimal.NewFromFloat(b.takeProfit)
	}
	b.engine = paper.NewEngine(ec)
	b.router = paper.NewRouter(b.engine)
	t.book = b
	// Only read shared market context. Keep direction, loss and daily state local.
	a := &App{trial: t, opts: Options{Clock: parent.opts.Clock}, cfg: cfg, loc: parent.loc, execMode: broker.ModePaper,
		log: t.log, cache: cache, books: []*book{b}, signals: parent.signals, regime: parent.regime, otherRegimes: parent.otherRegimes,
		minOpenMove: parent.minOpenMove, minEdgeBPS: parent.minEdgeBPS, minHold: parent.minHold,
		fundingPauseAbs: parent.fundingPauseAbs, funding: make(map[exchange.Symbol]float64),
		openScores: make(map[string]openScoreRecord)}
	a.dirScore = CompositeScoreProvider{Base: SimpleScoreProvider{Gate: cfg.Execution.DirectionGate}, Modifiers: researchScoreModifiers(a)}
	t.app = a
	if err := t.restore(); err != nil {
		return err
	}
	return a.restoreDay(filepath.Dir(t.dir))
}

func (s *trialSet) mark(ctx context.Context, m exchange.MarkPrice, px decimal.Decimal) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.arms {
		if t.series[m.Symbol] == nil {
			continue
		}
		t.book.activity.marks.Add(1)
		t.app.cache.UpdateMark(m)
		t.book.engine.UpdateMark(m.Symbol, px)
		t.app.maybeManageExits(ctx, m.Symbol)
		_, _ = t.series.OnMark(ctx, m)
	}
}

func (s *trialSet) kline(ctx context.Context, parent *App, k exchange.Kline) {
	parent.fundingMu.Lock()
	rate, ok := parent.funding[k.Symbol]
	parent.fundingMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.arms {
		if t.series[k.Symbol] == nil {
			continue
		}
		if ok {
			t.app.funding[k.Symbol] = rate
		} else {
			delete(t.app.funding, k.Symbol)
		}
		t.book.activity.bars.Add(1)
		t.app.cache.UpdateKline(k)
		sigs, err := t.series.OnKline(ctx, k)
		t.app.applySignals(ctx, t.book, sigs, err)
	}
}

func (t *superTrial) floor(pos paper.Position) (decimal.Decimal, bool) {
	state, ok := t.stops[pos.Symbol]
	return state.Floor, ok && state.Opened.Equal(pos.OpenedAt)
}

// Thresholds and trailing distance are in net bps of entry notional.
func (t *superTrial) protect(pos paper.Position, net decimal.Decimal) bool {
	if t.stops == nil {
		return false
	}
	prev, ok := t.stops[pos.Symbol]
	if !ok || !prev.Opened.Equal(pos.OpenedAt) {
		if net.LessThan(decimal.NewFromInt(40)) {
			return false
		}
		prev = trialStop{Opened: pos.OpenedAt}
	}
	next := prev
	next.Peak = decimal.Max(net, prev.Peak)
	if atr := t.series[pos.Symbol].atr; atr > 0 {
		next.ATR = atr
	}
	if next.Peak.GreaterThanOrEqual(decimal.NewFromInt(60)) {
		next.Floor = decimal.Max(next.Floor, decimal.NewFromInt(20))
	}
	if next.Peak.GreaterThanOrEqual(decimal.NewFromInt(80)) {
		if next.ATR > 0 {
			gap := decimal.NewFromFloat(next.ATR).Mul(decimal.NewFromFloat(t.app.cfg.SuperTrendTrials.TrailATR)).Mul(decimal.NewFromInt(10000)).Div(pos.EntryPrice)
			next.Floor = decimal.Max(next.Floor, next.Peak.Sub(gap))
		}
	}
	if !next.Peak.Equal(prev.Peak) || !next.Floor.Equal(prev.Floor) || next.ATR != prev.ATR {
		t.stops[pos.Symbol] = next
		t.saveStops()
	}
	return net.LessThanOrEqual(next.Floor)
}

func (t *superTrial) saveStops() {
	data, err := json.Marshal(t.stops)
	if err == nil {
		err = writeTrialFile(filepath.Join(t.dir, "stops.json"), data)
	}
	if err != nil {
		t.log.Error("save trial protection", "err", err)
	}
}

func writeTrialFile(path string, data []byte) error {
	temp := path + ".tmp"
	if err := os.WriteFile(temp, data, 0644); err != nil {
		return err
	}
	return os.Rename(temp, path)
}

func (t *superTrial) restore() error {
	snap, _, ok, err := paper.LoadBookSnapshotForRestore(t.dir)
	if err != nil {
		return err
	}
	fills, err := paper.LoadFills(paper.DefaultFillsPath(t.dir))
	if err != nil {
		return err
	}
	// A crash between an order and the latest snapshot must not replay an old wallet.
	if len(fills) > 0 && (!ok || snap.Balance != fills[len(fills)-1].Balance) {
		last, found, err := paper.LoadLastValidEquityRecord(t.dir)
		if err != nil {
			return err
		}
		if !found || last.Balance != fills[len(fills)-1].Balance {
			return fmt.Errorf("fill and equity disagree in %s", t.dir)
		}
		snap, ok = last.Snapshot, true
	}
	if ok {
		if err := t.book.engine.RestoreFromSnapshot(snap); err != nil {
			return err
		}
		for _, p := range snap.Positions {
			if t.series[exchange.Symbol(p.Symbol)] == nil {
				return fmt.Errorf("unmanaged trial position %s", p.Symbol)
			}
		}
	}
	if t.stops != nil {
		data, err := os.ReadFile(filepath.Join(t.dir, "stops.json"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err == nil {
			if err := json.Unmarshal(data, &t.stops); err != nil {
				return err
			}
			if t.stops == nil {
				return fmt.Errorf("invalid stop state")
			}
		}
	}
	return nil
}

func (t *superTrial) filled(ack exchange.OrderAck, reason string) {
	t.log.Info("trial fill", "action", ack.Message, "symbol", ack.Symbol, "side", ack.Side,
		"avg", ack.AvgPrice, "qty", ack.FilledQty, "realized_pnl", ack.RealizedPnL, "fee", ack.Fee, "reason", reason)
	if ack.Message == "close" && t.stops != nil {
		delete(t.stops, ack.Symbol)
		t.saveStops()
	}
	t.snapshot()
}

func (t *superTrial) snapshot() {
	if err := t.book.store.WriteLatestEquity(t.book.engine.Account().Snapshot()); err != nil {
		t.log.Error("trial snapshot", "err", err)
	}
}
