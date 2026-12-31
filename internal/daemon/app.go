package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ai-trade/internal/broker"
	"ai-trade/internal/config"
	"ai-trade/internal/console"
	"ai-trade/internal/exchange"
	"ai-trade/internal/exchange/binance"
	"ai-trade/internal/exchange/gate"
	"ai-trade/internal/exchange/usstock"
	"ai-trade/internal/gex"
	"ai-trade/internal/market"
	"ai-trade/internal/notify"
	"ai-trade/internal/paper"
	"ai-trade/internal/review"
	"ai-trade/internal/risk"
	"ai-trade/internal/signals/loop"
	"ai-trade/internal/signals/news"
	"ai-trade/internal/signals/polymarket"
	"ai-trade/internal/signals/store"
	"ai-trade/internal/strategy"
	"ai-trade/internal/strategy/steering"
	"ai-trade/internal/stratscore"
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
	// SmokeAutoTrade waits for a live mark then forces multi-strategy paper order paths and exits.
	SmokeAutoTrade bool
	// SmokeSignals refreshes news/Polymarket/steering once (real HTTP with static fallback) then exits.
	SmokeSignals bool
	// SmokeChart aggregates briefly then renders 5m candlestick PNGs once and exits.
	SmokeChart bool
	// ChartWindow optional override for smoke/render: window start
	// (e.g. "2026-10-27T15:00" or "20261027-1500"); end = start + render_every.
	ChartWindow string
	// StrategyNotes / CompareNotes optional review placeholders.
	StrategyNotes string
	CompareNotes  string
}

// book is one strategy + its isolated paper engine/store (+ execution broker).
type book struct {
	id     string
	cfg    config.StrategyConfig
	strat  strategy.Strategy
	engine *paper.Engine
	router exchange.OrderRouter // PaperBroker or BinanceLiveBroker
	store  *paper.JSONStore

	// tradeSymbols is the allowlist for strategy OnMark/OnKline/OnTick (nil/empty = all).
	// Marks still update every book engine for equity/marking; only signal generation is filtered.
	tradeSymbols map[exchange.Symbol]struct{}

	// invert changes the open side. Exit mirroring is configured independently.
	invert bool
	// Effective per-book exit thresholds.
	takeProfitBPS float64
	stopLossBPS   float64
	takeProfit    float64 // optional abs USDT TP (0 off)
	stopLoss      float64 // optional abs USDT SL (0 off)

	// dayPnL tracks calendar-day realized PnL for max_daily_loss_usdt pause.
	dayMu       sync.Mutex
	dayKey      string // YYYY-MM-DD in daemon loc
	dayRealized decimal.Decimal
	dayPaused   bool
	entryFees   map[exchange.Symbol]decimal.Decimal // guarded by tradeMu
	streak      lossWindow                          // guarded by tradeMu, reconstructed from fills
	activity    strategyActivity
}

func (b *book) acceptsSymbol(sym exchange.Symbol) bool {
	if b == nil || len(b.tradeSymbols) == 0 {
		return true
	}
	_, ok := b.tradeSymbols[sym]
	return ok
}

// App is the single in-process runtime: market feed + strategies + paper + review scheduler.
type App struct {
	trials  *trialSet   // on the parent only
	trial   *superTrial // on an isolated paper runtime only
	opts    Options
	log     *slog.Logger
	cfg     config.Root
	feed    *binance.Feed
	cfdFeed *gate.CFDFeed // DIAUSDT (Dow) marks via Gate public CFD ticker
	cache   *market.Cache
	quotes  *market.FileStore
	books   []*book
	pool    *risk.PoolGuard
	loc     *time.Location

	// Execution mode (paper default). Live uses shared TradingVenue(s) + per-book mirror.
	execMode   broker.Mode
	execVenue  string // exchange.venues joined: binance | binance,gate
	execReason string
	execWarn   string
	liveVenues map[string]exchange.TradingVenue
	keySource  string
	keyMasked  string

	// Open-move gate (USDT); 0 disables. Smoke forces 0. Strategy YAML may override per book.
	minOpenMove float64
	// Assumed edge (bps) used as poly_news move proxy when Signal.MoveKnown is false.
	minEdgeBPS float64
	// Exit management uses projected net amounts and optional early protective stops.
	takeProfitBPS   float64
	stopLossBPS     float64
	takeProfit      float64 // optional abs USDT TP (0 off)
	stopLoss        float64 // optional abs USDT SL (0 off)
	minHold         time.Duration
	fundingPauseAbs float64

	markCount  atomic.Int64
	klineCount atomic.Int64
	tickCount  atomic.Int64
	orderCount atomic.Int64

	signals  *loop.Refresher
	sigStore *store.Store

	fundingCli *binance.FundingClient
	fundingMu  sync.Mutex
	funding    map[exchange.Symbol]float64 // signed last funding rate

	// US equity RTH lead (Yahoo SPY/QQQ/DIA) → us_session_track / short_term_reversal / overnight_fade.
	usLead *usstock.LeadPoller

	// Central regime classifier (trend_up/trend_down/ranging) + strategy allowlists.
	// Crypto primary (BTC) may blend news/poly. US-index opens use usGEX instead.
	regime       *strategy.RegimeEngine
	otherRegimes map[exchange.Symbol]*strategy.RegimeEngine
	observations signalMonitor
	// usGEX: dealer-gamma US regime (SPY/QQQ). usPrice: news-free SPY structure fallback.
	usGEX   *gex.USGate
	usPrice *strategy.RegimeEngine

	// 5m (or configured) OHLC aggregation + optional JSON persist + PNG scheduler.
	bars       *market.BarAggregator
	klineStore *market.KlineStore

	// tradeMu serializes opens/closes against paper auto-reset archive/reload.
	tradeMu   sync.Mutex
	archiveMu sync.RWMutex
	autoReset autoResetState

	// Per-strategy running scores from closed-trade PnL (persisted under paper dir).
	scores *stratscore.Store

	// Optional Telegram fill notifications (Nop when disabled / secrets empty).
	tg notify.Notifier
	// openAt tracks first open time per strategy+symbol for hold duration on close.
	openAtMu sync.Mutex
	openAt   map[string]time.Time

	// Direction-gate open scores (strategy|symbol → event score + metadata at open).
	// Cleared on close / auto-reset.
	openScoreMu sync.Mutex
	openScores  map[string]openScoreRecord
	// dirScore is the pluggable ScoreProvider (default SimpleScoreProvider; Composite hooks OK).
	dirScore ScoreProvider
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

	paperRoot := resolvePath(cfg.Daemon.PaperDir)
	if err := os.MkdirAll(paperRoot, 0o755); err != nil {
		return nil, fmt.Errorf("paper root: %w", err)
	}

	resolved, err := broker.ResolveMulti(cfg.Exchange, nil)
	if err != nil {
		return nil, err
	}
	var liveVenues map[string]exchange.TradingVenue
	if resolved.Mode == broker.ModeLive {
		liveVenues, err = broker.BuildLiveVenues(resolved, cfg.Exchange, log)
		if err != nil {
			return nil, fmt.Errorf("live venues: %w", err)
		}
		// Auto-reset archives/resets paper books — dangerous alongside real orders.
		if cfg.Paper.AutoResetEnabled() {
			off := false
			cfg.Paper.AutoResetOnBlock = &off
			log.Warn("LIVE mode: forcing paper.auto_reset_on_block=false")
		}
	}

	pool := risk.NewPoolGuard(risk.Config{
		MaxDrawdownPct:  decimal.NewFromFloat(cfg.Risk.MaxDrawdownPct),
		MaxLeverage:     cfg.Paper.MaxLeverage,
		WarnDrawdownPct: decimal.NewFromFloat(cfg.Risk.WarnDrawdownPct),
	})

	cache := market.NewCache()
	strats, stratCfgs, err := strategy.NewAllFromConfig(cfg)
	if err != nil {
		return nil, err
	}

	// Smoke forces tiny open/close paths; temporarily disable economic gates so -smoke still works.
	minClose := decimal.NewFromFloat(cfg.Paper.CloseAbsPnLFloor())

	minEdge := decimal.NewFromFloat(cfg.Paper.EdgeBPS())
	minOpenMove := cfg.Paper.OpenMoveFloor()
	minHold := cfg.Paper.MinHoldDuration()
	stopLossBPS := decimal.NewFromFloat(cfg.Paper.StopLossBPSFloor())
	takeProfitBPS := decimal.NewFromFloat(cfg.Paper.TakeProfitBPSFloor())
	stopLossAbs := decimal.NewFromFloat(cfg.Paper.StopLossFloor())
	takeProfitAbs := decimal.NewFromFloat(cfg.Paper.TakeProfitFloor())
	if opts.SmokeAutoTrade {
		minClose = decimal.Zero

		minOpenMove = 0
		minHold = 0
		stopLossBPS = decimal.Zero
		takeProfitBPS = decimal.Zero
		stopLossAbs = decimal.Zero
		takeProfitAbs = decimal.Zero
		log.Info("smoke: economic gates disabled (min_close/min_hold/min_open_move/stop/tp = 0)")
		if resolved.Mode == broker.ModeLive {
			return nil, fmt.Errorf("daemon: -smoke refuses LIVE mode (would place real orders)")
		}
	}

	scorePath := stratscore.Path(paperRoot)
	scores, err := stratscore.Load(scorePath)
	if err != nil {
		return nil, fmt.Errorf("strategy scores: %w", err)
	}
	scoreIDs := make([]string, 0, len(strats))
	for _, s := range strats {
		scoreIDs = append(scoreIDs, s.Name())
	}
	if err := scores.Ensure(scoreIDs); err != nil {
		return nil, fmt.Errorf("strategy scores ensure: %w", err)
	}
	log.Info("strategy scores loaded",
		"path", scorePath,
		"strategies", len(scoreIDs),
		"scores", strings.Join(scores.FormatLines(), " "),
	)

	books := make([]*book, 0, len(strats))
	for i, s := range strats {
		sc := stratCfgs[i]
		id := s.Name()
		bookDir := paper.StrategyBookDir(paperRoot, id)
		store, err := paper.NewJSONStore(bookDir)
		if err != nil {
			return nil, fmt.Errorf("paper store %s: %w", id, err)
		}
		invert := sc.InvertSignalsEnabled(cfg.Execution)
		bookSLBPS := sc.StopLossBPSFloor(cfg.Paper)
		bookTPBPS := sc.TakeProfitBPSFloor(cfg.Paper)
		bookSLAbs := cfg.Paper.StopLossFloor()
		bookTPAbs := cfg.Paper.TakeProfitFloor()
		if sc.MirrorExitsEnabled(cfg.Execution) {
			bookSLBPS, bookTPBPS = config.MirrorExitThresholds(bookSLBPS, bookTPBPS)
			bookSLAbs, bookTPAbs = config.MirrorExitThresholds(bookSLAbs, bookTPAbs)
		}
		engSLBPS := stopLossBPS
		engTPBPS := takeProfitBPS
		engSLAbs := stopLossAbs
		engTPAbs := takeProfitAbs
		if !opts.SmokeAutoTrade {
			engSLBPS = decimal.NewFromFloat(bookSLBPS)
			engTPBPS = decimal.NewFromFloat(bookTPBPS)
			engSLAbs = decimal.NewFromFloat(bookSLAbs)
			engTPAbs = decimal.NewFromFloat(bookTPAbs)
		}
		engine := paper.NewEngine(paper.EngineConfig{
			InitialEquity: decimal.NewFromFloat(cfg.Paper.InitialEquityUSDT),
			Fees: paper.FeeConfig{
				TakerRate:   decimal.NewFromFloat(cfg.Paper.TakerFeeRate),
				SlippageBPS: decimal.NewFromFloat(cfg.Paper.SlippageBPS),
			},
			Marks:                paper.CacheMarks{Cache: cache},
			Risk:                 pool,
			Store:                store,
			MaxLeverage:          cfg.Paper.MaxLeverage,
			StrategyID:           id,
			MinCloseAbsPnLUSDT:   minClose,
			StopLossAbsPnLUSDT:   engSLAbs,
			StopLossBPS:          engSLBPS,
			TakeProfitBPS:        engTPBPS,
			TakeProfitAbsPnLUSDT: engTPAbs,
			MinHold:              minHold,
			StopBypassMinHold:    cfg.Risk.StopBypassMinHold,
			MinOpenTargetPnLUSDT: decimal.Zero, // daemon owns sizing, never inflate after caps
			MinEdgeBPS:           minEdge,
			Log:                  log,
		})
		// Restore depleted/live ledger from disk so DD state survives restarts (enables auto-reset).
		// Prefer latest_equity.json; on NUL/corrupt JSON fall back to last equity.jsonl row
		// (never silently reset to InitialEquity=500 when ledger history exists).
		if snap, src, ok, err := paper.LoadBookSnapshotForRestore(bookDir); err != nil {
			log.Warn("paper restore equity", "strategy", id, "err", err)
		} else if ok {
			if err := engine.RestoreFromSnapshot(snap); err != nil {
				log.Warn("paper restore snapshot", "strategy", id, "err", err)
			} else {
				log.Info("paper restored ledger",
					"strategy", id,
					"equity", snap.Equity,
					"peak", snap.PeakEquity,
					"drawdown_pct", snap.DrawdownPct,
					"source", src,
				)
				if src != "latest_equity.json" {
					if werr := store.WriteLatestEquity(snap); werr != nil {
						log.Warn("paper heal latest_equity", "strategy", id, "err", werr)
					}
				}
			}
		}
		pool.Add(id, engine.Account())

		mb, err := broker.NewMultiBroker(broker.MultiConfig{
			Mode:          resolved.Mode,
			Configured:    resolved.Venues,
			StrategyAllow: sc.VenueAllowlist(),
			Engine:        engine,
			Live:          liveVenues,
			Log:           log,
		})
		if err != nil {
			return nil, fmt.Errorf("multi broker %s: %w", id, err)
		}
		router := exchange.OrderRouter(mb)
		tradeSyms := config.ResolveStrategySymbols(cfg, sc)
		allow := make(map[exchange.Symbol]struct{}, len(tradeSyms))
		for _, sym := range tradeSyms {
			allow[exchange.Symbol(sym)] = struct{}{}
		}
		bk := &book{
			id:            id,
			cfg:           sc,
			strat:         s,
			engine:        engine,
			router:        router,
			store:         store,
			tradeSymbols:  allow,
			invert:        invert,
			takeProfitBPS: bookTPBPS,
			stopLossBPS:   bookSLBPS,
			takeProfit:    bookTPAbs,
			stopLoss:      bookSLAbs,
		}
		if opts.SmokeAutoTrade {
			bk.takeProfitBPS = 0
			bk.stopLossBPS = 0
			bk.takeProfit = 0
			bk.stopLoss = 0
		}
		venueAllow := sc.VenueAllowlist()
		venueAllowStr := "(all configured)"
		if len(venueAllow) > 0 {
			venueAllowStr = strings.Join(venueAllow, ",")
		}
		log.Info("strategy symbols",
			"strategy", id,
			"symbol_set", sc.SymbolSet,
			"symbols", strings.Join(tradeSyms, ","),
			"venues_allow", venueAllowStr, "observe_only", sc.ObserveOnlySymbols, "confirm_breakout", sc.ConfirmBreakout,
		)
		if invert {
			log.Info("strategy invert_signals on",
				"strategy", id,
				"stop_loss_bps", bk.stopLossBPS,
				"take_profit_bps", bk.takeProfitBPS,
			)
		}
		books = append(books, bk)
	}
	pool.RecalibratePeak()

	feed := binance.NewFeed(binance.Config{Market: cfg.Market.ID, Logger: log})
	cfdFeed := gate.NewCFDFeed(gate.CFDFeedConfig{Interval: 2 * time.Second})

	app := &App{
		opts:            opts,
		log:             log,
		cfg:             cfg,
		feed:            feed,
		cfdFeed:         cfdFeed,
		cache:           cache,
		quotes:          market.NewFileStore(resolvePath(cfg.Daemon.QuotesPath)),
		books:           books,
		pool:            pool,
		loc:             loc,
		execMode:        resolved.Mode,
		execVenue:       strings.Join(resolved.Venues, ","),
		execReason:      resolved.Reason,
		execWarn:        resolved.Warn,
		liveVenues:      liveVenues,
		keySource:       resolved.Credentials.Source,
		keyMasked:       broker.MaskKey(resolved.Credentials.APIKey),
		minOpenMove:     minOpenMove,
		minEdgeBPS:      cfg.Paper.EdgeBPS(),
		takeProfitBPS:   cfg.Paper.TakeProfitBPSFloor(),
		stopLossBPS:     cfg.Paper.StopLossBPSFloor(),
		takeProfit:      cfg.Paper.TakeProfitFloor(),
		stopLoss:        cfg.Paper.StopLossFloor(),
		minHold:         minHold,
		fundingPauseAbs: cfg.Paper.FundingPauseAbs(),
		fundingCli:      binance.NewFundingClient(),
		funding:         make(map[exchange.Symbol]float64),
		tg:              notify.New(cfg.Telegram, log),
		scores:          scores,
		openAt:          make(map[string]time.Time),
		openScores:      make(map[string]openScoreRecord),
	}
	app.dirScore = CompositeScoreProvider{
		Base: SimpleScoreProvider{Gate: cfg.Execution.DirectionGate},
		// Research #2 cut_score mode + future stretch/accuracy modifiers.
		Modifiers: researchScoreModifiers(app),
	}
	if opts.SmokeAutoTrade {
		app.takeProfitBPS = 0
		app.stopLossBPS = 0
		app.takeProfit = 0
		app.stopLoss = 0
		app.minHold = 0
		app.fundingPauseAbs = 0
	}
	if !opts.SmokeAutoTrade {
		if err := app.restoreDay(paperRoot); err != nil {
			return nil, err
		}
	}
	app.initSignals()
	app.initCharts()
	app.initUSEquityLead()
	app.initRegime()
	if err := app.initTrials(paperRoot); err != nil {
		return nil, err
	}
	return app, nil
}

