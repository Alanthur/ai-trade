package daemon

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ai-trade/internal/config"
	"ai-trade/internal/exchange"
	"ai-trade/internal/exchange/binance"
	"ai-trade/internal/market"
	"ai-trade/internal/paper"
	"ai-trade/internal/review"
	"ai-trade/internal/risk"
	"ai-trade/internal/strategy"
	"ai-trade/internal/summary"

	"github.com/shopspring/decimal"
)

// Options configure the long-running daemon.
type Options struct {
	Config     config.Root
	ConfigPath string
	Log        *slog.Logger
	Clock      Clock

	// Duration optionally stops the daemon after a wall duration (smoke).
	Duration time.Duration
	// ReviewNow runs yesterday's review once at startup then continues (or exits if Smoke).
	ReviewNow bool
	// SmokeSchedule fires the scheduler path once without waiting until ReviewAt.
	SmokeSchedule bool
	// SmokeAutoTrade waits for a live mark then forces one MA crossover paper order path and exits.
	SmokeAutoTrade bool
	// StrategyNotes / CompareNotes optional review placeholders.
	StrategyNotes string
	CompareNotes  string
}

// App is the single in-process runtime: market feed + strategy + paper + review scheduler.
type App struct {
	opts   Options
	log    *slog.Logger
	cfg    config.Root
	feed   *binance.Feed
	cache  *market.Cache
	quotes *market.FileStore
	engine *paper.Engine
	router *paper.Router
	store  *paper.JSONStore
	strat  strategy.Strategy
	loc    *time.Location

	markCount  atomic.Int64
	klineCount atomic.Int64
	orderCount atomic.Int64
}

// New builds a daemon App (does not start I/O).
func New(opts Options) (*App, error) {
	cfg := opts.Config
	log := opts.Log
	if log == nil {
		log = slog.Default()
	}

	loc, err := summary.ResolveLocation(cfg.Timezone.DayCut)
	if err != nil {
		return nil, err
	}

	paperDir := resolvePath(cfg.Daemon.PaperDir)
	store, err := paper.NewJSONStore(paperDir)
	if err != nil {
		return nil, fmt.Errorf("paper store: %w", err)
	}

	guard := risk.NewGuard(risk.Config{
		MaxDrawdownPct:  decimal.NewFromFloat(cfg.Risk.MaxDrawdownPct),
		MaxLeverage:     cfg.Paper.MaxLeverage,
		WarnDrawdownPct: decimal.NewFromFloat(cfg.Risk.WarnDrawdownPct),
	})

	cache := market.NewCache()
	engine := paper.NewEngine(paper.EngineConfig{
		InitialEquity: decimal.NewFromFloat(cfg.Paper.InitialEquityUSDT),
		Fees: paper.FeeConfig{
			TakerRate:   decimal.NewFromFloat(cfg.Paper.TakerFeeRate),
			SlippageBPS: decimal.NewFromFloat(cfg.Paper.SlippageBPS),
		},
		Marks:       paper.CacheMarks{Cache: cache},
		Risk:        guard,
		Store:       store,
		MaxLeverage: cfg.Paper.MaxLeverage,
	})

	strat, err := strategy.NewFromConfig(cfg.Strategy)
	if err != nil {
		return nil, err
	}

	feed := binance.NewFeed(binance.Config{Market: cfg.Market.ID, Logger: log})

	return &App{
		opts:   opts,
		log:    log,
		cfg:    cfg,
		feed:   feed,
		cache:  cache,
		quotes: market.NewFileStore(resolvePath(cfg.Daemon.QuotesPath)),
		engine: engine,
		router: paper.NewRouter(engine),
		store:  store,
		strat:  strat,
		loc:    loc,
	}, nil
}

