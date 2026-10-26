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

// FileStore persists the latest quotes as JSON so viewer can read what ingest writes.
type FileStore struct {
	path string
	mu   sync.Mutex
}

type filePayload struct {
	UpdatedAt time.Time                              `json:"updated_at"`
	Marks     map[string]exchange.MarkPrice          `json:"marks"`
	Klines    map[string]exchange.Kline              `json:"klines"`
	Ticks     map[string]exchange.Tick               `json:"ticks"`
}

// NewFileStore creates a JSON quote store at path (e.g. data/latest_quotes.json).
func NewFileStore(path string) *FileStore {
	return &FileStore{path: path}
}

// Path returns the underlying file path.
func (s *FileStore) Path() string { return s.path }

// WriteSnapshot atomically replaces the on-disk snapshot.
func (s *FileStore) WriteSnapshot(snap Snapshot) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	payload := filePayload{
		UpdatedAt: time.Now(),
		Marks:     make(map[string]exchange.MarkPrice, len(snap.Marks)),
		Klines:    make(map[string]exchange.Kline, len(snap.Klines)),
		Ticks:     make(map[string]exchange.Tick, len(snap.Ticks)),
	}
	for k, v := range snap.Marks {
		payload.Marks[string(k)] = v
	}
	for k, v := range snap.Klines {
		payload.Klines[k] = v
	}
	for k, v := range snap.Ticks {
		payload.Ticks[string(k)] = v
	}

	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal quotes: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return fmt.Errorf("mkdir quotes dir: %w", err)
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("write quotes tmp: %w", err)
	}
	if err := os.Rename(tmp, s.path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("rename quotes: %w", err)
	}
	return nil
}

// ReadSnapshot loads the latest on-disk quotes. Missing file returns empty snapshot.
func (s *FileStore) ReadSnapshot() (Snapshot, time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	data, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return Snapshot{
				Marks:  map[exchange.Symbol]exchange.MarkPrice{},
				Klines: map[string]exchange.Kline{},
				Ticks:  map[exchange.Symbol]exchange.Tick{},
			}, time.Time{}, nil
		}
		return Snapshot{}, time.Time{}, fmt.Errorf("read quotes: %w", err)
	}
	var payload filePayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return Snapshot{}, time.Time{}, fmt.Errorf("parse quotes: %w", err)
	}
	snap := Snapshot{
		Marks:  make(map[exchange.Symbol]exchange.MarkPrice, len(payload.Marks)),
		Klines: make(map[string]exchange.Kline, len(payload.Klines)),
		Ticks:  make(map[exchange.Symbol]exchange.Tick, len(payload.Ticks)),
	}
	for k, v := range payload.Marks {
		snap.Marks[exchange.Symbol(k)] = v
	}
	for k, v := range payload.Klines {
		snap.Klines[k] = v
	}
	for k, v := range payload.Ticks {
		snap.Ticks[exchange.Symbol(k)] = v
	}
	return snap, payload.UpdatedAt, nil
}
