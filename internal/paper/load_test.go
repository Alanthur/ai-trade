package paper

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

func TestLoadLatestEquityRejectsNUL(t *testing.T) {
	dir := t.TempDir()
	bad := bytes.Repeat([]byte{0}, 64)
	if err := os.WriteFile(filepath.Join(dir, "latest_equity.json"), bad, 0o644); err != nil {
		t.Fatal(err)
	}
	_, ok, err := LoadLatestEquity(dir)
	if ok || err == nil || !strings.Contains(err.Error(), "NUL") {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
}

func TestLoadBookSnapshotForRestoreFallsBackToJSONL(t *testing.T) {
	dir := t.TempDir()
	// Corrupt latest (the 11/13 restart symptom).
	if err := os.WriteFile(filepath.Join(dir, "latest_equity.json"), bytes.Repeat([]byte{0}, 32), 0o644); err != nil {
		t.Fatal(err)
	}
	line := `{"equity":"480.5","balance":"480.5","peak_equity":"500","initial_equity":"500","positions":[],"recorded_at":"2026-11-13T16:00:00+08:00"}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "equity.jsonl"), []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}

	snap, src, ok, err := LoadBookSnapshotForRestore(dir)
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	if src != "equity.jsonl" || snap.Equity != "480.5" {
		t.Fatalf("src=%s snap=%+v", src, snap)
	}
	// Corrupt latest should be quarantined so the next write can recreate it cleanly.
	if _, err := os.Stat(filepath.Join(dir, "latest_equity.json")); !os.IsNotExist(err) {
		t.Fatalf("expected latest quarantined, stat err=%v", err)
	}
	matches, _ := filepath.Glob(filepath.Join(dir, "latest_equity.json.corrupt-*"))
	if len(matches) != 1 {
		t.Fatalf("quarantine files=%v", matches)
	}
}

func TestLoadBookSnapshotForRestorePrefersLatest(t *testing.T) {
	dir := t.TempDir()
	latest := `{"equity":"490","balance":"490","peak_equity":"500","initial_equity":"500","positions":[]}`
	if err := os.WriteFile(filepath.Join(dir, "latest_equity.json"), []byte(latest), 0o644); err != nil {
		t.Fatal(err)
	}
	line := `{"equity":"480","balance":"480","recorded_at":"2026-11-13T16:00:00+08:00"}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "equity.jsonl"), []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	snap, src, ok, err := LoadBookSnapshotForRestore(dir)
	if err != nil || !ok || src != "latest_equity.json" || snap.Equity != "490" {
		t.Fatalf("src=%s ok=%v err=%v snap=%+v", src, ok, err, snap)
	}
}

func TestLoadLastValidEquityRecordSkipsCorruptTail(t *testing.T) {
	dir := t.TempDir()
	body := "" +
		`{"equity":"500","balance":"500","recorded_at":"2026-11-13T10:00:00+08:00"}` + "\n" +
		`{"equity":"470","balance":"470","recorded_at":"2026-11-13T11:00:00+08:00"}` + "\n" +
		string(bytes.Repeat([]byte{0}, 8)) + "\n" +
		`{not-json` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "equity.jsonl"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	rec, ok, err := LoadLastValidEquityRecord(dir)
	if err != nil || !ok || rec.Equity != "470" {
		t.Fatalf("ok=%v err=%v rec=%+v", ok, err, rec)
	}
}

func TestWriteLatestEquityAtomicReplace(t *testing.T) {
	dir := t.TempDir()
	store, err := NewJSONStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	first := Snapshot{Equity: "500", Balance: "500", UpdatedAt: time.Now()}
	if err := store.WriteLatestEquity(first); err != nil {
		t.Fatal(err)
	}
	second := Snapshot{Equity: "480", Balance: "480", PeakEquity: "500", UpdatedAt: time.Now()}
	if err := store.WriteLatestEquity(second); err != nil {
		t.Fatal(err)
	}
	snap, ok, err := LoadLatestEquity(dir)
	if err != nil || !ok || snap.Equity != "480" {
		t.Fatalf("ok=%v err=%v snap=%+v", ok, err, snap)
	}
	if _, err := os.Stat(filepath.Join(dir, "latest_equity.json.tmp")); !os.IsNotExist(err) {
		t.Fatalf("tmp should be gone: %v", err)
	}
}