func (a *App) initUSEquityLead() {
	if !a.cfg.USEquity.USEquityEnabled() {
		return
	}
	hasLeadConsumer := false
	for _, b := range a.books {
		if _, ok := b.strat.(strategy.USLeadReceiver); ok {
			hasLeadConsumer = true
			break
		}
	}
	if !hasLeadConsumer {
		return
	}
	uc := a.cfg.USEquity
	provider := strings.ToLower(strings.TrimSpace(uc.Provider))
	if provider == "" {
		provider = "yahoo"
	}
	if provider == "finnhub" {
		keyEnv := uc.APIKeyEnv
		if keyEnv == "" {
			keyEnv = "FINNHUB_API_KEY"
		}
		if strings.TrimSpace(os.Getenv(keyEnv)) == "" {
			a.log.Warn("us_equity provider=finnhub but env empty; falling back to yahoo (no key)",
				"api_key_env", keyEnv)
			provider = "yahoo"
		} else {
			// Phase-1: Finnhub path reserved; Yahoo covers free lead without paid keys.
			a.log.Info("us_equity finnhub key present but Phase-1 uses Yahoo chart (no key); set provider=yahoo explicitly to silence")
			provider = "yahoo"
		}
	}
	_ = provider
	a.usLead = usstock.NewLeadPoller(usstock.LeadConfig{
		Symbols:     uc.Symbols,
		LookbackMin: uc.LookbackMin,
		ReturnBPS:   uc.ReturnBPS,
		UseEMACross: uc.EMACrossEnabled(),
		EMAFast:     uc.EMAFast,
		EMASlow:     uc.EMASlow,
		APIKeyEnv:   uc.APIKeyEnv,
	})
}

func (a *App) initSignals() {
	sc := a.cfg.Signals
	if !sc.SignalsEnabled() && !a.opts.SmokeSignals {
		return
	}
	sigDir := resolvePath(sc.Dir)
	if sigDir == "" {
		sigDir = "data/signals"
	}
	a.sigStore = store.New(sigDir)

	var newsProv news.Provider
	if sc.News.Enabled == nil || *sc.News.Enabled {
		newsProv = news.NewProvider(news.Config{
			Provider:     sc.News.Provider,
			AuthTokenEnv: sc.News.APIKeyEnv,
			RSSFeeds:     sc.News.RSSFeeds,
			Limit:        sc.News.Limit,
			Log:          a.log,
		})
	}
	var poly polymarket.Fetcher
	if sc.Polymarket.Enabled == nil || *sc.Polymarket.Enabled {
		poly = polymarket.NewClient(polymarket.Config{
			BaseURL:  sc.Polymarket.BaseURL,
			Keywords: sc.Polymarket.Keywords,
			Limit:    sc.Polymarket.Limit,
		})
	}
	stCfg := steering.DefaultConfig()
	stCfg.PolyObserveOnly = sc.Steering.PolyObserveOnly
	if sc.Steering.MinNewsAbsScore != 0 {
		stCfg.MinNewsAbsScore = sc.Steering.MinNewsAbsScore
	}
	if sc.Steering.PolyYesBullish != 0 {
		stCfg.PolyYesBullish = sc.Steering.PolyYesBullish
	}
	if sc.Steering.PolyYesBearish != 0 {
		stCfg.PolyYesBearish = sc.Steering.PolyYesBearish
	}
	if sc.Steering.SizeMultMin != 0 {
		stCfg.SizeMultMin = sc.Steering.SizeMultMin
	}
	if sc.Steering.SizeMultMax != 0 {
		stCfg.SizeMultMax = sc.Steering.SizeMultMax
	}
	if sc.Steering.AlignBoost != 0 {
		stCfg.AlignBoost = sc.Steering.AlignBoost
	}

	a.signals = &loop.Refresher{
		News:       newsProv,
		Poly:       poly,
		Policy:     steering.Policy{Cfg: stCfg},
		Store:      a.sigStore,
		Log:        a.log,
		NewsEvery:  time.Duration(sc.News.PollIntervalSec) * time.Second,
		PolyEvery:  time.Duration(sc.Polymarket.PollIntervalSec) * time.Second,
		SteerEvery: time.Duration(sc.Steering.PollIntervalSec) * time.Second,
		OnDecision: a.onSteeringDecision,
	}
}

func (a *App) onSteeringDecision(d steering.Decision) {
	a.applySteeringBiasToRegime(d)
	for _, b := range a.books {
		switch s := b.strat.(type) {
		case *strategy.PolyNews:
			s.SetDecision(d)
		case *strategy.MacroEventScalp:
			s.SetDecision(d)
		}
	}
}

func (a *App) strategyNames() string {
	names := make([]string, 0, len(a.books))
	for _, b := range a.books {
		names = append(names, b.id)
	}
	return strings.Join(names, ",")
}

func joinSymbols(syms []exchange.Symbol) string {
	parts := make([]string, 0, len(syms))
	for _, s := range syms {
		parts = append(parts, string(s))
	}
	return strings.Join(parts, ",")
}

// printTelegramBanner reports whether fill notifications will be sent (never logs the token).
func (a *App) printTelegramBanner() {
	if a.tg != nil && a.tg.Enabled() {
		res := notify.Resolve(a.cfg.Telegram, nil)
		fmt.Printf("telegram=ON chats=%d (groups=%d dms=%d; async fill notify; token/ids not logged)\n",
			res.ChatCount(), len(res.GroupChatIDs), len(res.DMChatIDs))
		return
	}
	fmt.Println("telegram=OFF (enabled=false or bot_token/destinations empty — fills still trade; no TG push)")
}

