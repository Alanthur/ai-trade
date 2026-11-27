// Package stratscore persists per-strategy running scores from closed-trade PnL.
// Bookkeeping only — does not gate opens or size.
package stratscore

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const fileName = "strategy_scores.json"

// FileName is the leaf name under the paper root directory.
func FileName() string { return fileName }

// Path joins paperRoot with the scores file name.
func Path(paperRoot string) string {
	return filepath.Join(paperRoot, fileName)
}

// Delta returns the score change for one realized PnL (USDT).
// pnl == 0 → 0; else sign(pnl) * max(1, ceil(|pnl|/10)).
func Delta(pnl float64) int {
	if pnl == 0 || math.IsNaN(pnl) || math.IsInf(pnl, 0) {
		return 0
	}
	abs := math.Abs(pnl)
	steps := int(math.Ceil(abs / 10.0))
	if steps < 1 {
		steps = 1
	}
	if pnl < 0 {
		return -steps
	}
	return steps
}

type filePayload struct {
	UpdatedAt string         `json:"updated_at"`
	Version   int            `json:"version"`
	Scores    map[string]int `json:"scores"`
}

// Store is a thread-safe on-disk strategy score ledger.
type Store struct {
	path string
	mu   sync.Mutex
	m    map[string]int
}

// Load opens or creates the scores file at path.
func Load(path string) (*Store, error) {
	s := &Store{path: path, m: make(map[string]int)}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			if err := s.saveLocked(); err != nil {
				return nil, err
			}
			return s, nil
		}
		return nil, err
	}
	if len(raw) == 0 {
		return s, s.saveLocked()
	}
	var p filePayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, fmt.Errorf("stratscore load %s: %w", path, err)
	}
	if p.Scores != nil {
		for k, v := range p.Scores {
			s.m[k] = v
		}
	}
	return s, nil
}

// Ensure zeros any missing strategy ids (does not overwrite existing scores).
func (s *Store) Ensure(ids []string) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := false
	for _, id := range ids {
		id = normalizeID(id)
		if id == "" {
			continue
		}
		if _, ok := s.m[id]; !ok {
			s.m[id] = 0
			changed = true
		}
	}
	if changed {
		return s.saveLocked()
	}
	return nil
}

// Apply adds Delta(pnl) to strategy and persists. Returns delta and new total.
func (s *Store) Apply(strategyID string, pnl float64) (delta, total int, err error) {
	if s == nil {
		return 0, 0, nil
	}
	strategyID = normalizeID(strategyID)
	if strategyID == "" {
		return 0, 0, nil
	}
	delta = Delta(pnl)
	s.mu.Lock()
	defer s.mu.Unlock()
	total = s.m[strategyID] + delta
	s.m[strategyID] = total
	if err := s.saveLocked(); err != nil {
		return delta, total, err
	}
	return delta, total, nil
}

// Get returns the current score (0 if unknown).
func (s *Store) Get(strategyID string) int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.m[normalizeID(strategyID)]
}

// Snapshot returns a copy of all scores.
func (s *Store) Snapshot() map[string]int {
	out := make(map[string]int)
	if s == nil {
		return out
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, v := range s.m {
		out[k] = v
	}
	return out
}

// FormatLines returns sorted "strategy=score" lines for logging/printing.
func (s *Store) FormatLines() []string {
	snap := s.Snapshot()
	ids := make([]string, 0, len(snap))
	for id := range snap {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	lines := make([]string, 0, len(ids))
	for _, id := range ids {
		lines = append(lines, fmt.Sprintf("%s=%d", id, snap[id]))
	}
	return lines
}

func (s *Store) saveLocked() error {
	if s.path == "" {
		return fmt.Errorf("stratscore: empty path")
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	if s.m == nil {
		s.m = make(map[string]int)
	}
	p := filePayload{
		UpdatedAt: time.Now().Format(time.RFC3339Nano),
		Version:   1,
		Scores:    s.m,
	}
	raw, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

func normalizeID(id string) string {
	return strings.TrimSpace(id)
}
