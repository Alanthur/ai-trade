package paper

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// EquityRecord is one equity.jsonl line (snapshot + recorded_at).
type EquityRecord struct {
	Snapshot
	RecordedAt time.Time `json:"recorded_at"`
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

// LoadLatestEquity reads latest_equity.json if present.
func LoadLatestEquity(dir string) (Snapshot, bool, error) {
	path := filepath.Join(dir, "latest_equity.json")
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Snapshot{}, false, nil
		}
		return Snapshot{}, false, err
	}
	var snap Snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return Snapshot{}, false, fmt.Errorf("latest equity: %w", err)
	}
	return snap, true, nil
}

// DefaultFillsPath / DefaultEquityPath helpers for the paper data dir.
func DefaultFillsPath(dir string) string  { return filepath.Join(dir, "fills.jsonl") }
func DefaultEquityPath(dir string) string { return filepath.Join(dir, "equity.jsonl") }
