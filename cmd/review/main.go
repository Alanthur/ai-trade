package main

import (
	"flag"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ai-trade/internal/config"
	"ai-trade/internal/exchange"
	"ai-trade/internal/paper"
	"ai-trade/internal/review"
	"ai-trade/internal/risk"
	"ai-trade/internal/summary"

	"github.com/shopspring/decimal"
)

func main() {
	configPath := flag.String("config", "configs/default.yaml", "path to YAML config")
	paperDir := flag.String("paper", "data/paper", "paper fills/equity JSONL directory")
	outDir := flag.String("out", "data/reviews", "directory for review artifacts")
	dateStr := flag.String("date", "", "calendar day YYYY-MM-DD in day-cut TZ (default: today local)")
	notesPath := flag.String("notes", "", "optional markdown/text file appended as replay notes")
	strategyNotes := flag.String("strategy-notes", "", "optional text for strategy-parameter placeholder section")
	compareNotes := flag.String("compare-notes", "", "optional text for run-comparison placeholder section")
	smoke := flag.Bool("smoke", false, "if no fills for the day, synthesize sample paper fills then report")
	flag.Parse()

	fmt.Println("note: prefer go run ./cmd/aitrade (-review-now) as the primary daemon; review is a debug wrapper")

	cfg := config.LoadOrDefault(resolvePath(*configPath))
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(log)

	loc, err := summary.ResolveLocation(cfg.Timezone.DayCut)
	if err != nil {
		log.Error("timezone", "err", err)
		os.Exit(1)
	}

	day := time.Now().In(loc)
	if strings.TrimSpace(*dateStr) != "" {
		day, err = summary.ParseDate(*dateStr, loc)
		if err != nil {
			log.Error("date", "err", err)
			os.Exit(1)
		}
	}

	pDir := resolvePath(*paperDir)
	oDir := resolvePath(*outDir)

	if *smoke {
		if err := ensureSmokeData(pDir, day, loc, cfg); err != nil {
			log.Error("smoke seed", "err", err)
			os.Exit(1)
		}
	}

	replayNotes := ""
	if *notesPath != "" {
		b, err := os.ReadFile(resolvePath(*notesPath))
		if err != nil {
			log.Error("notes", "err", err)
			os.Exit(1)
		}
		replayNotes = string(b)
	}

	fmt.Printf("ai-trade review %s\n", config.Version)
	fmt.Printf("day=%s tz=%s paper=%s out=%s\n",
		summary.FormatDate(day, loc), cfg.Timezone.DayCut, pDir, oDir)

	gexDir := resolvePath(cfg.GEX.PersistDir)
	if strings.TrimSpace(gexDir) == "" {
		gexDir = resolvePath("data/gex")
	}
	res, err := review.Generate(review.Options{
		PaperDir:               pDir,
		OutDir:                 oDir,
		Date:                   day,
		Loc:                    loc,
		DayCut:                 cfg.Timezone.DayCut,
		ReplayNotes:            replayNotes,
		StrategyParameterNotes: *strategyNotes,
		RunComparisonNotes:     *compareNotes,
		Version:                config.Version,
		ConfigHash:             config.ConfigEvidenceHash(cfg),
		GEXDir:                 gexDir,
		StrategyScoresPath:     review.DefaultStrategyScoresPath(pDir),
	})
	if err != nil {
		log.Error("generate", "err", err)
		os.Exit(1)
	}

	m := res.Report.Metrics
	fmt.Printf("fills=%d closed=%d win_rate=%s realized=%s fees=%s max_dd=%s%%\n",
		m.FillCount, m.ClosedTradeCount, m.WinRate, m.RealizedPnL, m.TotalFees, m.MaxDrawdownPct)
	fmt.Printf("wrote %s\n", res.MDPath)
	fmt.Printf("wrote %s\n", res.JSONPath)
	if *smoke {
		fmt.Println("smoke OK")
	}
}

// ensureSmokeData uses existing paper JSONL if the day already has fills;
// otherwise runs a deterministic in-memory open/close into paperDir.
func ensureSmokeData(paperDir string, day time.Time, loc *time.Location, cfg config.Root) error {
	fillsPath := paper.DefaultFillsPath(paperDir)
	existing, err := paper.LoadFills(fillsPath)
	if err != nil {
		return err
	}
	start, end := summary.DayWindow(day, loc)
	for _, f := range existing {
		if !f.Time.Before(start) && f.Time.Before(end) {
			slog.Info("smoke using existing fills", "path", fillsPath)
			return nil
		}
	}

	slog.Info("smoke synthesizing sample fills", "dir", paperDir)
	if err := os.MkdirAll(paperDir, 0o755); err != nil {
		return err
	}
	store, err := paper.NewJSONStore(paperDir)
	if err != nil {
		return err
	}

	marks := paper.NewMapMarks()
	marks.Set("BTCUSDT", decimal.NewFromInt(100000))
	guard := risk.NewGuard(risk.Config{
		MaxDrawdownPct:  decimal.NewFromFloat(cfg.Risk.MaxDrawdownPct),
		MaxLeverage:     cfg.Paper.MaxLeverage,
		WarnDrawdownPct: decimal.NewFromFloat(cfg.Risk.WarnDrawdownPct),
	})

	// Fixed clock near midday of the target local day so fills fall in the window.
	y, mo, d := day.In(loc).Date()
	clock := &fixedClock{t: time.Date(y, mo, d, 12, 0, 0, 0, loc)}

	eng := paper.NewEngine(paper.EngineConfig{
		InitialEquity: decimal.NewFromFloat(cfg.Paper.InitialEquityUSDT),
		Fees: paper.FeeConfig{
			TakerRate:   decimal.NewFromFloat(cfg.Paper.TakerFeeRate),
			SlippageBPS: decimal.NewFromFloat(cfg.Paper.SlippageBPS),
		},
		Marks:       marks,
		Risk:        guard,
		Store:       store,
		Clock:       clock,
		MaxLeverage: cfg.Paper.MaxLeverage,
		// Smoke seed uses tiny qty/move; disable min-PnL gates for synthetic fills only.
		MinCloseAbsPnLUSDT:   decimal.Zero,
		MinOpenTargetPnLUSDT: decimal.Zero,
	})

	if _, err := eng.Place(exchange.OrderRequest{
		Symbol:   "BTCUSDT",
		Side:     exchange.SideBuy,
		Type:     exchange.OrderTypeMarket,
		Qty:      "0.001",
		Leverage: 5,
		ClientID: "review-smoke-open",
	}); err != nil {
		return fmt.Errorf("smoke open: %w", err)
	}

	marks.Set("BTCUSDT", decimal.NewFromInt(100500))
	eng.UpdateMark("BTCUSDT", decimal.NewFromInt(100500))
	clock.t = clock.t.Add(time.Minute)

	if _, err := eng.Place(exchange.OrderRequest{
		Symbol:     "BTCUSDT",
		Side:       exchange.SideSell,
		Type:       exchange.OrderTypeMarket,
		Qty:        "0.001",
		ReduceOnly: true,
		ClientID:   "review-smoke-close",
	}); err != nil {
		return fmt.Errorf("smoke close: %w", err)
	}

	_ = store.WriteLatestEquity(eng.Account().Snapshot())
	return nil
}

type fixedClock struct{ t time.Time }

func (c *fixedClock) Now() time.Time { return c.t }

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