// printExecutionBanner logs a clear PAPER vs LIVE startup line (keys masked).
func (a *App) printExecutionBanner() {
	mode := a.execMode
	if mode == "" {
		mode = broker.ModePaper
	}
	venue := a.execVenue
	if venue == "" {
		venue = strings.Join(a.cfg.Exchange.EnabledVenues(), ",")
	}
	liveList := make([]string, 0, len(a.liveVenues))
	for name := range a.liveVenues {
		liveList = append(liveList, name)
	}
	sort.Strings(liveList)
	switch mode {
	case broker.ModeLive:
		testnetParts := make([]string, 0, 2)
		if a.cfg.Exchange.Binance.UseTestnet {
			testnetParts = append(testnetParts, "binance_testnet=true")
		}
		if a.cfg.Exchange.Gate.UseTestnet {
			testnetParts = append(testnetParts, "gate_testnet=true")
		}
		testnet := ""
		if len(testnetParts) > 0 {
			testnet = " " + strings.Join(testnetParts, ",")
		}
		fmt.Printf("*** EXECUTION MODE: LIVE *** venues=%s live=%s real orders%s key=%s source=%s latch=true\n",
			venue, strings.Join(liveList, ","), testnet, a.keyMasked, a.keySource)
		fmt.Printf("execution_reason=%s\n", a.execReason)
		fmt.Printf("WARNING: multi-strategy books share futures account(s) — start with one strategy; LIVE fan-out places on every live target venue\n")
		a.log.Warn("LIVE trading enabled",
			"venues", venue,
			"live", strings.Join(liveList, ","),
			"key_masked", a.keyMasked,
			"key_source", a.keySource,
			"reason", a.execReason,
		)
	default:
		fmt.Printf("*** EXECUTION MODE: PAPER *** venues=%s simulated fills only (no exchange orders) key=%s source=%s live_trading_enabled=%v\n",
			venue, a.keyMasked, a.keySource, a.cfg.Exchange.LiveTradingEnabled)
		fmt.Printf("execution_reason=%s\n", a.execReason)
		fmt.Printf("books: binance=BTC/ETH paper|live latch=%v; gate=US-index CFD (SPY/QQQ/DIA) paper|live latch=%v\n",
			a.cfg.Exchange.VenueLiveTradingEnabled("binance"), a.cfg.Exchange.VenueLiveTradingEnabled("gate"))
		a.log.Info("PAPER trading mode",
			"venues", venue,
			"key_masked", a.keyMasked,
			"key_source", a.keySource,
			"reason", a.execReason,
			"binance_latch", a.cfg.Exchange.VenueLiveTradingEnabled("binance"),
			"gate_latch", a.cfg.Exchange.VenueLiveTradingEnabled("gate"),
		)
	}
	if a.execWarn != "" {
		fmt.Printf("execution_warn=%s\n", a.execWarn)
		a.log.Warn(a.execWarn)
	}
}

// minOpenMoveSummary lists each book's effective open-move floor (strategy override or paper).
func (a *App) minOpenMoveSummary() string {
	parts := make([]string, 0, len(a.books))
	for _, b := range a.books {
		parts = append(parts, fmt.Sprintf("%s=%.0f", b.id, b.cfg.OpenMoveFloor(a.cfg.Paper)))
	}
	return strings.Join(parts, ",")
}

// invertSummary lists strategies with invert_signals (side flip + mirrored TP/SL).
func (a *App) invertSummary() string {
	parts := make([]string, 0, len(a.books))
	for _, b := range a.books {
		if b == nil || !b.invert {
			continue
		}
		parts = append(parts, fmt.Sprintf("%s(sl=%.0f/tp=%.0f)", b.id, b.stopLossBPS, b.takeProfitBPS))
	}
	return strings.Join(parts, ",")
}

// Run starts market subscriptions, strategy routing, and the review scheduler until ctx ends.
func (a *App) Run(ctx context.Context) error {
	defer a.feed.Close()
	if a.cfdFeed != nil {
		defer a.cfdFeed.Close()
	}

	if a.opts.Duration > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, a.opts.Duration)
		defer cancel()
	}

	symbols := binance.ParseSymbols(a.cfg.Symbols)
	if len(symbols) == 0 {
		return fmt.Errorf("daemon: no symbols configured")
	}
	binanceSyms, gateCFDSyms := gate.PartitionMarketSymbols(symbols)
	if !a.opts.SmokeAutoTrade && !a.opts.SmokeSchedule && !a.opts.SmokeSignals && !a.opts.SmokeChart {
		if _, updated, err := a.quotes.ReadSnapshot(); err == nil && !updated.IsZero() && time.Since(updated) > 2*time.Minute {
			a.log.Warn("startup quote gap", "last_snapshot", updated, "gap", time.Since(updated))
		}
		a.backfillReviews(ctx)
	}

	fmt.Printf("ai-trade daemon %s\n", config.Version)
	a.printExecutionBanner()
	a.log.Info("paper protection", "max_book_dd_pct", a.cfg.Risk.MaxBookDrawdownPct, "max_symbol_notional", a.cfg.Risk.MaxSymbolNotionalUSDT, "max_mark_age_sec", a.cfg.Risk.MaxMarkAgeSec, "stop_bypass_min_hold", a.cfg.Risk.StopBypassMinHold, "poly_observe_only", a.cfg.Signals.Steering.PolyObserveOnly)
	a.printTelegramBanner()
	a.log.Info("entry controls", "max_consecutive_losses", a.cfg.Risk.MaxConsecutiveLosses,
		"loss_pause_hours", a.cfg.Risk.LossPauseHours, "edge_over_cost_bps", a.cfg.Research.MetaLabel.MinEdgeOverCostBPS)
	fmt.Printf("market=%s symbols=%s strategies=%s auto_trade=%v review_at=%s tz=%s\n",
		a.cfg.Market.ID, strings.Join(a.cfg.Symbols, ","), a.strategyNames(),
		a.cfg.Daemon.AutoTradeEnabled(), a.cfg.Daemon.ReviewAt, a.cfg.Timezone.DayCut)
	fmt.Printf("paper_dir=%s reviews=%s quotes=%s equity_per_book=%.0f USDT (global DD=%g%% auto_reset=%v cooldown=%ds rejects=%d)\n",
		resolvePath(a.cfg.Daemon.PaperDir), resolvePath(a.cfg.Daemon.ReviewsDir), a.quotes.Path(),
		a.cfg.Paper.InitialEquityUSDT, a.cfg.Risk.MaxDrawdownPct,
		a.cfg.Paper.AutoResetEnabled(), int(a.cfg.Paper.AutoResetCooldown().Seconds()),
		a.cfg.Paper.AutoResetRejectThreshold())
	if a.cfg.Paper.AutoResetEnabled() {
		fmt.Printf("paper soft-trip: pool DD blocks opens then auto review→archive→reset to %.0f (hard-block when auto_reset_on_block=false)\n",
			a.cfg.Paper.InitialEquityUSDT)
	}
	if a.signals != nil {
		fmt.Printf("signals=on dir=%s news=%v poly=%v steering_poll=%ds (paper only; noisy/laggy)\n",
			resolvePath(a.cfg.Signals.Dir),
			a.cfg.Signals.News.Provider,
			a.cfg.Signals.Polymarket.Enabled == nil || *a.cfg.Signals.Polymarket.Enabled,
			a.cfg.Signals.Steering.PollIntervalSec)
	}
	if a.bars != nil {
		if a.cfg.Charts.ChartsEnabled() || a.opts.SmokeChart {
			fmt.Printf("charts=on interval=%s every=%s lookback=%d(retention) out=%s color=%s fire=boundary+1m windowed\n",
				a.cfg.Charts.Interval, a.cfg.Charts.RenderEvery, a.cfg.Charts.Lookback,
				resolvePath(a.cfg.Charts.OutputDir), a.cfg.Charts.ColorStyle)
		} else {
			fmt.Printf("charts=off (no PNG scheduler); 5m OHLC agg=on lookback=%d persist=%s (regime/strategies only)\n",
				a.cfg.Charts.Lookback, resolvePath(a.cfg.Charts.PersistDir))
		}
	}
	if a.usLead != nil {
		fmt.Printf("us_equity=on provider=yahoo symbols=%s lookback=%dm thresh=%.0fbps poll=%ds (RTH America/New_York; no API key)\n",
			strings.Join(a.cfg.USEquity.Symbols, ","),
			a.cfg.USEquity.LookbackMin, a.cfg.USEquity.ReturnBPS, a.cfg.USEquity.PollSec)
	}
	if a.regime != nil && a.regime.Enabled() {
		fmt.Printf("regime=on refresh=%ds confirm=%d score_enter=%.2f score_exit=%.2f flatten_on_flip=%v weights price=%.2f poly_news=%.2f (crypto commit gates; flicker logged)\n",
			a.cfg.Regime.RefreshSec, a.cfg.Regime.ConfirmRefreshes,
			a.cfg.Regime.ScoreEnter, a.cfg.Regime.ScoreExit, a.cfg.Regime.FlattenOnFlip,
			a.cfg.Regime.PriceWeight, a.cfg.Regime.PolyNewsWeight)
	}
	if a.usGEX != nil && a.usGEX.Enabled() {
		band := fmt.Sprintf("pct=%.2f", a.cfg.GEX.FlipBandPct)
		if a.cfg.GEX.FlipBandPoints > 0 {
			band = fmt.Sprintf("points=%.2f", a.cfg.GEX.FlipBandPoints)
		}
		fmt.Printf("gex_us=on provider=%s symbols=%s max_dte=%dd poll=%ds flip_band=%s confirm=%d persist=%s fallback=%s (US opens; news/poly excluded)\n",
			a.cfg.GEX.Provider, strings.Join(a.cfg.GEX.Symbols, ","),
			a.cfg.GEX.MaxDTEDays, a.cfg.GEX.PollSec, band, a.cfg.GEX.ConfirmRefreshes,
			resolvePath(a.cfg.GEX.PersistDir), a.cfg.GEX.Fallback)
	}
	fmt.Printf("min_open_move_usdt paper_default=%.0f per_strategy=%s\n",
		a.cfg.Paper.OpenMoveFloor(), a.minOpenMoveSummary())
	if inv := a.invertSummary(); inv != "" {
		fmt.Printf("invert_signals=%s (flip side; mirror TP/SL; execution.invert_signal=%v)\n",
			inv, a.cfg.Execution.InvertSignal)
	} else if a.cfg.Execution.InvertSignal {
		fmt.Printf("invert_signals=ALL (execution.invert_signal=true; flip side; mirror TP/SL)\n")
	} else {
		fmt.Printf("invert_signals=none\n")
	}
	dg := a.cfg.Execution.DirectionGate
	if dg.DirectionGateEnabled() {
		fmt.Printf("direction_gate=ON score_mode=%s aggregate=%s invert_penalty=%.2f notional_weight=%.2f (one net direction; reverse needs higher score to displace)\n",
			dg.ScoreModeOrDefault(), dg.HeldAggregateMode(), dg.InvertPenaltyOrDefault(), dg.NotionalWeight)
	} else {
		fmt.Printf("direction_gate=OFF (cross-book opposing opens allowed)\n")
	}
	rs := a.cfg.Research
	fmt.Printf("research=vol_scale=%v flip_cd=%v/%s rv_route=%v mid_skip=%v meta_label=%v (survey #1–#6 PAPER; no funding/RL/LLM)\n",
		rs.VolScale.VolScaleEnabled(), rs.FlipCooldown.FlipCooldownEnabled(), rs.FlipCooldown.ModeOrDefault(),
		rs.RVRoute.RVRouteEnabled(), rs.RVRoute.MidSkipEnabled(), rs.MetaLabel.MetaLabelEnabled())

	if a.opts.SmokeSignals {
		return a.runSmokeSignals(ctx)
	}

	marks := make(chan exchange.MarkPrice, 256)
	klines := make(chan exchange.Kline, 256)
	ticks := make(chan exchange.Tick, 1024)
	errCh := make(chan error, 6)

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
	wg.Add(1)
	go func() {
		defer wg.Done()
		a.consumeTicks(ctx, ticks)
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		a.monitorLoop(ctx)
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

	if a.signals != nil && a.cfg.Signals.SignalsEnabled() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a.signals.Run(ctx)
		}()
	}
	if a.fundingPauseAbs > 0 && a.fundingCli != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a.fundingLoop(ctx)
		}()
	}
	if a.usLead != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a.usEquityLoop(ctx)
		}()
	}
	if a.regime != nil && a.regime.Enabled() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a.regimeLoop(ctx)
		}()
	}
	if a.usGEX != nil && a.usGEX.Enabled() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a.gexLoop(ctx)
		}()
	}
	if a.bars != nil && a.cfg.Charts.ChartsEnabled() && !a.opts.SmokeChart {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a.chartLoop(ctx)
		}()
	}

	if len(binanceSyms) > 0 {
		go func() {
			if err := a.feed.SubscribeMarkPrice(ctx, binanceSyms, marks); err != nil && ctx.Err() == nil {
				errCh <- fmt.Errorf("markPrice: %w", err)
			}
		}()
		go func() {
			if err := a.feed.SubscribeKline(ctx, binanceSyms, exchange.Interval1m, klines); err != nil && ctx.Err() == nil {
				errCh <- fmt.Errorf("kline: %w", err)
			}
		}()
		go func() {
			if err := a.feed.SubscribeTick(ctx, binanceSyms, ticks); err != nil && ctx.Err() == nil {
				errCh <- fmt.Errorf("aggTrade: %w", err)
			}
		}()
	}
	if len(gateCFDSyms) > 0 && a.cfdFeed != nil {
		a.log.Info("gate CFD mark poll",
			"symbols", joinSymbols(gateCFDSyms),
			"interval", a.cfdFeed.Interval.String(),
		)
		fmt.Printf("gate_cfd_marks=on symbols=%s interval=%s (SPY→US500 QQQ→NAS100 DIA→US30)\n",
			joinSymbols(gateCFDSyms), a.cfdFeed.Interval)
		go func() {
			if err := a.cfdFeed.RunAll(ctx, gateCFDSyms, marks, klines, ticks); err != nil && ctx.Err() == nil {
				errCh <- fmt.Errorf("gateCFD: %w", err)
			}
		}()
	}

	if a.opts.SmokeChart {
		return a.runSmokeChart(ctx)
	}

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
		if err := a.runSmokeAutoTrade(ctx, symbols); err != nil {
			return err
		}
		fmt.Println("smoke OK")
		return nil
	}

	// After restore, if pool already at/over max DD, fire review→archive→reset without waiting for N rejects.
	a.maybeAutoResetOnStartup()

	select {
	case <-ctx.Done():
		a.gracefulShutdown(&wg, ctx.Err())
		return nil
	case err := <-errCh:
		return err
	}
}

