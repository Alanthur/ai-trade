package review

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ai-trade/internal/exchange"
	"ai-trade/internal/paper"
)

func TestGenerateIncludesEvidence(t *testing.T) {
	dir := t.TempDir()
	paperDir := filepath.Join(dir, "paper")
	outDir := filepath.Join(dir, "reviews")
	gexDir := filepath.Join(dir, "gex")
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

	gexPayload := []byte(`{
  "At": "2026-10-26T16:00:00Z",
  "Sign": 1,
  "RegimeHint": "ranging",
  "Spot": 680.5,
  "Flip": 675.0,
  "FlipOK": true,
  "DistToFlipPct": 0.81,
  "InFlipBand": false,
  "BandHold": true,
  "CommittedRegime": "ranging"
}`)
	if err := os.MkdirAll(gexDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gexDir, "latest.json"), gexPayload, 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := Generate(Options{
		PaperDir:   paperDir,
		OutDir:     outDir,
		Date:       day,
		Loc:        loc,
		DayCut:     "local",
		Version:    "test-evidence",
		ConfigHash: "abc123deadbeef",
		GEXDir:     gexDir,
	})
	if err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(res.JSONPath)
	if err != nil {
		t.Fatal(err)
	}
	var got Report
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Evidence.Version != "test-evidence" {
		t.Fatalf("evidence.version=%q", got.Evidence.Version)
	}
	if got.Evidence.ConfigHash != "abc123deadbeef" {
		t.Fatalf("evidence.config_hash=%q", got.Evidence.ConfigHash)
	}
	if got.Evidence.StrategyScores.Path == "" {
		t.Fatal("expected strategy_scores.path")
	}
	if got.Evidence.GEX == nil || got.Evidence.GEX.Source != "latest.json" {
		t.Fatalf("gex=%+v", got.Evidence.GEX)
	}
	if !got.Evidence.GEX.FlipOK || got.Evidence.GEX.Flip != 675.0 {
		t.Fatalf("gex flip=%+v", got.Evidence.GEX)
	}
	if !got.Evidence.GEX.BandHold || got.Evidence.GEX.InFlipBand {
		t.Fatalf("gex band fields=%+v", got.Evidence.GEX)
	}
	if got.Evidence.GEX.Sign != 1 || got.Evidence.GEX.Regime != "ranging" {
		t.Fatalf("gex sign/regime=%+v", got.Evidence.GEX)
	}

	md, err := os.ReadFile(res.MDPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"证据包", "config_hash", "band_hold"} {
		if !strings.Contains(string(md), want) {
			t.Fatalf("markdown missing %q:\n%s", want, md)
		}
	}
}

func TestLoadGEXSummaryMissing(t *testing.T) {
	sum := LoadGEXSummary(filepath.Join(t.TempDir(), "nope"))
	if sum == nil || sum.Source != "missing" {
		t.Fatalf("got %+v", sum)
	}
}
