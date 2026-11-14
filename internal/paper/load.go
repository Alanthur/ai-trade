package paper

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// EquityRecord is one equity.jsonl line (snapshot + recorded_at).
type EquityRecord struct {
	Snapshot
	RecordedAt time.Time `json:"recorded_at"`
	// StrategyID is set when loading from data/paper/<strategy>/ (not always on disk).
	StrategyID string `json:"strategy_id,omitempty"`
}

// BookLatest is one strategy book's latest_equity.json (for pool EOD / open-position scan).
type BookLatest struct {
	StrategyID string
	Snapshot
}

// LoadFills reads all fills from a JSONL file (e.g. data/paper/fills.jsonl).
func LoadFills(path string) ([]Fill, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("open fills: %w", err)
	}
	defer f.Close()

	var out []Fill
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var fill Fill
		if err := json.Unmarshal(line, &fill); err != nil {
			return nil, fmt.Errorf("fills line %d: %w", lineNo, err)
		}
		out = append(out, fill)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("scan fills: %w", err)
	}
	return out, nil
}

// LoadEquityRecords reads all equity snapshots from a JSONL file.
func LoadEquityRecords(path string) ([]EquityRecord, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("open equity: %w", err)
	}
	defer f.Close()

	var out []EquityRecord
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var rec EquityRecord
		if err := json.Unmarshal(line, &rec); err != nil {
			return nil, fmt.Errorf("equity line %d: %w", lineNo, err)
		}
		out = append(out, rec)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("scan equity: %w", err)
	}
	return out, nil
}

// LoadLatestEquity reads latest_equity.json if present and valid.
// Files containing NUL bytes or otherwise unparsable JSON return an error
// (ok=false) so callers can fall back to equity.jsonl instead of InitialEquity.
func LoadLatestEquity(dir string) (Snapshot, bool, error) {
	path := filepath.Join(dir, "latest_equity.json")
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Snapshot{}, false, nil
		}
		return Snapshot{}, false, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return Snapshot{}, false, fmt.Errorf("latest equity: empty file")
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return Snapshot{}, false, fmt.Errorf("latest equity: contains NUL bytes")
	}
	var snap Snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return Snapshot{}, false, fmt.Errorf("latest equity: %w", err)
	}
	if strings.TrimSpace(snap.Equity) == "" && strings.TrimSpace(snap.Balance) == "" {
		return Snapshot{}, false, fmt.Errorf("latest equity: missing equity/balance")
	}
	return snap, true, nil
}

// LoadLastValidEquityRecord returns the last parseable equity.jsonl snapshot in dir.
// Blank lines and corrupt/NUL lines are skipped so a dirty trailing write does not
// wipe restore continuity.
func LoadLastValidEquityRecord(dir string) (EquityRecord, bool, error) {
	path := DefaultEquityPath(dir)
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return EquityRecord{}, false, nil
		}
		return EquityRecord{}, false, fmt.Errorf("open equity: %w", err)
	}
	defer f.Close()

	var last EquityRecord
	found := false
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 || bytes.IndexByte(line, 0) >= 0 {
			continue
		}
		var rec EquityRecord
		if err := json.Unmarshal(line, &rec); err != nil {
			continue
		}
		if strings.TrimSpace(rec.Equity) == "" && strings.TrimSpace(rec.Balance) == "" {
			continue
		}
		last = rec
		found = true
	}
	if err := sc.Err(); err != nil {
		return EquityRecord{}, false, fmt.Errorf("scan equity: %w", err)
	}
	return last, found, nil
}

// LoadBookSnapshotForRestore prefers latest_equity.json; on missing/corrupt
// content it falls back to the last valid equity.jsonl row. ok=false means the
// book should keep InitialEquity (no durable prior state).
// source is "latest_equity.json" or "equity.jsonl" when ok.
func LoadBookSnapshotForRestore(dir string) (snap Snapshot, source string, ok bool, err error) {
	snap, ok, err = LoadLatestEquity(dir)
	if ok {
		return snap, "latest_equity.json", true, nil
	}
	latestErr := err
	if latestErr != nil {
		quarantineCorruptLatestEquity(dir)
	}

	rec, found, jerr := LoadLastValidEquityRecord(dir)
	if found {
		return rec.Snapshot, "equity.jsonl", true, nil
	}
	if latestErr != nil {
		return Snapshot{}, "", false, latestErr
	}
	if jerr != nil {
		return Snapshot{}, "", false, jerr
	}
	return Snapshot{}, "", false, nil
}

