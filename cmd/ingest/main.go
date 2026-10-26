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
	"sync/atomic"
	"syscall"
	"time"

	"ai-trade/internal/config"
	"ai-trade/internal/exchange"
	"ai-trade/internal/exchange/binance"
	"ai-trade/internal/market"
)

func main() {
	configPath := flag.String("config", "configs/default.yaml", "path to YAML config")
	quotesPath := flag.String("quotes", "data/latest_quotes.json", "path to write latest quotes JSON")
	aggTrade := flag.Bool("agg-trade", true, "also subscribe to aggTrade ticks")
	interval := flag.String("kline", "1m", "kline interval (1m or 5m)")
	duration := flag.Duration("duration", 0, "optional run duration (0 = until Ctrl+C)")
	flag.Parse()

	fmt.Println("note: prefer go run ./cmd/aitrade as the primary daemon; ingest is a debug wrapper")

	cfgPath := resolvePath(*configPath)
	cfg := config.LoadOrDefault(cfgPath)

	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(log)

	symbols := binance.ParseSymbols(cfg.Symbols)
	if len(symbols) == 0 {
		log.Error("no symbols configured")
		os.Exit(1)
	}

	feed := binance.NewFeed(binance.Config{
		Market: cfg.Market.ID,
		Logger: log,
	})
	defer feed.Close()

	cache := market.NewCache()
	store := market.NewFileStore(resolvePath(*quotesPath))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *duration > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, *duration)
		defer cancel()
	}

	fmt.Printf("ai-trade ingest %s\n", config.Version)
	fmt.Printf("market=%s testnet=%v symbols=%s kline=%s quotes=%s\n",
		feed.Market(), feed.UseTestnet(), joinSymbols(symbols), *interval, store.Path())

	marks := make(chan exchange.MarkPrice, 256)
	klines := make(chan exchange.Kline, 256)
	ticks := make(chan exchange.Tick, 1024)

	var markCount, klineCount, tickCount atomic.Int64

	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := store.WriteSnapshot(cache.Snapshot()); err != nil {
					log.Warn("persist quotes", "err", err)
				}
			}
		}
	}()

	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case m := <-marks:
				cache.UpdateMark(m)
				n := markCount.Add(1)
				if n <= 4 || n%50 == 0 {
					log.Info("mark", "symbol", m.Symbol, "price", m.Price, "n", n)
				}
			}
		}
	}()

	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case k := <-klines:
				cache.UpdateKline(k)
				n := klineCount.Add(1)
				if n <= 4 || (k.Closed && n%10 == 0) {
					log.Info("kline",
						"symbol", k.Symbol, "interval", k.Interval,
						"close", k.Close, "closed", k.Closed, "n", n)
				}
			}
		}
	}()

	if *aggTrade {
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case t := <-ticks:
					cache.UpdateTick(t)
					n := tickCount.Add(1)
					if n <= 2 || n%200 == 0 {
						log.Info("aggTrade", "symbol", t.Symbol, "price", t.Price, "qty", t.Qty, "n", n)
					}
				}
			}
		}()
	}

	errCh := make(chan error, 3)

	go func() {
		err := feed.SubscribeMarkPrice(ctx, symbols, marks)
		if err != nil && ctx.Err() == nil {
			errCh <- fmt.Errorf("markPrice: %w", err)
		}
	}()

	go func() {
		err := feed.SubscribeKline(ctx, symbols, exchange.KlineInterval(*interval), klines)
		if err != nil && ctx.Err() == nil {
			errCh <- fmt.Errorf("kline: %w", err)
		}
	}()

	if *aggTrade {
		go func() {
			err := feed.SubscribeTick(ctx, symbols, ticks)
			if err != nil && ctx.Err() == nil {
				errCh <- fmt.Errorf("aggTrade: %w", err)
			}
		}()
	}

	select {
	case <-ctx.Done():
		_ = store.WriteSnapshot(cache.Snapshot())
		log.Info("ingest stopped",
			"marks", markCount.Load(),
			"klines", klineCount.Load(),
			"ticks", tickCount.Load(),
			"reason", ctx.Err())
	case err := <-errCh:
		log.Error("ingest failed", "err", err)
		os.Exit(1)
	}
}

func joinSymbols(symbols []exchange.Symbol) string {
	parts := make([]string, len(symbols))
	for i, s := range symbols {
		parts[i] = string(s)
	}
	return strings.Join(parts, ",")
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