// gracefulShutdown stops market WS, drains loops, flushes paper/quote writers.
// Waits up to ShutdownTimeout for goroutines; returns afterward so main can exit.
func (a *App) gracefulShutdown(wg *sync.WaitGroup, reason error) {
	a.log.Info("shutdown: signal received, cleaning up", "reason", reason)

	// Stop accepting / reconnecting WS; Subscribe* already honour ctx cancel.
	_ = a.feed.Close()

	if err := a.quotes.WriteSnapshot(a.cache.Snapshot()); err != nil {
		a.log.Warn("shutdown: flush quotes", "err", err)
	}
	for _, b := range a.books {
		if err := b.store.Flush(b.engine.Account().Snapshot()); err != nil {
			a.log.Warn("shutdown: flush paper", "strategy", b.id, "err", err)
		}
	}
	if a.tg != nil {
		a.tg.Close()
	}

	if waitGroupOrTimeout(wg, ShutdownTimeout) {
		if a.trials != nil {
			a.trials.checkpoint(a.nowLocal(), true)
		}
		a.log.Info("shutdown: resources released",
			"marks", a.markCount.Load(),
			"klines", a.klineCount.Load(),
			"ticks", a.tickCount.Load(),
			"orders", a.orderCount.Load())
	} else {
		a.log.Warn("shutdown: timeout waiting for goroutines; continuing exit",
			"timeout", ShutdownTimeout.String(),
			"marks", a.markCount.Load(),
			"klines", a.klineCount.Load(),
			"ticks", a.tickCount.Load(),
			"orders", a.orderCount.Load())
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
			d, err := decimal.NewFromString(m.Price)
			valid := err == nil && d.IsPositive()
			if valid {
				a.tradeMu.Lock()
				a.cache.UpdateMark(m)
				for _, b := range a.books {
					b.engine.UpdateMark(m.Symbol, d)
				}
				a.tradeMu.Unlock()
				px := d.InexactFloat64()
				if a.regime != nil {
					a.regimeFor(m.Symbol).ObserveMark(m.Symbol, px)
				}
				if a.usPrice != nil && isUSIndexTradeSymbol(m.Symbol) {
					a.usPrice.ObserveMark(m.Symbol, px)
				}
			}
			n := a.markCount.Add(1)
			if n <= 4 || n%100 == 0 {
				a.log.Info("mark", "symbol", m.Symbol, "price", m.Price, "n", n)
			}
			if a.cfg.Daemon.AutoTradeEnabled() && !a.opts.SmokeAutoTrade {
				a.maybeManageExits(ctx, m.Symbol)
				for _, b := range a.books {
					if !b.acceptsSymbol(m.Symbol) {
						continue
					}
					b.activity.marks.Add(1)
					sigs, err := b.strat.OnMark(ctx, m)
					a.applySignals(ctx, b, sigs, err)
				}
				if a.trials != nil && valid {
					a.trials.mark(ctx, m, d)
				}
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
			if a.bars != nil {
				a.bars.Ingest1m(k)
			}
			n := a.klineCount.Add(1)
			if n <= 4 || (k.Closed && n%20 == 0) {
				a.log.Info("kline", "symbol", k.Symbol, "close", k.Close, "closed", k.Closed, "n", n)
			}
			if a.cfg.Daemon.AutoTradeEnabled() && !a.opts.SmokeAutoTrade && k.Closed {
				for _, b := range a.books {
					if !b.acceptsSymbol(k.Symbol) {
						continue
					}
					b.activity.bars.Add(1)
					sigs, err := b.strat.OnKline(ctx, k)
					a.applySignals(ctx, b, sigs, err)
				}
				if a.trials != nil {
					a.trials.kline(ctx, a, k)
				}
			}
		}
	}
}

