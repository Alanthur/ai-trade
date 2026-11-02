package paper

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadAllLatestEquityScansStrategyBooks(t *testing.T) {
	root := t.TempDir()
	for _, id := range []string{"ma_crossover", "mean_reversion"} {
		dir := filepath.Join(root, id)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		body := `{"equity":"500","balance":"500","positions":[]}`
		if id == "mean_reversion" {
			body = `{"equity":"480","balance":"480","positions":[{"symbol":"BTCUSDT","side":"long","qty":"0.001"}]}`
		}
		if err := os.WriteFile(filepath.Join(dir, "latest_equity.json"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(root, ArchiveName, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ArchiveName, "x", "latest_equity.json"), []byte(`{"equity":"1"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	books, err := LoadAllLatestEquity(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(books) != 2 {
		t.Fatalf("books=%d want 2 (archive skipped): %+v", len(books), books)
	}
	byID := map[string]BookLatest{}
	for _, b := range books {
		byID[b.StrategyID] = b
	}
	if byID["mean_reversion"].Equity != "480" || len(byID["mean_reversion"].Positions) != 1 {
		t.Fatalf("mean_reversion: %+v", byID["mean_reversion"])
	}
}

func TestLoadAllEquityRecordsTagsStrategyID(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "ema_cross")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	line := `{"equity":"501","balance":"501","recorded_at":"2026-11-01T12:00:00+08:00"}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "equity.jsonl"), []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	recs, err := LoadAllEquityRecords(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 1 || recs[0].StrategyID != "ema_cross" {
		t.Fatalf("recs=%+v", recs)
	}
}