// Run starts market subscriptions, strategy routing, and the review scheduler until ctx ends.
func (a *App) Run(ctx context.Context) error {
	defer a.feed.Close()

	if a.opts.Duration > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, a.opts.Duration)
		defer cancel()
	}

	symbols := binance.ParseSymbols(a.cfg.Symbols)
	if len(symbols) == 0 {
		return fmt.Errorf("daemon: no symbols configured")
	}

	fmt.Printf("ai-trade daemon %s\n", config.Version)
	fmt.Printf("market=%s symbols=%s strategy=%s auto_trade=%v review_at=%s tz=%s\n",
		a.cfg.Market.ID, strings.Join(a.cfg.Symbols, ","), a.strat.Name(),
		a.cfg.Daemon.AutoTradeEnabled(), a.cfg.Daemon.ReviewAt, a.cfg.Timezone.DayCut)
	fmt.Printf("paper_dir=%s reviews=%s quotes=%s equity=%.0f USDT\n",
		a.store.Dir(), resolvePath(a.cfg.Daemon.ReviewsDir), a.quotes.Path(), a.cfg.Paper.InitialEquityUSDT)

	marks := make(chan exchange.MarkPrice, 256)
	klines := make(chan exchange.Kline, 256)
	errCh := make(chan error, 4)

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		a.consumeMarks(ctx, marks)
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		a.consumeKlines(ctx, klines)
	}()

	persistEvery := time.Duration(a.cfg.Daemon.PersistQuotesEverySec) * time.Second
	if persistEvery <= 0 {
		persistEvery = 2 * time.Second
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		a.persistLoop(ctx, persistEvery)
	}()

	go func() {
		if err := a.feed.SubscribeMarkPrice(ctx, symbols, marks); err != nil && ctx.Err() == nil {
			errCh <- fmt.Errorf("markPrice: %w", err)
		}
	}()
	go func() {
		if err := a.feed.SubscribeKline(ctx, symbols, exchange.Interval1m, klines); err != nil && ctx.Err() == nil {
			errCh <- fmt.Errorf("kline: %w", err)
		}
	}()

	sched := &Scheduler{
		Loc:      a.loc,
		ReviewAt: a.cfg.Daemon.ReviewAt,
		Clock:    a.opts.Clock,
		Log:      a.log,
		OnReview: a.generateReview,
	}

	if a.opts.ReviewNow || a.opts.SmokeSchedule {
		a.log.Info("firing review immediately (smoke/review-now)")
		if err := sched.FireOnce(ctx); err != nil {
			a.log.Error("review-now failed", "err", err)
			if a.opts.SmokeSchedule && !a.opts.SmokeAutoTrade {
				return err
			}
		} else if a.opts.SmokeSchedule && !a.opts.SmokeAutoTrade {
			fmt.Println("smoke-schedule OK")
			return nil
		}
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := sched.Run(ctx); err != nil && ctx.Err() == nil {
			a.log.Warn("scheduler stopped", "err", err)
		}
	}()

	if a.opts.SmokeAutoTrade {
		if err := a.runSmokeAutoTrade(ctx, symbols[0]); err != nil {
			return err
		}
		fmt.Println("smoke OK")
		return nil
	}

	select {
	case <-ctx.Done():
		_ = a.quotes.WriteSnapshot(a.cache.Snapshot())
		_ = a.store.WriteLatestEquity(a.engine.Account().Snapshot())
		a.log.Info("daemon stopped",
			"marks", a.markCount.Load(),
			"klines", a.klineCount.Load(),
			"orders", a.orderCount.Load(),
			"reason", ctx.Err())
		wg.Wait()
		return nil
	case err := <-errCh:
		return err
	}
}

func (a *App) consumeMarks(ctx context.Context, marks <-chan exchange.MarkPrice) {
	for {
		select {
		case <-ctx.Done():
			return
		case m, ok := <-marks:
			if !ok {
				return
			}
			a.cache.UpdateMark(m)
			if d, err := decimal.NewFromString(m.Price); err == nil {
				a.engine.UpdateMark(m.Symbol, d)
			}
			n := a.markCount.Add(1)
			if n <= 4 || n%100 == 0 {
				a.log.Info("mark", "symbol", m.Symbol, "price", m.Price, "n", n)
			}
			if a.cfg.Daemon.AutoTradeEnabled() && !a.opts.SmokeAutoTrade {
				sigs, err := a.strat.OnMark(ctx, m)
				a.applySignals(ctx, sigs, err)
			}
		}
	}
}

