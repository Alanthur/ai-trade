package main

import (
	"context"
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
	"ai-trade/internal/exchange"
	"ai-trade/internal/exchange/binance"
	"ai-trade/internal/market"
)

func main() {
	configPath := flag.String("config", "configs/default.yaml", "path to YAML config")
	quotesPath := flag.String("quotes", "data/latest_quotes.json", "path to latest quotes JSON (written by ingest)")
	live := flag.Bool("live", false, "subscribe to Binance WS directly instead of reading quotes file")
	refresh := flag.Duration("refresh", time.Second, "refresh interval when reading quotes file")
	once := flag.Bool("once", false, "print one snapshot and exit")
	flag.Parse()

	fmt.Println("note: prefer go run ./cmd/aitrade as the primary daemon; viewer is a debug wrapper")

	cfgPath := resolvePath(*configPath)
	cfg := config.LoadOrDefault(cfgPath)

	fmt.Printf("ai-trade viewer %s\n", config.Version)
	fmt.Printf("config:   %s\n", cfgPath)
	fmt.Printf("market:   %s\n", cfg.Market.ID)
	fmt.Printf("symbols:  %s\n", strings.Join(cfg.Symbols, ", "))
	fmt.Printf("equity:   %.0f USDT  leverage≤%dx  drawdown≤%.0f%%  day_cut=%s\n",
		cfg.Paper.InitialEquityUSDT, cfg.Paper.MaxLeverage, cfg.Risk.MaxDrawdownPct, cfg.Timezone.DayCut)

	if *live {
		runLive(cfg, *once)
		return
	}
	runFromFile(resolvePath(*quotesPath), cfg.Symbols, *refresh, *once)
}

func runFromFile(path string, symbols []string, refresh time.Duration, once bool) {
	store := market.NewFileStore(path)
	fmt.Printf("source:   quotes file %s (start ingest if empty)\n", store.Path())
	fmt.Println(strings.Repeat("-", 56))

	printFile := func() bool {
		snap, updated, err := store.ReadSnapshot()
		if err != nil {
			fmt.Printf("read error: %v\n", err)
			return false
		}
		if updated.IsZero() && len(snap.Marks) == 0 {
			fmt.Printf("[%s] waiting for ingest… (no %s yet)\n",
				time.Now().Format("15:04:05"), path)
			return false
		}
		printSnapshot(symbols, snap, updated)
		return len(snap.Marks) > 0
	}

	if once {
		ok := printFile()
		if !ok {
			os.Exit(2)
		}
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ticker := time.NewTicker(refresh)
	defer ticker.Stop()
	printFile()
	for {
		select {
		case <-ctx.Done():
			fmt.Println("viewer stopped")
			return
		case <-ticker.C:
			printFile()
		}
	}
}

func runLive(cfg config.Root, once bool) {
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	feed := binance.NewFeed(binance.Config{Market: cfg.Market.ID, Logger: log})
	defer feed.Close()

	symbols := binance.ParseSymbols(cfg.Symbols)
	fmt.Printf("source:   live WS (testnet=%v)\n", feed.UseTestnet())
	fmt.Println(strings.Repeat("-", 56))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if once {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
	}

	cache := market.NewCache()
	marks := make(chan exchange.MarkPrice, 64)
	got := make(chan struct{}, 1)

	go func() {
		_ = feed.SubscribeMarkPrice(ctx, symbols, marks)
	}()

	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case m := <-marks:
				cache.UpdateMark(m)
				select {
				case got <- struct{}{}:
				default:
				}
			}
		}
	}()

	if once {
		select {
		case <-got:
			printSnapshot(cfg.Symbols, cache.Snapshot(), time.Now())
		case <-ctx.Done():
			fmt.Println("timeout waiting for live marks (network blocked?)")
			os.Exit(2)
		}
		return
	}

	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			fmt.Println("viewer stopped")
			return
		case <-ticker.C:
			printSnapshot(cfg.Symbols, cache.Snapshot(), time.Now())
		}
	}
}

func printSnapshot(symbols []string, snap market.Snapshot, updated time.Time) {
	ts := time.Now().Format("15:04:05")
	age := ""
	if !updated.IsZero() {
		age = fmt.Sprintf(" file_age=%s", time.Since(updated).Round(time.Millisecond))
	}
	fmt.Printf("[%s]%s\n", ts, age)
	for _, s := range symbols {
		sym := exchange.Symbol(strings.ToUpper(s))
		if m, ok := snap.Marks[sym]; ok {
			evt := ""
			if !m.EventTime.IsZero() {
				evt = fmt.Sprintf("  evt=%s", m.EventTime.Local().Format("15:04:05"))
			}
			fmt.Printf("  %-8s mark=%s%s\n", sym, m.Price, evt)
		} else {
			fmt.Printf("  %-8s mark=—\n", sym)
		}
		for _, iv := range []exchange.KlineInterval{exchange.Interval1m, exchange.Interval5m} {
			key := string(sym) + "|" + string(iv)
			if k, ok := snap.Klines[key]; ok {
				fmt.Printf("           %s close=%s closed=%v\n", iv, k.Close, k.Closed)
			}
		}
	}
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