func quarantineCorruptLatestEquity(dir string) {
	path := filepath.Join(dir, "latest_equity.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	// Only move aside when content is clearly unusable (NUL / empty / bad JSON).
	bad := false
	if len(bytes.TrimSpace(data)) == 0 || bytes.IndexByte(data, 0) >= 0 {
		bad = true
	} else {
		var probe Snapshot
		if err := json.Unmarshal(data, &probe); err != nil {
			bad = true
		}
	}
	if !bad {
		return
	}
	dest := filepath.Join(dir, fmt.Sprintf("latest_equity.json.corrupt-%s", time.Now().Format("20060102-150405")))
	_ = os.Rename(path, dest)
}

// DefaultFillsPath / DefaultEquityPath helpers for the paper data dir.
func DefaultFillsPath(dir string) string  { return filepath.Join(dir, "fills.jsonl") }
func DefaultEquityPath(dir string) string { return filepath.Join(dir, "equity.jsonl") }

// StrategyBookDir returns data/paper/<strategy_id> for multi-strategy books.
func StrategyBookDir(paperRoot, strategyID string) string {
	if strategyID == "" {
		return paperRoot
	}
	return filepath.Join(paperRoot, strategyID)
}

// LoadAllFills loads fills from paperRoot/fills.jsonl and any paperRoot/*/fills.jsonl.
// Fills missing strategy_id inherit the subdirectory name when loaded from a book dir.
func LoadAllFills(paperRoot string) ([]Fill, error) {
	var out []Fill
	rootFills, err := LoadFills(DefaultFillsPath(paperRoot))
	if err != nil {
		return nil, err
	}
	out = append(out, rootFills...)

	entries, err := os.ReadDir(paperRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return out, nil
		}
		return nil, fmt.Errorf("read paper dir: %w", err)
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if e.Name() == ArchiveName {
			continue
		}
		sub := filepath.Join(paperRoot, e.Name())
		fills, err := LoadFills(DefaultFillsPath(sub))
		if err != nil {
			return nil, err
		}
		for i := range fills {
			if fills[i].StrategyID == "" {
				fills[i].StrategyID = e.Name()
			}
		}
		out = append(out, fills...)
	}
	return out, nil
}

// LoadAllEquityRecords loads equity JSONL from root and strategy subdirs.
// Records from strategy subdirs are tagged with StrategyID = directory name.
func LoadAllEquityRecords(paperRoot string) ([]EquityRecord, error) {
	var out []EquityRecord
	rootEq, err := LoadEquityRecords(DefaultEquityPath(paperRoot))
	if err != nil {
		return nil, err
	}
	out = append(out, rootEq...)

	entries, err := os.ReadDir(paperRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return out, nil
		}
		return nil, fmt.Errorf("read paper dir: %w", err)
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if e.Name() == ArchiveName {
			continue
		}
		eq, err := LoadEquityRecords(DefaultEquityPath(filepath.Join(paperRoot, e.Name())))
		if err != nil {
			return nil, err
		}
		for i := range eq {
			if eq[i].StrategyID == "" {
				eq[i].StrategyID = e.Name()
			}
		}
		out = append(out, eq...)
	}
	return out, nil
}

// LoadAllLatestEquity loads a restore-grade snapshot per strategy book under paperRoot
// (skips _archive). Prefers latest_equity.json; falls back to last equity.jsonl row when
// the latest file is missing or corrupt (NUL / bad JSON). Used so review open-position
// snapshots cover cross-day holds without aborting on one dirty book.
func LoadAllLatestEquity(paperRoot string) ([]BookLatest, error) {
	var out []BookLatest
	entries, err := os.ReadDir(paperRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return out, nil
		}
		return nil, fmt.Errorf("read paper dir: %w", err)
	}
	for _, e := range entries {
		if !e.IsDir() || e.Name() == ArchiveName {
			continue
		}
		snap, _, ok, err := LoadBookSnapshotForRestore(filepath.Join(paperRoot, e.Name()))
		if err != nil {
			// Skip unreadable books; do not fail the whole pool scan.
			continue
		}
		if !ok {
			continue
		}
		out = append(out, BookLatest{StrategyID: e.Name(), Snapshot: snap})
	}
	// Legacy single-book root latest_equity.json (pre multi-strategy layout).
	if snap, _, ok, err := LoadBookSnapshotForRestore(paperRoot); err == nil && ok {
		out = append(out, BookLatest{StrategyID: "", Snapshot: snap})
	}
	return out, nil
}