func (a *App) consumeKlines(ctx context.Context, klines <-chan exchange.Kline) {
	for {
		select {
		case <-ctx.Done():
			return
		case k, ok := <-klines:
			if !ok {
				return
			}
			a.cache.UpdateKline(k)
			n := a.klineCount.Add(1)
			if n <= 4 || (k.Closed && n%20 == 0) {
				a.log.Info("kline", "symbol", k.Symbol, "close", k.Close, "closed", k.Closed, "n", n)
			}
			if a.cfg.Daemon.AutoTradeEnabled() && !a.opts.SmokeAutoTrade && k.Closed {
				sigs, err := a.strat.OnKline(ctx, k)
				a.applySignals(ctx, sigs, err)
			}
		}
	}
}

func (a *App) persistLoop(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := a.quotes.WriteSnapshot(a.cache.Snapshot()); err != nil {
				a.log.Warn("persist quotes", "err", err)
			}
			_ = a.store.WriteLatestEquity(a.engine.Account().Snapshot())
		}
	}
}

func (a *App) applySignals(ctx context.Context, sigs []strategy.Signal, err error) {
	if err != nil {
		a.log.Warn("strategy error", "err", err)
		return
	}
	for _, sig := range sigs {
		if err := a.executeSignal(ctx, sig); err != nil {
			a.log.Warn("signal rejected", "reason", sig.Reason, "err", err)
		}
	}
}

func (a *App) executeSignal(ctx context.Context, sig strategy.Signal) error {
	sym := sig.Symbol
	wantLong := sig.Side == exchange.SideBuy
	pos, hasPos := a.engine.Account().Position(sym)

	// Close opposite position first (paper engine does not flip in one order).
	if hasPos {
		isLong := pos.Side == paper.PosLong
		if (wantLong && isLong) || (!wantLong && !isLong) {
			a.log.Info("signal ignored (already in direction)", "symbol", sym, "side", sig.Side, "reason", sig.Reason)
			return nil
		}
		closeSide := exchange.SideSell
		if !isLong {
			closeSide = exchange.SideBuy
		}
		ack, err := a.router.Place(ctx, exchange.OrderRequest{
			Symbol:     sym,
			Side:       closeSide,
			Type:       exchange.OrderTypeMarket,
			Qty:        pos.Qty.String(),
			ReduceOnly: true,
			ClientID:   "strat-close",
		})
		if err != nil {
			return fmt.Errorf("close before flip: %w", err)
		}
		a.orderCount.Add(1)
		a.log.Info("paper close", "symbol", sym, "qty", ack.FilledQty, "avg", ack.AvgPrice, "reason", sig.Reason)
	}

	if sig.ReduceOnly {
		return nil
	}

	ack, err := a.router.Place(ctx, exchange.OrderRequest{
		Symbol:   sym,
		Side:     sig.Side,
		Type:     exchange.OrderTypeMarket,
		Qty:      sig.Qty,
		Leverage: sig.Leverage,
		ClientID: "strat-open",
	})
	if err != nil {
		return err
	}
	a.orderCount.Add(1)
	a.log.Info("paper open",
		"symbol", sym, "side", sig.Side, "qty", ack.FilledQty, "avg", ack.AvgPrice,
		"lev", sig.Leverage, "reason", sig.Reason)
	return nil
}

