package paper

import (
	"os"
	"path/filepath"
	"testing"
)

func TestArchiveStrategyBooks(t *testing.T) {
	root := t.TempDir()
	for _, id := range []string{"ma_crossover", "rsi_reversion"} {
		dir := filepath.Join(root, id)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "latest_equity.json"), []byte(`{"equity":"100"}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Pre-existing archive must stay put.
	if err := os.MkdirAll(filepath.Join(root, ArchiveName, "old"), 0o755); err != nil {
		t.Fatal(err)
	}

	res, err := ArchiveStrategyBooks(root, "20261031_120000", []string{"ma_crossover", "rsi_reversion"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Stamp != "20261031_120000" {
		t.Fatalf("stamp=%s", res.Stamp)
	}
	if _, err := os.Stat(filepath.Join(res.ArchiveDir, "ma_crossover", "latest_equity.json")); err != nil {
		t.Fatalf("archived book missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "ma_crossover")); err != nil {
		t.Fatalf("recreated book dir missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ArchiveName, "old")); err != nil {
		t.Fatalf("prior archive should remain: %v", err)
	}
}
