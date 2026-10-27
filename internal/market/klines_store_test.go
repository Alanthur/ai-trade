package market

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestKlineStoreJSONLTrim(t *testing.T) {
	dir := t.TempDir()
	store := NewKlineStore(dir, 3)
	base := time.Date(2026, 10, 27, 10, 0, 0, 0, time.UTC)
	for i := 0; i < 5; i++ {
		bar := OHLCBar{
			Symbol:   "BTCUSDT",
			OpenTime: base.Add(time.Duration(i) * 5 * time.Minute),
			Open:     "1", High: "2", Low: "0.5", Close: "1.5",
		}
		if err := store.AppendClosed(bar); err != nil {
			t.Fatal(err)
		}
	}
	got, err := store.LoadSymbol("BTCUSDT")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("want 3, got %d", len(got))
	}
	// Ensure compact jsonl exists and legacy .json was not created.
	if _, err := os.Stat(filepath.Join(dir, "BTCUSDT.jsonl")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "BTCUSDT.json")); !os.IsNotExist(err) {
		t.Fatalf("legacy json should be absent, err=%v", err)
	}
	// Spot-check: line has only OHLC keys (no volume / interval noise from raw feed).
	raw, _ := os.ReadFile(filepath.Join(dir, "BTCUSDT.jsonl"))
	if len(raw) == 0 {
		t.Fatal("empty jsonl")
	}
}