func (a *App) consumeTicks(ctx context.Context, ticks <-chan exchange.Tick) {
	for {
		select {
		case <-ctx.Done():
			return
		case t, ok := <-ticks:
			if !ok {
				return
			}
			a.cache.UpdateTick(t)
			if a.bars != nil {
				a.bars.IngestTick(t)
			}
			n := a.tickCount.Add(1)
			if n <= 4 || n%500 == 0 {
				a.log.Info("tick", "symbol", t.Symbol, "price", t.Price, "n", n)
			}
			if a.cfg.Daemon.AutoTradeEnabled() && !a.opts.SmokeAutoTrade {
				for _, b := range a.books {
					if !b.acceptsSymbol(t.Symbol) {
						continue
					}
					b.activity.ticks.Add(1)
					sigs, err := b.strat.OnTick(ctx, t)
					a.applySignals(ctx, b, sigs, err)
				}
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
			a.archiveMu.RLock()
			for _, b := range a.books {
				if err := b.store.WriteLatestEquity(b.engine.Account().Snapshot()); err != nil {
					a.log.Warn("persist equity", "strategy", b.id, "err", err)
				}
			}
			a.archiveMu.RUnlock()
		}
	}
}

func (a *App) applySignals(ctx context.Context, b *book, sigs []strategy.Signal, err error) {
	if err != nil {
		b.activity.errors.Add(1)
		a.log.Warn("strategy error", "strategy", b.id, "err", err)
		return
	}
	for _, sig := range sigs {
		// Mandatory force exits (e.g. overnight_fade Sunday) always run even if steering disabled.
		if !sig.ForceClose && !a.strategyEnabled(b.id) {
			b.activity.note(sig, "disabled")
			continue
		}
		sig = a.maybeInvertSignal(b, sig)
		if !sig.ReduceOnly {
			if a.trial == nil {
				a.trackSignal(b, sig)
			}
			if observeOnly(b, sig.Symbol) {
				b.activity.note(sig, "observe_only")
				a.log.Info("observe only", "strategy", b.id, "symbol", sig.Symbol, "side", sig.Side, "reason", sig.Reason)
				continue
			}
		}
		if !sig.ForceClose {
			sig = a.steerSignal(b.id, sig)
		}
		if !sig.ReduceOnly {
			if a.skipOpenAgainstSteerBias(b.id, sig) {
				b.activity.note(sig, "against_bias")
				continue
			}
			if a.skipOpenOneSymbol(b, sig) {
				b.activity.note(sig, "one_symbol_open")
				continue
			}
			if ok, reg := a.regimeAllowsOpen(b.id, false, sig.Symbol); !ok {
				b.activity.note(sig, "regime")
				path := "crypto"
				if isUSIndexTradeSymbol(sig.Symbol) {
					path = "gex_us"
				}
				a.log.Info(fmt.Sprintf("regime gate: strategy=%s regime=%s path=%s", b.id, reg.String(), path),
					"strategy", b.id, "regime", reg.String(), "path", path, "symbol", sig.Symbol, "side", sig.Side,
					"reason", sig.Reason)
				continue
			}
			if skip, why := a.researchOpenGate(b, sig); skip {
				b.activity.note(sig, why)
				a.log.Info("skip open: research gate",
					"strategy", b.id, "symbol", sig.Symbol, "side", sig.Side,
					"detail", why, "reason", sig.Reason)
				continue
			}
			if a.dailyLossPaused(b) {
				b.activity.note(sig, "daily_loss")
				a.log.Info("skip open: max daily loss pause",
					"strategy", b.id, "symbol", sig.Symbol, "side", sig.Side,
					"day_realized", b.dayPnL().StringFixed(4),
					"max_daily_loss_usdt", fmt.Sprintf("%.2f", b.cfg.MaxDailyLossFloor(a.cfg.Paper)))
				continue
			}
			if skip, why := a.fundingBlocksOpen(sig); skip {
				b.activity.note(sig, "funding")
				a.log.Info("skip open: funding filter",
					"strategy", b.id, "symbol", sig.Symbol, "side", sig.Side, "detail", why)
				continue
			}
		}
		sized, skip := a.sizeOpenForMinMove(b, sig)
		if skip {
			b.activity.note(sig, "sizing")
			continue
		}
		sig = sized
		if !sig.ReduceOnly && a.cfg.Execution.DirectionGate.DirectionGateEnabled() && !a.opts.SmokeAutoTrade {
			dec := a.evaluateDirectionGate(b, sig)
			if dec.Reject {
				b.activity.note(sig, "direction")
				a.logDirectionGateDecision(b, sig, dec)
				continue
			}
		}
		if err := a.executeSignal(ctx, b, sig); err != nil {
			b.activity.note(sig, "execution_error")
			a.log.Warn("signal rejected", "strategy", b.id, "reason", sig.Reason, "err", err)
			a.noteOpenBlock(err)
		} else if !sig.ReduceOnly {
			a.clearOpenBlockStreak()
		}
	}
}

// sizeOpenForMinMove sizes open qty so move_usdt >= min_open_move_usdt within THIS book's
// available margin at strategy leverage (capped by paper.max_leverage). Reduce-only and
// smoke paths are unchanged. When the gate is off (threshold ≤ 0), qty is left as steered.
func (a *App) sizeOpenForMinMove(b *book, sig strategy.Signal) (strategy.Signal, bool) {
	if sig.ReduceOnly {
		return sig, false
	}
	if a.opts.SmokeAutoTrade {
		return sig, false
	}
	thresh := a.minOpenMove
	if b != nil {
		thresh = b.cfg.OpenMoveFloor(a.cfg.Paper)
	}
	fixedRisk := a.trial != nil && a.trial.budget > 0
	if !fixedRisk && thresh <= 0 && b.cfg.MaxNotionalFloor(a.cfg.Paper) <= 0 && sig.RiskScale == 0 {
		return sig, false
	}

	qtyDefault, err := decimal.NewFromString(sig.Qty)
	if err != nil || !qtyDefault.GreaterThan(decimal.Zero) {
		a.log.Info("skip open: invalid qty",
			"strategy", b.id, "symbol", sig.Symbol, "qty", sig.Qty)
		return sig, true
	}
	markDec, ok := paper.CacheMarks{Cache: a.cache}.Mark(sig.Symbol)
	if !ok || !markDec.GreaterThan(decimal.Zero) {
		a.log.Info("skip open: no mark for sizing",
			"strategy", b.id, "symbol", sig.Symbol)
		return sig, true
	}

	frac, fracOK := strategy.ResolveMoveFrac(sig, a.minEdgeBPS)
	if !fracOK {
		if fixedRisk && thresh > 0 {
			return sig, true
		}
		thresh = 0
		frac = 0
	}

	lev := sig.Leverage
	if lev <= 0 && b != nil {
		lev = b.cfg.Leverage
	}
	maxLev := a.cfg.Paper.MaxLeverage
	if maxLev <= 0 {
		maxLev = b.engine.MaxLeverage()
	}
	if lev <= 0 {
		lev = maxLev
	}
	if lev > maxLev {
		lev = maxLev
	}
	sig.Leverage = lev

	avail := b.engine.Account().AvailableMargin()
	maxNotional := b.cfg.MaxNotionalFloor(a.cfg.Paper)
	if sig.NotionalScale > 0 && sig.NotionalScale < 1 {
		maxNotional *= sig.NotionalScale
	}
	volMult := 1.0
	if m, ok := a.volScaleNotionalMult(b.id, sig.Symbol); ok && m > 0 && m < 1 {
		volMult = m
		maxNotional *= volMult
	}
	var plan paper.OpenSizePlan
	if fixedRisk {
		plan = paper.PlanFixedRisk(markDec, avail, decimal.NewFromFloat(thresh), decimal.NewFromFloat(frac),
			decimal.NewFromFloat(maxNotional), decimal.NewFromFloat(a.trial.budget), decimal.NewFromFloat(b.stopLossBPS),
			b.engine.Fees(), sig.Side == exchange.SideBuy, lev)
	} else {
		plan = paper.PlanOpenForMinMove(
			qtyDefault, markDec, avail,
			decimal.NewFromFloat(thresh), decimal.NewFromFloat(frac),
			b.engine.Fees(), lev, maxLev,
			decimal.NewFromFloat(maxNotional),
		)
	}

	if !plan.Skip && sig.RiskScale > 0 && sig.RiskScale < 1 {
		plan.ApplyDiscount(decimal.NewFromFloat(sig.RiskScale))
	}
	a.log.Info("open size plan",
		"risk_scale", sig.RiskScale,
		"strategy", b.id,
		"symbol", sig.Symbol,
		"side", sig.Side,
		"qty_default", plan.QtyDefault.String(),
		"qty_needed", plan.QtyNeeded.String(),
		"qty_capped", plan.QtyCapped.String(),
		"move_at_qty", plan.MoveAtQty.StringFixed(6),
		"margin_used", plan.MarginUsed.StringFixed(4),
		"leverage", plan.Leverage,
		"avail_margin", plan.Avail.StringFixed(4),
		"min_open_move_usdt", fmt.Sprintf("%.2f", thresh),
		"max_notional_usdt", fmt.Sprintf("%.2f", maxNotional),
		"vol_scale_mult", fmt.Sprintf("%.2f", volMult),
		"reason", sig.Reason,
	)

	if plan.Skip {
		a.log.Info("skip open: move below threshold after risk limits",
			"strategy", b.id,
			"symbol", sig.Symbol,
			"side", sig.Side,
			"qty_default", plan.QtyDefault.String(),
			"qty_needed", plan.QtyNeeded.String(),
			"qty_capped", plan.QtyCapped.String(),
			"move_at_qty", plan.MoveAtQty.StringFixed(6),
			"margin_used", plan.MarginUsed.StringFixed(4),
			"leverage", plan.Leverage,
			"min_open_move_usdt", fmt.Sprintf("%.2f", thresh),
			"detail", plan.Reason,
			"signal_reason", sig.Reason,
		)
		return sig, true
	}

	sig.Qty = plan.QtyCapped.String()
	return sig, false
}

func (a *App) strategyEnabled(id string) bool {
	if a.signals == nil {
		return true
	}
	dec, ok := a.signals.Latest()
	if !ok || len(dec.Enabled) == 0 {
		return true
	}
	if en, exists := dec.Enabled[id]; exists {
		return en
	}
	return true
}

// skipOpenOneSymbol rejects a new open when the strategy is configured for one_symbol_open
// and this book already holds a position on a different symbol (blocks BTC+ETH stacks).
func (a *App) skipOpenOneSymbol(b *book, sig strategy.Signal) bool {
	if a.opts.SmokeAutoTrade {
		return false
	}
	if b == nil || !b.cfg.OneSymbolOpenEnabled() {
		return false
	}
	other, ok := b.engine.Account().OtherOpenSymbol(sig.Symbol)
	if !ok {
		return false
	}
	a.log.Info("skip open: one_symbol_open (other position)",
		"strategy", b.id,
		"symbol", sig.Symbol,
		"side", sig.Side,
		"open_symbol", other,
		"reason", sig.Reason,
	)
	return true
}

// skipOpenAgainstSteerBias rejects opens that fight a clear steering bias when configured.
// Global signals.steering.reject_against_bias OR per-strategy reject_against_bias enables the hard skip
// (per-strategy path is the 11/27 P0 tighten for tick_momentum / supertrend while others stay soft).
// size_mult_max only caps Decision.SizeMultiplier; logged "steer xN" is weight*size_mult.
func (a *App) skipOpenAgainstSteerBias(id string, sig strategy.Signal) bool {
	if a.opts.SmokeAutoTrade {
		return false
	}
	reject := a.cfg.Signals.Steering.RejectAgainstBiasEnabled()
	if !reject {
		for _, b := range a.books {
			if b != nil && b.id == id && b.cfg.RejectAgainstBiasEnabled() {
				reject = true
				break
			}
		}
	}
	if !reject {
		return false
	}
	if a.signals == nil {
		return false
	}
	dec, ok := a.signals.Latest()
	if !ok {
		return false
	}
	if !steering.ConflictsOpen(dec.Bias, sig.Side) {
		return false
	}
	a.log.Info("skip open: against steer bias",
		"strategy", id,
		"symbol", sig.Symbol,
		"side", sig.Side,
		"bias", string(dec.Bias),
		"aligned", dec.Aligned,
		"reason", sig.Reason,
	)
	return true
}

// maybeInvertSignal flips open side for invert books (buy↔sell) and tags reason.
// Reduce-only / flatten paths are left untouched so closes stay intact.
func (a *App) maybeInvertSignal(b *book, sig strategy.Signal) strategy.Signal {
	if b == nil || !b.invert || sig.ReduceOnly {
		return sig
	}
	switch sig.Side {
	case exchange.SideBuy:
		sig.Side = exchange.SideSell
	case exchange.SideSell:
		sig.Side = exchange.SideBuy
	}
	if sig.Reason == "" {
		sig.Reason = "invert"
	} else {
		sig.Reason = sig.Reason + " [invert]"
	}
	return sig
}

func (a *App) steerSignal(id string, sig strategy.Signal) strategy.Signal {
	if a.signals == nil {
		return sig
	}
	dec, ok := a.signals.Latest()
	if !ok {
		return sig
	}
	w := 1.0
	if ww, exists := dec.Weights[id]; exists {
		w = ww
	}
	mult := dec.SizeMultiplier
	if mult <= 0 {
		mult = 1
	}
	scale := w * mult
	// Soft path when reject_against_bias=false (global) AND strategy does not hard-reject:
	// against-bias opens keep going but shrink to size_mult_min. Strategies with
	// reject_against_bias=true skip soft damp here; skipOpenAgainstSteerBias hard-blocks next.
	againstNote := ""
	stratHardReject := false
	for _, b := range a.books {
		if b != nil && b.id == id && b.cfg.RejectAgainstBiasEnabled() {
			stratHardReject = true
			break
		}
	}
	if !sig.ReduceOnly && !a.cfg.Signals.Steering.RejectAgainstBiasEnabled() && !stratHardReject &&
		steering.ConflictsOpen(dec.Bias, sig.Side) {
		min := a.cfg.Signals.Steering.SizeMultMin
		if min <= 0 {
			min = 0.4
		}
		if scale > min {
			scale = min
		}
		againstNote = " against-soft"
	}
	if scale <= 0 {
		sig.ReduceOnly = true
		sig.Reason = sig.Reason + " [steering weight=0]"
		return sig
	}
	// Priors constrain the sizing ceiling. Risk discounts apply to final qty.
	if !sig.ReduceOnly {
		sig.NotionalScale = w
		sig.RiskScale = min(mult, 1)
		if againstNote != "" {
			sig.RiskScale = min(sig.RiskScale, scale)
		}
	}
	if (scale != 1 || (sig.RiskScale > 0 && sig.RiskScale < 1)) && sig.Qty != "" {
		if q, err := decimal.NewFromString(sig.Qty); err == nil {
			seedScale := scale
			if sig.RiskScale > 0 {
				seedScale /= sig.RiskScale
			}
			sig.Qty = q.Mul(decimal.NewFromFloat(seedScale)).String()
			sig.Reason = fmt.Sprintf("%s [steer x%.2f bias=%s%s]", sig.Reason, scale, dec.Bias, againstNote)
		}
	}
	return sig
}

func (a *App) executeSignal(ctx context.Context, b *book, sig strategy.Signal) error {
	a.tradeMu.Lock()
	defer a.tradeMu.Unlock()

	sym := sig.Symbol
	if !sig.ReduceOnly && observeOnly(b, sym) {
		b.activity.note(sig, "observe_only")
		return nil
	}
	wantLong := sig.Side == exchange.SideBuy
	pos, hasPos := b.engine.Account().Position(sym)

	if hasPos {
		isLong := pos.Side == paper.PosLong
		if (wantLong && isLong) || (!wantLong && !isLong) {
			b.activity.note(sig, "already_held")
			a.log.Info("signal ignored (already in direction)",
				"strategy", b.id, "symbol", sym, "side", sig.Side, "reason", sig.Reason)
			return nil
		}
		closeSide := exchange.SideSell
		if !isLong {
			closeSide = exchange.SideBuy
		}
		clientID := b.id + "-close"
		if sig.ForceClose {
			clientID = b.id + "-force-exit"
		}
		ack, err := b.router.Place(ctx, exchange.OrderRequest{
			Symbol:     sym,
			Side:       closeSide,
			Type:       exchange.OrderTypeMarket,
			Qty:        pos.Qty.String(),
			ReduceOnly: true,
			Force:      sig.ForceClose,
			ClientID:   clientID,
		})
		if err != nil {
			var hold *paper.SkipMinHoldError
			if errors.As(err, &hold) {
				b.activity.note(sig, "min_hold")
				a.log.Info("hold (skip flip before min hold)",
					"strategy", b.id, "symbol", sym,
					"held_sec", hold.Held.Seconds(),
					"min_hold_sec", hold.MinHold.Seconds(),
					"reason", sig.Reason)
				return nil
			}
			var skip *paper.SkipCloseError
			if errors.As(err, &skip) {
				b.activity.note(sig, "min_close")
				// Hold; do not open the flip while abs realized is below the floor.
				// ForceClose should already bypass min_close; log if it somehow still trips.
				a.log.Info("hold (skip flip close below min abs PnL)",
					"strategy", b.id, "symbol", sym,
					"abs_realized_usdt", skip.AbsPnL.StringFixed(8),
					"unrealized_usdt", skip.Unrealized.StringFixed(8),
					"force", sig.ForceClose,
					"reason", sig.Reason)
				return nil
			}
			return fmt.Errorf("close before flip: %w", err)
		}
		a.orderCount.Add(1)
		a.logTrade(b.id, ack, sig.Reason)
		a.notifyLossIfAny(b, sym, ack)
	}

	if sig.ReduceOnly {
		return nil
	}

	if !a.opts.SmokeAutoTrade {
		if why := a.openRiskBlock(b, sig); why != "" {
			b.activity.note(sig, why)
			a.log.Info("skip open: risk", "strategy", b.id, "symbol", sym, "reason", why)
			return nil
		}
	}
	var openRec openScoreRecord
	if a.cfg.Execution.DirectionGate.DirectionGateEnabled() && !a.opts.SmokeAutoTrade {
		dirDec := a.evaluateDirectionGate(b, sig)
		openRec = openScoreRecord{
			Score:    dirDec.NewScore,
			EventKey: dirDec.EventKey,
			Horizon:  dirDec.Horizon,
			Formula:  dirDec.NewDetail,
			Parts:    dirDec.NewParts,
		}
		if dirDec.Reject {
			a.logDirectionGateDecision(b, sig, dirDec)
			return fmt.Errorf("direction_gate: %s", dirDec.RejectReason)
		}
		if len(dirDec.Opposing) > 0 {
			displaced, err := a.displaceOpposingLocked(ctx, b, sig, dirDec)
			if err != nil {
				a.log.Warn("direction_gate displace failed; rejecting new open",
					"strategy", b.id, "symbol", sym, "side", sig.Side,
					"event_key", dirDec.EventKey,
					"horizon", dirDec.Horizon,
					"new_score", fmt.Sprintf("%.4f", dirDec.NewScore),
					"held_score", fmt.Sprintf("%.4f", dirDec.HeldScore),
					"reason_code", dirDec.ReasonCode,
					"err", err)
				return err
			}
			dirDec = displaced
		}
		a.logDirectionGateDecision(b, sig, dirDec)
	} else {
		// Gate off / smoke: still record a score so a later enable has baselines.
		sc := a.scoreSignal(b, sig)
		openRec = openScoreRecord{
			Score:    sc.Score,
			EventKey: sc.EventKey,
			Horizon:  sc.Horizon,
			Formula:  sc.Formula,
			Parts:    sc.Parts,
		}
	}

	ack, err := b.router.Place(ctx, exchange.OrderRequest{
		Symbol:   sym,
		Side:     sig.Side,
		Type:     exchange.OrderTypeMarket,
		Qty:      sig.Qty,
		Leverage: sig.Leverage,
		ClientID: b.id + "-open",
	})
	if err != nil {
		return err
	}
	a.orderCount.Add(1)
	b.activity.note(sig, "opened")
	a.logTrade(b.id, ack, sig.Reason)
	if fee, err := decimal.NewFromString(ack.Fee); err == nil {
		a.noteDayRealized(b, fee.Neg())
		if b.entryFees == nil {
			b.entryFees = make(map[exchange.Symbol]decimal.Decimal)
		}
		b.entryFees[sym] = fee
	}
	if openRec.Score > 0 {
		a.rememberOpenScore(b.id, sym, openRec)
		a.log.Info("direction_gate open score recorded",
			"strategy", b.id, "symbol", sym, "side", sig.Side,
			"event_key", openRec.EventKey,
			"horizon", openRec.Horizon,
			"score", fmt.Sprintf("%.4f", openRec.Score),
			"detail", openRec.Formula,
		)
	}
	return nil
}

func (a *App) notifyLossIfAny(b *book, sym exchange.Symbol, ack exchange.OrderAck) {
	if ack.Message != "close" && ack.Message != "reduce" {
		return
	}
	pnl, err := decimal.NewFromString(ack.RealizedPnL)
	if err != nil {
		return
	}
	a.noteDayRealized(b, pnl)
	if ack.Message == "close" {
		if fee, ok := b.entryFees[sym]; ok {
			pnl = pnl.Sub(fee)
			delete(b.entryFees, sym)
		}
	}
	if b.streak.record(a.cfg.Risk, sym, ack.Message, pnl, a.nowLocal()) {
		a.log.Warn("loss streak pause", "strategy", b.id, "until", b.streak.until, "limit", a.cfg.Risk.MaxConsecutiveLosses)
	}
	a.noteStrategyScore(b.id, pnl)
	if !pnl.IsNegative() {
		return
	}
	if n, ok := b.strat.(strategy.LossNotifier); ok {
		n.NotifyLoss(sym, time.Now())
	}
}

// noteStrategyScore updates the persisted running score from a close/reduce PnL.
// Formula: sign(pnl)*max(1, ceil(|pnl|/10)); pnl==0 → no change. Bookkeeping only.
func (a *App) noteStrategyScore(strategyID string, pnl decimal.Decimal) {
	if a == nil || a.scores == nil {
		return
	}
	f, _ := pnl.Float64()
	delta, total, err := a.scores.Apply(strategyID, f)
	if err != nil {
		a.log.Warn("strategy score save", "strategy", strategyID, "err", err)
		return
	}
	if delta == 0 {
		return
	}
	a.log.Info("strategy score",
		"strategy", strategyID,
		"pnl", pnl.StringFixed(4),
		"delta", delta,
		"score", total,
	)
}

func (a *App) nowLocal() time.Time {
	now := time.Now()
	if a.opts.Clock != nil {
		now = a.opts.Clock.Now()
	}
	if a.loc != nil {
		return now.In(a.loc)
	}
	return now
}

// noteDayRealized accumulates calendar-day realized PnL and may pause opens.
func (a *App) noteDayRealized(b *book, pnl decimal.Decimal) {
	if b == nil || a == nil {
		return
	}
	limit := b.cfg.MaxDailyLossFloor(a.cfg.Paper)
	if limit <= 0 {
		return
	}
	day := a.nowLocal().Format("2006-01-02")
	b.dayMu.Lock()
	defer b.dayMu.Unlock()
	if b.dayKey != day {
		b.dayKey = day
		b.dayRealized = decimal.Zero
		b.dayPaused = false
	}
	b.dayRealized = b.dayRealized.Add(pnl)
	if !b.dayPaused && b.dayRealized.LessThanOrEqual(decimal.NewFromFloat(-limit)) {
		b.dayPaused = true
		a.log.Warn("strategy paused: max daily loss",
			"strategy", b.id,
			"day", day,
			"day_realized", b.dayRealized.StringFixed(4),
			"max_daily_loss_usdt", fmt.Sprintf("%.2f", limit),
		)
	}
}

// dailyLossPaused reports whether new opens are blocked for the local calendar day.
func (a *App) dailyLossPaused(b *book) bool {
	if b == nil || a == nil {
		return false
	}
	limit := b.cfg.MaxDailyLossFloor(a.cfg.Paper)
	if limit <= 0 {
		return false
	}
	day := a.nowLocal().Format("2006-01-02")
	b.dayMu.Lock()
	defer b.dayMu.Unlock()
	if b.dayKey != day {
		b.dayKey = day
		b.dayRealized = decimal.Zero
		b.dayPaused = false
		return false
	}
	return b.dayPaused
}

func (b *book) dayPnL() decimal.Decimal {
	b.dayMu.Lock()
	defer b.dayMu.Unlock()
	return b.dayRealized
}

// maybeManageExits compares net PnL after fees and slippage. Paper rechecks
// the stop under the engine lock before allowing early liquidation.
func (a *App) maybeManageExits(ctx context.Context, sym exchange.Symbol) {
	now := time.Now()
	if a.opts.Clock != nil {
		now = a.opts.Clock.Now()
	}
	for _, b := range a.books {
		tpBPS := b.takeProfitBPS
		slBPS := b.stopLossBPS
		tpAbs := b.takeProfit
		slAbs := b.stopLoss
		if tpBPS <= 0 && slBPS <= 0 && tpAbs <= 0 && slAbs <= 0 {
			continue
		}
		pos, ok := b.engine.Account().Position(sym)
		if !ok {
			continue
		}
		unreal := b.engine.Fees().ProjectedNet(pos, pos.Qty)
		pnlBPS := paper.PnLBPS(pos.EntryPrice, pos.Qty, unreal)
		protected := a.trial != nil && a.trial.protect(pos, pnlBPS)
		wantClose := false
		reason := ""
		switch {
		case tpBPS > 0 && pnlBPS.GreaterThanOrEqual(decimal.NewFromFloat(tpBPS)):
			wantClose = true
			reason = fmt.Sprintf("take_profit_bps projected_net_bps=%s >= %.1f", pnlBPS.StringFixed(2), tpBPS)
		case slBPS > 0 && pnlBPS.LessThanOrEqual(decimal.NewFromFloat(-slBPS)):
			wantClose = true
			reason = fmt.Sprintf("stop_loss_bps projected_net_bps=%s <= -%.1f", pnlBPS.StringFixed(2), slBPS)
		case tpAbs > 0 && unreal.GreaterThanOrEqual(decimal.NewFromFloat(tpAbs)):
			wantClose = true
			reason = fmt.Sprintf("take_profit_abs projected_net=%s >= %.2f", unreal.StringFixed(4), tpAbs)
		case slAbs > 0 && unreal.IsNegative() && unreal.Abs().GreaterThanOrEqual(decimal.NewFromFloat(slAbs)):
			wantClose = true
			reason = fmt.Sprintf("stop_loss_abs projected_net=%s abs>=%.2f", unreal.StringFixed(4), slAbs)
		case protected:
			wantClose = true
			reason = "profit_protection projected_net_bps=" + pnlBPS.StringFixed(2)
		}
		if !wantClose {
			continue
		}
		opened := pos.OpenedAt
		if opened.IsZero() {
			opened = pos.UpdatedAt
		}
		if now.Sub(opened) < a.minHold && !(a.cfg.Risk.StopBypassMinHold && (unreal.IsNegative() || protected)) {
			continue
		}
		closeSide := exchange.SideSell
		if pos.Side != paper.PosLong {
			closeSide = exchange.SideBuy
		}
		a.tradeMu.Lock()
		current, exists := b.engine.Account().Position(sym)
		if !exists || !current.OpenedAt.Equal(pos.OpenedAt) || current.Side != pos.Side {
			a.tradeMu.Unlock()
			continue
		}
		ack, err := b.router.Place(ctx, exchange.OrderRequest{
			Symbol:     sym,
			Side:       closeSide,
			Type:       exchange.OrderTypeMarket,
			Qty:        pos.Qty.String(),
			ReduceOnly: true,
			ClientID:   b.id + "-exit",
		})
		if err != nil {
			a.tradeMu.Unlock()
			var hold *paper.SkipMinHoldError
			if errors.As(err, &hold) {
				continue
			}
			var skip *paper.SkipCloseError
			if errors.As(err, &skip) {
				continue
			}
			a.log.Warn("exit manage failed", "strategy", b.id, "symbol", sym, "err", err)
			continue
		}
		a.orderCount.Add(1)
		a.logTrade(b.id, ack, reason)
		a.notifyLossIfAny(b, sym, ack)
		a.tradeMu.Unlock()
	}
}

func (a *App) usEquityLoop(ctx context.Context) {
	sec := a.cfg.USEquity.PollSec
	if sec <= 0 {
		sec = 60
	}
	// Outside RTH poll slowly so we notice session open without hammering Yahoo.
	idleSec := sec * 5
	if idleSec < 300 {
		idleSec = 300
	}
	a.refreshUSEquity(ctx)
	for {
		wait := time.Duration(sec) * time.Second
		if !usstock.IsRegularSession(time.Now()) {
			wait = time.Duration(idleSec) * time.Second
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
			a.refreshUSEquity(ctx)
		}
	}
}

func (a *App) refreshUSEquity(ctx context.Context) {
	if a.usLead == nil {
		return
	}
	snap, err := a.usLead.Poll(ctx)
	if err != nil {
		a.log.Warn("us_equity lead poll", "err", err)
		return
	}
	for _, b := range a.books {
		if s, ok := b.strat.(strategy.USLeadReceiver); ok {
			s.SetLead(snap)
		}
	}
	if !snap.SessionOpen {
		a.log.Debug("us_equity session closed", "label", snap.SessionLabel, "reason", snap.Reason)
		return
	}
	parts := make([]string, 0, len(snap.Symbols))
	for _, m := range snap.Symbols {
		parts = append(parts, fmt.Sprintf("%s=%+.1fbps@%.2f", m.Symbol, m.ReturnBPS, m.Price))
	}
	a.log.Info("us_equity RTH lead",
		"bias", snap.Bias.String(),
		"avg_bps", fmt.Sprintf("%+.1f", snap.AvgReturnBPS),
		"moves", strings.Join(parts, ","),
		"ema_rel", snap.EMARel,
		"crypto_side", cryptoSideFromBias(snap.Bias),
		"reason", snap.Reason,
	)
}

func cryptoSideFromBias(b usstock.Bias) string {
	switch b {
	case usstock.BiasLong:
		return "long(buy BTC/ETH)"
	case usstock.BiasShort:
		return "short(sell BTC/ETH)"
	default:
		return "flat(idle)"
	}
}

func (a *App) fundingLoop(ctx context.Context) {
	sec := a.cfg.Paper.FundingPollSec
	if sec <= 0 {
		sec = 60
	}
	t := time.NewTicker(time.Duration(sec) * time.Second)
	defer t.Stop()
	a.refreshFunding(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			a.refreshFunding(ctx)
		}
	}
}

