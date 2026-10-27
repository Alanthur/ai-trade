package market

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"ai-trade/internal/exchange"
)

// KlineStore persists closed higher-interval bars as JSON under dir/<SYMBOL>.json.
type KlineStore struct {
	dir string
	mu  sync.Mutex
}

type klineFilePayload struct {
	UpdatedAt time.Time         `json:"updated_at"`
	Interval  string            `json:"interval"`
	Symbol    string            `json:"symbol"`
	Bars      []exchange.Kline  `json:"bars"`
}

// NewKlineStore creates a store rooted at dir (e.g. data/klines/5m).
func NewKlineStore(dir string) *KlineStore {
	return &KlineStore{dir: dir}
}

// Dir returns the root directory.
func (s *KlineStore) Dir() string { return s.dir }

func (s *KlineStore) pathFor(symbol exchange.Symbol) string {
	return filepath.Join(s.dir, string(symbol)+".json")
}

// SaveSymbol atomically writes bars for one symbol.
func (s *KlineStore) SaveSymbol(symbol exchange.Symbol, interval exchange.KlineInterval, bars []exchange.Kline) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return fmt.Errorf("mkdir klines: %w", err)
	}
	payload := klineFilePayload{
		UpdatedAt: time.Now(),
		Interval:  string(interval),
		Symbol:    string(symbol),
		Bars:      bars,
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal klines: %w", err)
	}
	path := s.pathFor(symbol)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("write klines tmp: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("rename klines: %w", err)
	}
	return nil
}

// LoadSymbol reads bars for symbol. Missing file → empty slice.
func (s *KlineStore) LoadSymbol(symbol exchange.Symbol) ([]exchange.Kline, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, err := os.ReadFile(s.pathFor(symbol))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read klines: %w", err)
	}
	var payload klineFilePayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, fmt.Errorf("parse klines: %w", err)
	}
	return payload.Bars, nil
}
