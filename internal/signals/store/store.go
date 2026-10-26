// Package store persists signal snapshots under data/signals for review.
package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"ai-trade/internal/signals/news"
	"ai-trade/internal/signals/polymarket"
)

// Snapshot is the latest combined signals + steering decision.
type Snapshot struct {
	UpdatedAt time.Time           `json:"updated_at"`
	News      []news.Item         `json:"news,omitempty"`
	Markets   []polymarket.Market `json:"polymarket,omitempty"`
	Steering  json.RawMessage     `json:"steering,omitempty"`
}

// Store writes JSONL day files and a latest.json pointer.
type Store struct {
	Dir string
	mu  sync.Mutex
}

// New creates a store rooted at dir (created on first write).
func New(dir string) *Store {
	return &Store{Dir: dir}
}

func (s *Store) dayPath(kind string, t time.Time) string {
	return filepath.Join(s.Dir, fmt.Sprintf("%s-%s.jsonl", kind, t.Format("2006-01-02")))
}

func (s *Store) appendJSONL(kind string, v any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(s.Dir, 0o755); err != nil {
		return err
	}
	now := time.Now()
	path := s.dayPath(kind, now)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	return enc.Encode(v)
}

// AppendNews records a news fetch batch.
func (s *Store) AppendNews(items []news.Item) error {
	return s.appendJSONL("news", map[string]any{
		"ts":    time.Now().UTC(),
		"count": len(items),
		"items": items,
	})
}

// AppendMarkets records a Polymarket fetch batch.
func (s *Store) AppendMarkets(markets []polymarket.Market) error {
	return s.appendJSONL("polymarket", map[string]any{
		"ts":      time.Now().UTC(),
		"count":   len(markets),
		"markets": markets,
	})
}

// AppendSteering records a steering decision (any JSON-serializable value).
func (s *Store) AppendSteering(decision any) error {
	return s.appendJSONL("steering", decision)
}

// WriteLatest replaces data/signals/latest.json.
func (s *Store) WriteLatest(snap Snapshot) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(s.Dir, 0o755); err != nil {
		return err
	}
	if snap.UpdatedAt.IsZero() {
		snap.UpdatedAt = time.Now().UTC()
	}
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(s.Dir, "latest.json")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// LoadDayJSONL reads all JSON objects from kind-YYYY-MM-DD.jsonl for the given local day.
func (s *Store) LoadDayJSONL(kind string, day time.Time, loc *time.Location) ([]json.RawMessage, error) {
	if loc == nil {
		loc = time.Local
	}
	path := s.dayPath(kind, day.In(loc))
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(data))
	for {
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return out, err
		}
		out = append(out, raw)
	}
	return out, nil
}