func (a *App) generateReview(ctx context.Context, day time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	outDir := resolvePath(a.cfg.Daemon.ReviewsDir)
	res, err := review.Generate(review.Options{
		PaperDir:               a.store.Dir(),
		OutDir:                 outDir,
		Date:                   day,
		Loc:                    a.loc,
		DayCut:                 a.cfg.Timezone.DayCut,
		StrategyParameterNotes: firstNonEmpty(a.opts.StrategyNotes, fmt.Sprintf("strategy=%s qty=%s lev=%d fast=%d slow=%d",
			a.strat.Name(), a.cfg.Strategy.Qty, a.cfg.Strategy.Leverage, a.cfg.Strategy.FastPeriod, a.cfg.Strategy.SlowPeriod)),
		RunComparisonNotes: a.opts.CompareNotes,
		Version:            config.Version,
	})
	if err != nil {
		return err
	}
	m := res.Report.Metrics
	a.log.Info("review written",
		"day", summary.FormatDate(day, a.loc),
		"fills", m.FillCount,
		"md", res.MDPath,
		"json", res.JSONPath)
	fmt.Printf("review day=%s fills=%d wrote %s\n",
		summary.FormatDate(day, a.loc), m.FillCount, res.MDPath)
	return nil
}

// runSmokeAutoTrade waits for a live mark, seeds an MA crossover, and places one paper order via the signal path.
func (a *App) runSmokeAutoTrade(ctx context.Context, sym exchange.Symbol) error {
	a.log.Info("smoke: waiting for live mark", "symbol", sym)
	deadline := time.NewTimer(45 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return fmt.Errorf("smoke: timeout waiting for mark on %s", sym)
		case <-tick.C:
			if m, ok := a.cache.Mark(sym); ok && m.Price != "" {
				a.log.Info("smoke: got mark", "symbol", m.Symbol, "price", m.Price)
				return a.forceCrossoverOrder(ctx, sym, m.Price)
			}
		}
	}
}

func (a *App) forceCrossoverOrder(ctx context.Context, sym exchange.Symbol, markPrice string) error {
	ma, ok := a.strat.(*strategy.MACrossover)
	if !ok {
		// Fall back: place a direct long via signal executor with synthetic reason.
		return a.executeSignal(ctx, strategy.Signal{
			Symbol:   sym,
			Side:     exchange.SideBuy,
			Qty:      a.cfg.Strategy.Qty,
			Leverage: a.cfg.Strategy.Leverage,
			Reason:   "smoke direct open (strategy is not ma_crossover)",
		})
	}

	px, err := decimal.NewFromString(markPrice)
	if err != nil {
		return err
	}
	base := px.InexactFloat64()
	need := a.cfg.Strategy.SlowPeriod
	if need < 2 {
		need = 20
	}
	// Chronologically declining closes → prevRel = -1 (fast < slow).
	seed := make([]float64, 0, need)
	for i := 0; i < need; i++ {
		seed = append(seed, base*(1.04-0.003*float64(i)))
	}
	ma.SeedCloses(sym, seed)

	// Sharp rise → golden cross → buy signal through OnKline → executeSignal.
	var sigs []strategy.Signal
	for i := 0; i < 8; i++ {
		sigs, err = ma.OnKline(ctx, exchange.Kline{
			Symbol:   sym,
			Interval: exchange.Interval1m,
			Close:    fmt.Sprintf("%.8f", base*(1.05+0.02*float64(i))),
			Closed:   true,
		})
		if err != nil {
			return err
		}
		if len(sigs) > 0 {
			break
		}
	}
	if len(sigs) == 0 {
		a.log.Warn("smoke: no crossover after seed; falling back to direct paper open")
		return a.executeSignal(ctx, strategy.Signal{
			Symbol:   sym,
			Side:     exchange.SideBuy,
			Qty:      a.cfg.Strategy.Qty,
			Leverage: a.cfg.Strategy.Leverage,
			Reason:   "smoke direct open (crossover fallback)",
		})
	}
	a.applySignals(ctx, sigs, nil)
	if a.orderCount.Load() < 1 {
		return fmt.Errorf("smoke: no paper order placed")
	}
	snap := a.engine.Account().Snapshot()
	_ = a.store.WriteLatestEquity(snap)
	a.log.Info("smoke equity", "equity", snap.Equity, "positions", len(snap.Positions))
	return nil
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

func resolvePath(path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	if _, err := os.Stat(path); err == nil {
		return path
	}
	alt := filepath.Join("..", "..", path)
	if _, err := os.Stat(alt); err == nil {
		return alt
	}
	return path
}
