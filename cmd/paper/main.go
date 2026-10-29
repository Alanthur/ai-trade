package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"ai-trade/internal/config"
	"ai-trade/internal/console"
	"ai-trade/internal/exchange"
	"ai-trade/internal/exchange/binance"
	"ai-trade/internal/market"
	"ai-trade/internal/paper"
	"ai-trade/internal/risk"
	"ai-trade/internal/strategy"

	"github.com/shopspring/decimal"
)

func main() {
	configPath := flag.String("config", "configs/default.yaml", "path to YAML config")
	quotesPath := flag.String("quotes", "data/latest_quotes.json", "quote cache JSON (used with -from-cache)")
	dataDir := flag.String("data", "data/paper", "directory for fills/equity JSONL")
	fromCache := flag.Bool("from-cache", false, "price from quotes JSON instead of live WS")
	smoke := flag.Bool("smoke", false, "open then close a tiny paper position and exit")
	symbol := flag.String("symbol", "BTCUSDT", "symbol for demo/smoke (BTCUSDT or ETHUSDT)")
	side := flag.String("side", "buy", "open side: buy (long) or sell (short)")
	qty := flag.String("qty", "0.001", "order quantity")
	leverage := flag.Int("leverage", 5, "leverage for open")
	closeOnly := flag.Bool("close", false, "close/reduce existing position (requires mark)")
	wait := flag.Duration("wait-mark", 30*time.Second, "max time to wait for first mark")
	duration := flag.Duration("duration", 0, "keep running after action (0 = exit after smoke/order)")
	flag.Parse()

	console.EnableANSI()
	fmt.Println("note: prefer go run ./cmd/aitrade as the primary daemon; paper is a debug wrapper")

	cfgPath := resolvePath(*configPath)
	cfg := config.LoadOrDefault(cfgPath)

	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(log)

	sym := exchange.Symbol(strings.ToUpper(strings.TrimSpace(*symbol)))
	store, err := paper.NewJSONStore(resolvePath(*dataDir))
	if err != nil {
		log.Error("paper store", "err", err)
		os.Exit(1)
	}

	guard := risk.NewGuard(risk.Config{
		MaxDrawdownPct:  decimal.NewFromFloat(cfg.Risk.MaxDrawdownPct),
		MaxLeverage:     cfg.Paper.MaxLeverage,
		WarnDrawdownPct: decimal.NewFromFloat(cfg.Risk.WarnDrawdownPct),
	})

	cache := market.NewCache()
	marks := paper.CacheMarks{Cache: cache}

	minClose := decimal.NewFromFloat(cfg.Paper.CloseAbsPnLFloor())
	minOpen := decimal.NewFromFloat(cfg.Paper.OpenTargetPnL())
	minEdge := decimal.NewFromFloat(cfg.Paper.EdgeBPS())
	minHold := cfg.Paper.MinHoldDuration()
	stopBPS := decimal.NewFromFloat(cfg.Paper.StopLossBPSFloor())
	tpBPS := decimal.NewFromFloat(cfg.Paper.TakeProfitBPSFloor())
	if *smoke {
		// Tiny smoke open/close would otherwise be blocked; disable gates for this run only.
		minClose = decimal.Zero
		minOpen = decimal.Zero
		minHold = 0
		stopBPS = decimal.Zero
		tpBPS = decimal.Zero
		log.Info("smoke: economic gates disabled (min_close/min_hold/min_open_target = 0)")
	}

	engine := paper.NewEngine(paper.EngineConfig{
		InitialEquity: decimal.NewFromFloat(cfg.Paper.InitialEquityUSDT),
		Fees: paper.FeeConfig{
			TakerRate:   decimal.NewFromFloat(cfg.Paper.TakerFeeRate),
			SlippageBPS: decimal.NewFromFloat(cfg.Paper.SlippageBPS),
		},
		Marks:                marks,
		Risk:                 guard,
		Store:                store,
		MaxLeverage:          cfg.Paper.MaxLeverage,
		MinCloseAbsPnLUSDT:   minClose,
		StopLossBPS:          stopBPS,
		TakeProfitBPS:        tpBPS,
		StopLossAbsPnLUSDT:   decimal.NewFromFloat(cfg.Paper.StopLossFloor()),
		TakeProfitAbsPnLUSDT: decimal.NewFromFloat(cfg.Paper.TakeProfitFloor()),
		MinHold:              minHold,
		MinOpenTargetPnLUSDT: minOpen,
		MinEdgeBPS:           minEdge,
		Log:                  log,
	})
	router := paper.NewRouter(engine)
	_ = strategy.Manual{} // replaceable placeholder; CLI drives orders in Phase 1

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	fmt.Printf("ai-trade paper %s\n", config.Version)
	fmt.Printf("equity=%.0f USDT max_lev=%dx max_dd=%.0f%% fees=taker %.4f%% slip=%.0f bps data=%s\n",
		cfg.Paper.InitialEquityUSDT, cfg.Paper.MaxLeverage, cfg.Risk.MaxDrawdownPct,
		cfg.Paper.TakerFeeRate*100, cfg.Paper.SlippageBPS, store.Dir())

	if *fromCache {
		if err := loadCache(cache, resolvePath(*quotesPath)); err != nil {
			log.Error("load quote cache", "err", err)
			os.Exit(1)
		}
		if m, ok := cache.Mark(sym); ok {
			if d, err := decimal.NewFromString(m.Price); err == nil {
				engine.UpdateMark(sym, d)
			}
			log.Info("mark from cache", "symbol", sym, "price", m.Price)
		}
	} else {
		feed := binance.NewFeed(binance.Config{Market: cfg.Market.ID, Logger: log})
		defer feed.Close()
		if err := waitLiveMark(ctx, feed, engine, cache, sym, *wait); err != nil {
			log.Error("wait mark", "err", err)
			os.Exit(1)
		}
	}

	openSide := exchange.Side(strings.ToLower(*side))
	if openSide != exchange.SideBuy && openSide != exchange.SideSell {
		log.Error("invalid side", "side", *side)
		os.Exit(1)
	}

	switch {
	case *smoke:
		if err := runSmoke(ctx, router, engine, store, sym, openSide, *qty, *leverage); err != nil {
			log.Error("smoke failed", "err", err)
			os.Exit(1)
		}
	case *closeOnly:
		if err := placeClose(ctx, router, engine, store, sym, *qty); err != nil {
			log.Error("close failed", "err", err)
			os.Exit(1)
		}
	default:
		// Single demo open (then optional hold).
		ack, err := router.Place(ctx, exchange.OrderRequest{
			Symbol:   sym,
			Side:     openSide,
			Type:     exchange.OrderTypeMarket,
			Qty:      *qty,
			Leverage: *leverage,
			ClientID: "demo-open",
		})
		if err != nil {
			log.Error("open failed", "err", err)
			os.Exit(1)
		}
		log.Info("opened", "order", ack.OrderID, "qty", ack.FilledQty, "avg", ack.AvgPrice, "action", ack.Message)
		printSnap(engine, store)
	}

	if *duration > 0 {
		log.Info("holding", "duration", duration.String())
		select {
		case <-ctx.Done():
		case <-time.After(*duration):
		}
		printSnap(engine, store)
	}
}