func (a *App) refreshFunding(ctx context.Context) {
	if a.fundingCli == nil {
		return
	}
	for _, s := range a.cfg.Symbols {
		sym := exchange.Symbol(s)
		// Skip Gate-only CFD indices (no Binance premiumIndex; DIAUSDT≠Dia crypto).
		if !broker.SupportsSymbol(broker.NameBinance, sym) {
			continue
		}
		idx, err := a.fundingCli.FetchPremiumIndex(ctx, sym)
		if err != nil {
			a.log.Debug("funding fetch", "symbol", sym, "err", err)
			continue
		}
		rate := binance.ParseFundingSigned(idx.LastFundingRate)
		a.fundingMu.Lock()
		a.funding[sym] = rate
		a.fundingMu.Unlock()
		if a.fundingPauseAbs > 0 && binance.ParseFundingAbs(idx.LastFundingRate) >= a.fundingPauseAbs {
			a.log.Info("funding elevated",
				"symbol", sym, "rate", idx.LastFundingRate, "pause_abs", a.fundingPauseAbs)
		}
	}
}

// fundingBlocksOpen pauses counter-funding short-horizon opens when |funding| is extreme.
// Positive funding → longs pay shorts: avoid opening new longs against the funding tide.
// Negative funding → shorts pay longs: avoid opening new shorts.
func (a *App) fundingBlocksOpen(sig strategy.Signal) (bool, string) {
	thresh := a.fundingPauseAbs
	if thresh <= 0 {
		return false, ""
	}
	a.fundingMu.Lock()
	rate, ok := a.funding[sig.Symbol]
	a.fundingMu.Unlock()
	if !ok {
		return false, ""
	}
	abs := rate
	if abs < 0 {
		abs = -abs
	}
	if abs < thresh {
		return false, ""
	}
	// Extreme positive funding: skip new longs (pay funding); prefer short / flat.
	if rate >= thresh && sig.Side == exchange.SideBuy {
		return true, fmt.Sprintf("funding=+%.6f >= %.6f blocks long", rate, thresh)
	}
	// Extreme negative funding: skip new shorts.
	if rate <= -thresh && sig.Side == exchange.SideSell {
		return true, fmt.Sprintf("funding=%.6f <= -%.6f blocks short", rate, thresh)
	}
	return false, ""
}

