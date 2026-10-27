package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"ai-trade/internal/config"
	"ai-trade/internal/console"
	"ai-trade/internal/daemon"
)

func main() {
	configPath := flag.String("config", "configs/default.yaml", "path to YAML config")
	duration := flag.Duration("duration", 0, "optional run duration (0 = until Ctrl+C)")
	reviewNow := flag.Bool("review-now", false, "generate previous calendar day's review immediately, then keep running")
	smokeSchedule := flag.Bool("smoke-schedule", false, "fire review scheduler once for yesterday and exit (no wait until 01:00)")
	smoke := flag.Bool("smoke", false, "wait for live mark, force one strategy→paper order, write review-now, then exit")
	smokeSignals := flag.Bool("smoke-signals", false, "refresh news+Polymarket+steering once (static fallback if HTTP fails) and exit")
	smokeChart := flag.Bool("smoke-chart", false, "render last completed 2h wall-clock 5m chart window (or -window) once and exit")
	chartWindow := flag.String("window", "", "optional chart window start for -smoke-chart (e.g. 2026-10-27T15:00 or 20261027-1500); end = start+render_every")
	strategyNotes := flag.String("strategy-notes", "", "optional review strategy-parameter notes")
	compareNotes := flag.String("compare-notes", "", "optional review run-comparison notes")
	flag.Parse()

	console.EnableANSI() // Windows VT; plain text when not a TTY

	cfgPath := resolvePath(*configPath)
	cfg := config.LoadOrDefault(cfgPath)

	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(log)

	opts := daemon.Options{
		Config:         cfg,
		ConfigPath:     cfgPath,
		Log:            log,
		Duration:       *duration,
		ReviewNow:      *reviewNow || *smoke,
		SmokeSchedule:  *smokeSchedule,
		SmokeAutoTrade: *smoke,
		SmokeSignals:   *smokeSignals,
		SmokeChart:     *smokeChart,
		ChartWindow:    *chartWindow,
		StrategyNotes:  *strategyNotes,
		CompareNotes:   *compareNotes,
	}

	app, err := daemon.New(opts)
	if err != nil {
		log.Error("init", "err", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := app.Run(ctx); err != nil && ctx.Err() == nil {
		log.Error("daemon failed", "err", err)
		os.Exit(1)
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