func runSmoke(ctx context.Context, router *paper.Router, engine *paper.Engine, store *paper.JSONStore, sym exchange.Symbol, side exchange.Side, qty string, lev int) error {
	ack, err := router.Place(ctx, exchange.OrderRequest{
		Symbol:   sym,
		Side:     side,
		Type:     exchange.OrderTypeMarket,
		Qty:      qty,
		Leverage: lev,
		ClientID: "smoke-open",
	})
	if err != nil {
		return fmt.Errorf("open: %w", err)
	}
	console.PrintAck("manual", ack, os.Stderr)
	printSnap(engine, store)

	// Brief pause so a newer mark can arrive if live feed is still updating.
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(2 * time.Second):
	}

	closeSide := exchange.SideSell
	if side == exchange.SideSell {
		closeSide = exchange.SideBuy
	}
	ack2, err := router.Place(ctx, exchange.OrderRequest{
		Symbol:     sym,
		Side:       closeSide,
		Type:       exchange.OrderTypeMarket,
		Qty:        qty,
		ReduceOnly: true,
		ClientID:   "smoke-close",
	})
	if err != nil {
		return fmt.Errorf("close: %w", err)
	}
	console.PrintAck("manual", ack2, os.Stderr)
	printSnap(engine, store)
	fmt.Println("smoke OK")
	return nil
}

func placeClose(ctx context.Context, router *paper.Router, engine *paper.Engine, store *paper.JSONStore, sym exchange.Symbol, qty string) error {
	pos, ok := engine.Account().Position(sym)
	if !ok {
		return fmt.Errorf("no position on %s", sym)
	}
	closeSide := exchange.SideSell
	if pos.Side == paper.PosShort {
		closeSide = exchange.SideBuy
	}
	q := qty
	if q == "" || q == "0" {
		q = pos.Qty.String()
	}
	ack, err := router.Place(ctx, exchange.OrderRequest{
		Symbol:     sym,
		Side:       closeSide,
		Type:       exchange.OrderTypeMarket,
		Qty:        q,
		ReduceOnly: true,
		ClientID:   "demo-close",
	})
	if err != nil {
		return err
	}
	fmt.Printf("CLOSED %s qty=%s avg=%s id=%s\n", sym, ack.FilledQty, ack.AvgPrice, ack.OrderID)
	printSnap(engine, store)
	return nil
}

func waitLiveMark(ctx context.Context, feed *binance.Feed, engine *paper.Engine, cache *market.Cache, sym exchange.Symbol, timeout time.Duration) error {
	out := make(chan exchange.MarkPrice, 64)
	go func() {
		symbols := []exchange.Symbol{"BTCUSDT", "ETHUSDT"}
		if err := feed.SubscribeMarkPrice(ctx, symbols, out); err != nil && ctx.Err() == nil {
			slog.Warn("mark subscribe ended", "err", err)
		}
	}()

	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case m := <-out:
				cache.UpdateMark(m)
				if d, err := decimal.NewFromString(m.Price); err == nil {
					engine.UpdateMark(m.Symbol, d)
				}
			}
		}
	}()

	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return fmt.Errorf("timeout waiting for mark on %s", sym)
		case <-tick.C:
			if m, ok := cache.Mark(sym); ok && m.Price != "" {
				slog.Info("live mark", "symbol", m.Symbol, "price", m.Price)
				return nil
			}
		}
	}
}

func loadCache(cache *market.Cache, path string) error {
	fs := market.NewFileStore(path)
	snap, _, err := fs.ReadSnapshot()
	if err != nil {
		return err
	}
	if len(snap.Marks) == 0 {
		return fmt.Errorf("no marks in %s (run ingest first or use live feed)", path)
	}
	for _, m := range snap.Marks {
		cache.UpdateMark(m)
	}
	return nil
}

func printSnap(engine *paper.Engine, store *paper.JSONStore) {
	snap := engine.Account().Snapshot()
	_ = store.WriteLatestEquity(snap)
	b, _ := json.MarshalIndent(snap, "", "  ")
	fmt.Println(string(b))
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