// logTrade prints a dedicated colored TRADE line (A-share PnL colors) plus a slog breadcrumb,
// and enqueues an optional Telegram summary (non-blocking; no-op when TG disabled).
func (a *App) logTrade(strategyID string, ack exchange.OrderAck, reason string) {
	if a.trial != nil {
		a.trial.filled(ack, reason)
		return
	}
	console.PrintAck(strategyID, ack, os.Stderr)
	a.log.Info("paper fill",
		"strategy", strategyID,
		"action", ack.Message,
		"symbol", ack.Symbol,
		"side", ack.Side,
		"qty", ack.FilledQty,
		"avg", ack.AvgPrice,
		"realized_pnl", ack.RealizedPnL,
		"fee", ack.Fee,
		"reason", reason)
	a.notifyTelegram(strategyID, ack, reason)
}

func (a *App) notifyTelegram(strategyID string, ack exchange.OrderAck, reason string) {
	if a.tg == nil || !a.tg.Enabled() {
		return
	}
	now := time.Now()
	if a.opts.Clock != nil {
		now = a.opts.Clock.Now()
	}
	lev := 0
	for _, b := range a.books {
		if b != nil && b.id == strategyID {
			lev = b.cfg.Leverage
			break
		}
	}
	mode := "PAPER"
	if a.execMode == broker.ModeLive {
		mode = "LIVE"
	}
	hold := a.trackHold(strategyID, ack.Symbol, ack.Message, now)
	a.tg.Notify(notify.FromAck(strategyID, ack, mode, lev, reason, hold, now))
}

func openAtKey(strategyID string, sym exchange.Symbol) string {
	return strategyID + "|" + string(sym)
}

// trackHold records open time on open/increase; returns hold duration on close/reduce.
func (a *App) trackHold(strategyID string, sym exchange.Symbol, action string, now time.Time) time.Duration {
	key := openAtKey(strategyID, sym)
	a.openAtMu.Lock()
	defer a.openAtMu.Unlock()
	if a.openAt == nil {
		a.openAt = make(map[string]time.Time)
	}
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "open":
		a.openAt[key] = now
		return 0
	case "increase":
		if _, ok := a.openAt[key]; !ok {
			a.openAt[key] = now
		}
		return 0
	case "close", "reduce":
		opened, ok := a.openAt[key]
		if !ok {
			if strings.EqualFold(action, "close") {
				a.forgetOpenScore(strategyID, sym)
			}
			return 0
		}
		hold := now.Sub(opened)
		if strings.EqualFold(action, "close") {
			delete(a.openAt, key)
			a.forgetOpenScore(strategyID, sym)
		}
		if hold < 0 {
			return 0
		}
		return hold
	default:
		return 0
	}
}

// reviewGEXSummary builds the readonly GEX fingerprint for day-end / auto-reset evidence.
// Prefers the live gate snapshot; falls back to data/gex/latest.json.
func (a *App) reviewGEXSummary() *review.GEXSummary {
	if a != nil && a.usGEX != nil {
		if snap, ok := a.usGEX.LatestSnapshot(); ok {
			regime := strings.TrimSpace(snap.CommittedRegime)
			if regime == "" {
				regime = a.usGEX.CurrentRegime().String()
			}
			if regime == "" {
				regime = strings.TrimSpace(snap.RegimeHint)
			}
			return &review.GEXSummary{
				Flip:          snap.Flip,
				FlipOK:        snap.FlipOK,
				InFlipBand:    snap.InFlipBand,
				BandHold:      snap.BandHold,
				Sign:          snap.Sign,
				Regime:        regime,
				Spot:          snap.Spot,
				DistToFlipPct: snap.DistToFlipPct,
				At:            snap.At,
				Source:        "live",
			}
		}
	}
	dir := ""
	if a != nil {
		dir = resolvePath(a.cfg.GEX.PersistDir)
	}
	return review.LoadGEXSummary(dir)
}

func (a *App) generateReview(ctx context.Context, day time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if a.trials != nil {
		a.trials.daily(day)
	}
	outDir := resolvePath(a.cfg.Daemon.ReviewsDir)
	notes := a.opts.StrategyNotes
	if strings.TrimSpace(notes) == "" {
		parts := make([]string, 0, len(a.books))
		for _, b := range a.books {
			parts = append(parts, fmt.Sprintf("%s(qty=%s lev=%d)", b.id, b.cfg.Qty, b.cfg.Leverage))
		}
		notes = "strategies=[" + strings.Join(parts, ", ") + "] short-horizon paper HFT (WS mark/aggTrade/1m)"
	}
	paperDir := resolvePath(a.cfg.Daemon.PaperDir)
	// Serialize archive rotation without blocking mark updates during report generation.
	a.archiveMu.RLock()
	defer a.archiveMu.RUnlock()
	res, err := review.Generate(review.Options{
		PaperDir:               paperDir,
		OutDir:                 outDir,
		Date:                   day,
		Loc:                    a.loc,
		DayCut:                 a.cfg.Timezone.DayCut,
		StrategyParameterNotes: notes,
		RunComparisonNotes:     a.opts.CompareNotes,
		Version:                config.Version,
		SignalsDir:             resolvePath(a.cfg.Signals.Dir),
		ConfigHash:             config.ConfigEvidenceHash(a.cfg),
		GEXSummary:             a.reviewGEXSummary(),
		GEXDir:                 resolvePath(a.cfg.GEX.PersistDir),
		StrategyScoresPath:     review.DefaultStrategyScoresPath(paperDir),
	})
	if err != nil {
		return err
	}
	m := res.Report.Metrics
	a.log.Info("review written",
		"day", summary.FormatDate(day, a.loc),
		"fills", m.FillCount,
		"strategies", len(m.ByStrategy),
		"md", res.MDPath,
		"json", res.JSONPath)
	fmt.Printf("review day=%s fills=%d by_strategy=%d wrote %s\n",
		summary.FormatDate(day, a.loc), m.FillCount, len(m.ByStrategy), res.MDPath)
	a.printStrategyScores("review")
	return nil
}

// printStrategyScores logs and prints the persisted per-strategy running scores.
func (a *App) printStrategyScores(contextLabel string) {
	if a == nil || a.scores == nil {
		return
	}
	lines := a.scores.FormatLines()
	joined := strings.Join(lines, " ")
	a.log.Info("strategy scores",
		"context", contextLabel,
		"scores", joined,
	)
	fmt.Printf("strategy_scores context=%s %s\n", contextLabel, joined)
}

