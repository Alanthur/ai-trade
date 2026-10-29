package paper

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Store persists fills and equity snapshots for Phase 1.
type Store interface {
	AppendFill(f Fill) error
	AppendEquity(s Snapshot) error
}

// JSONStore appends fills and equity snapshots as JSONL under a data directory.
type JSONStore struct {
	dir       string
	fillsPath string
	eqPath    string
	mu        sync.Mutex
}

// NewJSONStore creates a store under dir (e.g. data/paper).
func NewJSONStore(dir string) (*JSONStore, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("paper store mkdir: %w", err)
	}
	return &JSONStore{
		dir:       dir,
		fillsPath: filepath.Join(dir, "fills.jsonl"),
		eqPath:    filepath.Join(dir, "equity.jsonl"),
	}, nil
}

// Dir returns the store directory.
func (s *JSONStore) Dir() string { return s.dir }

// AppendFill writes one fill line.
func (s *JSONStore) AppendFill(f Fill) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return appendJSONL(s.fillsPath, f)
}

// AppendEquity writes one equity snapshot line.
func (s *JSONStore) AppendEquity(snap Snapshot) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	type row struct {
		Snapshot
		RecordedAt time.Time `json:"recorded_at"`
	}
	return appendJSONL(s.eqPath, row{Snapshot: snap, RecordedAt: time.Now()})
}

func appendJSONL(path string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("marshal: %w", err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()
	if _, err := f.Write(append(data, '\n')); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

// WriteLatestEquity dumps a pretty JSON snapshot for quick inspection.
func (s *JSONStore) WriteLatestEquity(snap Snapshot) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	path := filepath.Join(s.dir, "latest_equity.json")
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Flush persists the latest equity snapshot. JSONL appends already open/close
// per write; this is the shutdown hook for durable book state.
func (s *JSONStore) Flush(snap Snapshot) error {
	return s.WriteLatestEquity(snap)
}
