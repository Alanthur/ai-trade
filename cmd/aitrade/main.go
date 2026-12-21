package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"ai-trade/internal/config"
	"ai-trade/internal/console"
	"ai-trade/internal/daemon"
	"ai-trade/internal/logging"
	"ai-trade/internal/summary"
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
	cfg, err := config.Load(cfgPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "config:", err)
		os.Exit(1)
	}

	// Single-instance guard: refuse a second -config daemon (pidfile under data/).
	// start-aitrade.ps1 stops old processes first; this catches script-bypass direct starts.
	daemonLock, lockErr := daemon.AcquireDaemonLock("data", cfgPath)
	if lockErr != nil {
		fmt.Fprintf(os.Stderr, "daemon lock: %v\n", lockErr)
		os.Exit(1)
	}
	defer daemonLock.Release()

	loc, locErr := summary.ResolveLocation(cfg.Timezone.DayCut)
	if locErr != nil {
		fmt.Fprintf(os.Stderr, "timezone: %v\n", locErr)
		os.Exit(1)
	}
	daily, err := logging.OpenDaily("data", logging.DefaultPrefix, loc, logging.DefaultRetainDays)
	if err != nil {
		fmt.Fprintf(os.Stderr, "daily log: %v\n", err)
		os.Exit(1)
	}
	defer daily.Close()
	restoreStd, err := logging.TeeStdStreams(daily)
	if err != nil {
		fmt.Fprintf(os.Stderr, "tee std: %v\n", err)
		os.Exit(1)
	}
	defer restoreStd()

	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(log)
	log.Info("daily log ready", "path", daily.Path(), "retain_days", logging.DefaultRetainDays, "tz", loc.String())
	log.Info("daemon lock acquired", "path", "data/aitrade.daemon.lock", "pid", os.Getpid(), "version", config.Version)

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

	// Central signal handling: Ctrl+C / SIGINT / SIGTERM; Windows console close via RegisterConsoleClose.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	daemon.RegisterConsoleClose(stop)

	errCh := make(chan error, 1)
	go func() {
		errCh <- app.Run(ctx)
	}()

	var runErr error
	select {
	case runErr = <-errCh:
	case <-ctx.Done():
		// Signal received: allow Run to finish cleanup, then force-exit if stuck.
		select {
		case runErr = <-errCh:
		case <-time.After(daemon.ShutdownTimeout + 2*time.Second):
			log.Error("shutdown timeout; forcing exit", "timeout", daemon.ShutdownTimeout.String())
			fmt.Println("shutdown timeout: forcing exit")
			os.Exit(1)
		}
	}

	if runErr != nil && ctx.Err() == nil && !errors.Is(runErr, context.Canceled) {
		log.Error("daemon failed", "err", runErr)
		os.Exit(1)
	}

	if ctx.Err() != nil {
		log.Info("程序成功退出")
		fmt.Println("shutdown complete: program exited successfully")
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
