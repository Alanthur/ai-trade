package market

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"ai-trade/internal/exchange"
)

// KlineStore persists closed higher-interval OHLC as compact JSONL under dir/<SYMBOL>.jsonl.
// Each line is one OHLCBar (symbol + open_time + O/H/L/C only). No ticks / 1m / raw streams.
// Files are rewritten atomically and trimmed to maxBars so disk cannot grow unbounded.
type KlineStore struct {
	dir     string
	maxBars int
	mu      sync.Mutex
}

// NewKlineStore creates a store rooted at dir (e.g. data/klines/5m).
// maxBars caps retained lines per symbol (use chart lookback).
func NewKlineStore(dir string, maxBars int) *KlineStore {
	if maxBars <= 0 {
		maxBars = 48
	}
	return &KlineStore{dir: dir, maxBars: maxBars}
}

// Dir returns the root directory.
func (s *KlineStore) Dir() string { return s.dir }

func (s *KlineStore) pathFor(symbol exchange.Symbol) string {
	return filepath.Join(s.dir, string(symbol)+".jsonl")
}

// SaveSymbol atomically replaces the JSONL with the given OHLC window (already trimmed).
func (s *KlineStore) SaveSymbol(symbol exchange.Symbol, bars []OHLCBar) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return fmt.Errorf("mkdir klines: %w", err)
	}
	if len(bars) > s.maxBars {
		bars = bars[len(bars)-s.maxBars:]
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	for _, b := range bars {
		b.Symbol = symbol
		// Strip anything beyond OHLC fields by encoding OHLCBar only.
		if err := enc.Encode(b); err != nil {
			return fmt.Errorf("encode ohlc: %w", err)
		}
	}
	path := s.pathFor(symbol)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o644); err != nil {
		return fmt.Errorf("write klines tmp: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("rename klines: %w", err)
	}
	// Best-effort cleanup of legacy pretty JSON from earlier revisions.
	_ = os.Remove(filepath.Join(s.dir, string(symbol)+".json"))
	return nil
}

// AppendClosed appends one sealed OHLC then rewrites a trimmed lookback window.
func (s *KlineStore) AppendClosed(bar OHLCBar) error {
	existing, err := s.LoadSymbol(bar.Symbol)
	if err != nil {
		return err
	}
	if n := len(existing); n > 0 && existing[n-1].OpenTime.Equal(bar.OpenTime) {
		existing[n-1] = bar
	} else {
		existing = append(existing, bar)
	}
	if len(existing) > s.maxBars {
		existing = existing[len(existing)-s.maxBars:]
	}
	return s.SaveSymbol(bar.Symbol, existing)
}

// LoadSymbol reads OHLC bars for symbol. Missing file → empty. Legacy .json also accepted once.
func (s *KlineStore) LoadSymbol(symbol exchange.Symbol) ([]OHLCBar, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	path := s.pathFor(symbol)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return s.loadLegacyJSONLocked(symbol)
		}
		return nil, fmt.Errorf("read klines: %w", err)
	}
	var out []OHLCBar
	sc := bufio.NewScanner(bytes.NewReader(data))
	// Allow longer lines just in case.
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var b OHLCBar
		if err := json.Unmarshal(line, &b); err != nil {
			return nil, fmt.Errorf("parse ohlc jsonl: %w", err)
		}
		b.Symbol = symbol
		out = append(out, b)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("scan klines: %w", err)
	}
	if len(out) > s.maxBars {
		out = out[len(out)-s.maxBars:]
	}
	return out, nil
}

// legacy pretty JSON from v0.13 first pass — migrate once then delete.
type legacyPayload struct {
	UpdatedAt time.Time        `json:"updated_at"`
	Bars      []exchange.Kline `json:"bars"`
}

func (s *KlineStore) loadLegacyJSONLocked(symbol exchange.Symbol) ([]OHLCBar, error) {
	legacy := filepath.Join(s.dir, string(symbol)+".json")
	data, err := os.ReadFile(legacy)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var payload legacyPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, fmt.Errorf("parse legacy klines: %w", err)
	}
	out := make([]OHLCBar, 0, len(payload.Bars))
	for _, k := range payload.Bars {
		out = append(out, OHLCBar{
			Symbol:   symbol,
			OpenTime: k.OpenTime,
			Open:     k.Open,
			High:     k.High,
			Low:      k.Low,
			Close:    k.Close,
		})
	}
	if len(out) > s.maxBars {
		out = out[len(out)-s.maxBars:]
	}
	return out, nil
}