// runSmokeAutoTrade exercises one paper round trip per tradable book and
// checks the no-order path for books with only observation symbols.
func (a *App) runSmokeAutoTrade(ctx context.Context, symbols []exchange.Symbol) error {
	if a.execMode != broker.ModePaper {
		return fmt.Errorf("smoke requires PAPER mode")
	}
	wait, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for _, b := range a.books {
		// A Gate-only book cannot smoke-test a Binance-only crypto pair.
		var sym, shadow exchange.Symbol
		for _, s := range symbols {
			if !b.acceptsSymbol(s) || len(broker.ResolveTargets(strings.Split(a.execVenue, ","), b.cfg.VenueAllowlist(), s)) == 0 {
				continue
			}
			if observeOnly(b, s) {
				shadow = s
				continue
			}
			sym = s
			break
		}
		if sym == "" {
			sym = shadow
		}
		if sym == "" {
			return fmt.Errorf("smoke %s: no eligible symbol", b.id)
		}
		var markPrice string
		for markPrice == "" {
			select {
			case <-wait.Done():
				return fmt.Errorf("smoke %s: waiting for %s mark: %w", b.id, sym, wait.Err())
			case <-tick.C:
				if px, ok := a.freshMark(sym, a.nowLocal()); ok {
					markPrice = px.String()
				}
			}
		}
		before := a.orderCount.Load()
		if observeOnly(b, sym) {
			a.applySignals(ctx, b, []strategy.Signal{{Symbol: sym, Side: exchange.SideBuy, Qty: "0.001", Reason: "smoke observe only"}}, nil)
			a.observations.Lock()
			observed := false
			for _, item := range a.observations.pending {
				if item.strategy == b.id && item.symbol == sym {
					observed = true
					break
				}
			}
			a.observations.Unlock()
			if !observed || a.orderCount.Load() != before {
				return fmt.Errorf("smoke %s: expected observation without orders", b.id)
			}
			a.log.Info("smoke observation verified", "strategy", b.id, "symbol", sym)
			continue
		}
		if err := a.smokeBook(ctx, b, sym, markPrice); err != nil {
			return fmt.Errorf("smoke %s: %w", b.id, err)
		}
		// Close residual so smoke prints colored close lines with realized_pnl.
		if err := a.smokeCloseIfOpen(ctx, b, sym); err != nil {
			return fmt.Errorf("smoke close %s: %w", b.id, err)
		}
		if a.orderCount.Load() != before+2 || len(b.engine.Account().Snapshot().Positions) != 0 {
			return fmt.Errorf("smoke %s: expected one complete paper trade", b.id)
		}
	}
	a.log.Info("smoke multi-strategy done",
		"orders", a.orderCount.Load(),
		"books", len(a.books),
		"pool_equity", a.pool.PoolEquity().StringFixed(2))
	return nil
}

func (a *App) smokeCloseIfOpen(ctx context.Context, b *book, sym exchange.Symbol) error {
	pos, ok := b.engine.Account().Position(sym)
	if !ok || pos.Qty.IsZero() {
		return nil
	}
	closeSide := exchange.SideSell
	if pos.Side == paper.PosShort {
		closeSide = exchange.SideBuy
	}
	ack, err := b.router.Place(ctx, exchange.OrderRequest{
		Symbol:     sym,
		Side:       closeSide,
		Type:       exchange.OrderTypeMarket,
		Qty:        pos.Qty.String(),
		ReduceOnly: true,
		ClientID:   b.id + "-smoke-close",
	})
	if err != nil {
		return err
	}
	a.orderCount.Add(1)
	a.logTrade(b.id, ack, "smoke close")
	_ = b.store.WriteLatestEquity(b.engine.Account().Snapshot())
	return nil
}

func (a *App) smokeBook(ctx context.Context, b *book, sym exchange.Symbol, markPrice string) error {
	switch s := b.strat.(type) {
	case *strategy.MACrossover:
		return a.forceCrossoverOrder(ctx, b, s, sym, markPrice)
	case *strategy.TickMomentum:
		return a.forceTickMomentum(ctx, b, s, sym, markPrice)
	case *strategy.MeanReversion:
		return a.forceMeanReversion(ctx, b, s, sym, markPrice)
	case *strategy.RangeBreakout:
		return a.forceRangeBreakout(ctx, b, s, sym, markPrice)
	case *strategy.PolyNews:
		return a.forcePolyNews(ctx, b, s, sym)
	default:
		return a.executeSignal(ctx, b, strategy.Signal{
			Symbol:   sym,
			Side:     exchange.SideBuy,
			Qty:      b.cfg.Qty,
			Leverage: b.cfg.Leverage,
			Reason:   "smoke direct open (" + b.id + ")",
		})
	}
}

func (a *App) forcePolyNews(ctx context.Context, b *book, pn *strategy.PolyNews, sym exchange.Symbol) error {
	dec := steering.Decision{
		Bias:           steering.BiasLong,
		Aligned:        true,
		SizeMultiplier: 1,
		NewsScore:      0.4,
		PolyYesAvg:     0.62,
		Enabled:        map[string]bool{"poly_news": true},
		Weights:        map[string]float64{"poly_news": 1},
		Reasons:        []string{"smoke forced alignment"},
	}
	pn.SetDecision(dec)
	sigs, err := pn.OnMark(ctx, exchange.MarkPrice{Symbol: sym, Price: "1"})
	if err != nil {
		return err
	}
	if len(sigs) == 0 {
		return a.executeSignal(ctx, b, strategy.Signal{
			Symbol: sym, Side: exchange.SideBuy, Qty: b.cfg.Qty, Leverage: b.cfg.Leverage,
			Reason: "smoke direct open (poly_news fallback)",
		})
	}
	// Bypass steering gate (live refresher may still be neutral during smoke).
	for _, sig := range sigs {
		if err := a.executeSignal(ctx, b, sig); err != nil {
			return err
		}
	}
	_ = b.store.WriteLatestEquity(b.engine.Account().Snapshot())
	return nil
}

// runSmokeSignals refreshes news + Polymarket + steering once; falls back to static fixtures if HTTP fails.
func (a *App) runSmokeSignals(ctx context.Context) error {
	if a.signals == nil {
		a.initSignals()
	}
	if a.signals == nil {
		return fmt.Errorf("smoke-signals: signals disabled in config")
	}
	err := a.signals.RefreshOnce(ctx)
	newsItems, markets, dec, ok := a.signals.Snapshot()
	if len(newsItems) == 0 || len(markets) == 0 {
		a.log.Warn("smoke-signals: live fetch incomplete; injecting static fixtures", "err", err)
		a.signals.News = news.StaticProvider{Items: []news.Item{{
			Headline: "Bitcoin surges on ETF inflows (smoke fixture)",
			Score:    0.5, Sentiment: news.Bullish, Provider: "static",
			PublishedAt: time.Now().UTC(),
			Assets:      map[string]news.Sentiment{"BTC": news.Bullish},
		}}}
		a.signals.Poly = polymarket.StaticClient{Markets: []polymarket.Market{{
			ID: "smoke", Title: "Bitcoin above $100k by year end?",
			Slug: "smoke-btc", YesPrice: 0.61, Volume: 1e6, FetchedAt: time.Now().UTC(),
		}}}
		_ = a.signals.RefreshOnce(ctx)
		newsItems, markets, dec, ok = a.signals.Snapshot()
	}
	if !ok {
		return fmt.Errorf("smoke-signals: no steering decision")
	}
	fmt.Printf("smoke-signals OK news=%d markets=%d bias=%s aligned=%v size_mult=%.2f\n",
		len(newsItems), len(markets), dec.Bias, dec.Aligned, dec.SizeMultiplier)
	if a.sigStore != nil {
		fmt.Printf("signals persisted under %s\n", a.sigStore.Dir)
	}
	return nil
}

func (a *App) forceCrossoverOrder(ctx context.Context, b *book, ma *strategy.MACrossover, sym exchange.Symbol, markPrice string) error {
	px, err := decimal.NewFromString(markPrice)
	if err != nil {
		return err
	}
	base := px.InexactFloat64()
	need := b.cfg.SlowPeriod
	if need < 2 {
		need = 20
	}
	seed := make([]float64, 0, need)
	for i := 0; i < need; i++ {
		seed = append(seed, base*(1.04-0.003*float64(i)))
	}
	ma.SeedCloses(sym, seed)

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
		a.log.Warn("smoke: no crossover; direct open", "strategy", b.id)
		return a.executeSignal(ctx, b, strategy.Signal{
			Symbol: sym, Side: exchange.SideBuy, Qty: b.cfg.Qty, Leverage: b.cfg.Leverage,
			Reason: "smoke direct open (crossover fallback)",
		})
	}
	a.applySignals(ctx, b, sigs, nil)
	_ = b.store.WriteLatestEquity(b.engine.Account().Snapshot())
	return nil
}

func (a *App) forceTickMomentum(ctx context.Context, b *book, tm *strategy.TickMomentum, sym exchange.Symbol, markPrice string) error {
	px, err := decimal.NewFromString(markPrice)
	if err != nil {
		return err
	}
	base := px.InexactFloat64()
	w := b.cfg.TickWindow
	if w < 2 {
		w = 20
	}
	seed := make([]float64, w-1)
	for i := range seed {
		seed[i] = base
	}
	tm.SeedTicks(sym, seed)
	sigs, err := tm.OnTick(ctx, exchange.Tick{
		Symbol: sym,
		Price:  fmt.Sprintf("%.8f", base*1.002), // +20 bps vs flat window
		Qty:    "0.001",
	})
	if err != nil {
		return err
	}
	if len(sigs) == 0 {
		return a.executeSignal(ctx, b, strategy.Signal{
			Symbol: sym, Side: exchange.SideBuy, Qty: b.cfg.Qty, Leverage: b.cfg.Leverage,
			Reason: "smoke direct open (tick_momentum fallback)",
		})
	}
	a.applySignals(ctx, b, sigs, nil)
	_ = b.store.WriteLatestEquity(b.engine.Account().Snapshot())
	return nil
}

func (a *App) forceMeanReversion(ctx context.Context, b *book, mr *strategy.MeanReversion, sym exchange.Symbol, markPrice string) error {
	px, err := decimal.NewFromString(markPrice)
	if err != nil {
		return err
	}
	base := px.InexactFloat64()
	w := b.cfg.MarkWindow
	if w < 2 {
		w = 30
	}
	seed := make([]float64, w-1)
	for i := range seed {
		seed[i] = base
	}
	mr.SeedMarks(sym, seed)
	// Stretch high → short fade
	sigs, err := mr.OnMark(ctx, exchange.MarkPrice{
		Symbol: sym,
		Price:  fmt.Sprintf("%.8f", base*1.003),
	})
	if err != nil {
		return err
	}
	if len(sigs) == 0 {
		return a.executeSignal(ctx, b, strategy.Signal{
			Symbol: sym, Side: exchange.SideSell, Qty: b.cfg.Qty, Leverage: b.cfg.Leverage,
			Reason: "smoke direct open (mean_reversion fallback)",
		})
	}
	a.applySignals(ctx, b, sigs, nil)
	_ = b.store.WriteLatestEquity(b.engine.Account().Snapshot())
	return nil
}

func (a *App) forceRangeBreakout(ctx context.Context, b *book, rb *strategy.RangeBreakout, sym exchange.Symbol, markPrice string) error {
	px, err := decimal.NewFromString(markPrice)
	if err != nil {
		return err
	}
	base := px.InexactFloat64()
	n := b.cfg.RangeBars
	if n < 2 {
		n = 15
	}
	highs := make([]float64, n)
	lows := make([]float64, n)
	closes := make([]float64, n)
	for i := 0; i < n; i++ {
		highs[i] = base * 1.001
		lows[i] = base * 0.999
		closes[i] = base
	}
	rb.SeedBars(sym, highs, lows, closes)
	sigs, err := rb.OnKline(ctx, exchange.Kline{
		Symbol:   sym,
		Interval: exchange.Interval1m,
		High:     fmt.Sprintf("%.8f", base*1.01),
		Low:      fmt.Sprintf("%.8f", base),
		Close:    fmt.Sprintf("%.8f", base*1.008),
		Closed:   true,
	})
	if err != nil {
		return err
	}
	if len(sigs) == 0 {
		return a.executeSignal(ctx, b, strategy.Signal{
			Symbol: sym, Side: exchange.SideBuy, Qty: b.cfg.Qty, Leverage: b.cfg.Leverage,
			Reason: "smoke direct open (range_breakout fallback)",
		})
	}
	a.applySignals(ctx, b, sigs, nil)
	_ = b.store.WriteLatestEquity(b.engine.Account().Snapshot())
	return nil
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
