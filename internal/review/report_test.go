package review

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"ai-trade/internal/exchange"
	"ai-trade/internal/paper"
)

func TestGenerateWritesArtifacts(t *testing.T) {
	dir := t.TempDir()
	paperDir := filepath.Join(dir, "paper")
	outDir := filepath.Join(dir, "reviews")
	store, err := paper.NewJSONStore(paperDir)
	if err != nil {
		t.Fatal(err)
	}

	loc := time.FixedZone("CST", 8*3600)
	day := time.Date(2026, 10, 26, 12, 0, 0, 0, loc)
	fill := paper.Fill{
		ID: "t1", StrategyID: "ma_crossover", Symbol: "BTCUSDT", Side: exchange.SideSell, Action: "close",
		Qty: "0.001", Price: "100", Fee: "0.01", Slippage: "0.01",
		Realized: "1.00", Time: day,
	}
	if err := store.AppendFill(fill); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendEquity(paper.Snapshot{
		Equity: "501", Balance: "501", Positions: nil,
	}); err != nil {
		t.Fatal(err)
	}

	res, err := Generate(Options{
		PaperDir: paperDir,
		OutDir:   outDir,
		Date:     day,
		Loc:      loc,
		DayCut:   "local",
		Version:  "test",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(res.MDPath); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(res.JSONPath); err != nil {
		t.Fatal(err)
	}
	if res.Report.Metrics.WinRate != "1.0000" {
		t.Fatalf("win_rate=%s", res.Report.Metrics.WinRate)
	}
}
