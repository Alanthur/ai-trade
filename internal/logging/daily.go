// Package logging provides process log writers for the aitrade daemon.
package logging

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultPrefix is the filename stem: aitrade-YYYY-MM-DD.log
	DefaultPrefix = "aitrade"
	// DefaultRetainDays keeps today and the previous N-1 calendar days.
	DefaultRetainDays = 21
)

// DailyWriter writes to one file per calendar day and deletes older siblings.
// Day boundaries use loc (typically time.Local / Asia/Shanghai via config).
type DailyWriter struct {
	dir        string
	prefix     string
	loc        *time.Location
	retainDays int
	// now is optional; defaults to time.Now (tests may override).
	now func() time.Time

	mu   sync.Mutex
	day  string // YYYY-MM-DD currently open
	file *os.File
}

func (w *DailyWriter) clock() time.Time {
	if w.now != nil {
		return w.now()
	}
	return time.Now()
}

// OpenDaily creates a writer under dir named {prefix}-YYYY-MM-DD.log.
// retainDays <= 0 defaults to DefaultRetainDays.
func OpenDaily(dir, prefix string, loc *time.Location, retainDays int) (*DailyWriter, error) {
	if strings.TrimSpace(dir) == "" {
		dir = "data"
	}
	if strings.TrimSpace(prefix) == "" {
		prefix = DefaultPrefix
	}
	if loc == nil {
		loc = time.Local
	}
	if retainDays <= 0 {
		retainDays = DefaultRetainDays
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("log dir: %w", err)
	}
	w := &DailyWriter{
		dir:        dir,
		prefix:     prefix,
		loc:        loc,
		retainDays: retainDays,
	}
	if err := w.rotateLocked(w.clock()); err != nil {
		return nil, err
	}
	_ = w.pruneLocked(w.clock())
	return w, nil
}

// Path returns the currently open log file path (empty if closed).
func (w *DailyWriter) Path() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return ""
	}
	return w.file.Name()
}

// Write implements io.Writer. Rolls to a new file when the local calendar day changes.
func (w *DailyWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.rotateLocked(w.clock()); err != nil {
		return 0, err
	}
	return w.file.Write(p)
}

// Close closes the active file.
func (w *DailyWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return nil
	}
	err := w.file.Close()
	w.file = nil
	w.day = ""
	return err
}

// PruneNow deletes sibling log files older than the retain window (for tests/ops).
func (w *DailyWriter) PruneNow() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.pruneLocked(w.clock())
}

func (w *DailyWriter) fileName(day string) string {
	return filepath.Join(w.dir, fmt.Sprintf("%s-%s.log", w.prefix, day))
}

func (w *DailyWriter) rotateLocked(now time.Time) error {
	day := now.In(w.loc).Format("2006-01-02")
	if w.file != nil && w.day == day {
		return nil
	}
	if w.file != nil {
		_ = w.file.Close()
		w.file = nil
		w.day = ""
	}
	path := w.fileName(day)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("open log %s: %w", path, err)
	}
	w.file = f
	w.day = day
	_ = w.pruneLocked(now)
	return nil
}

func (w *DailyWriter) pruneLocked(now time.Time) error {
	cutoff := startOfDay(now, w.loc).AddDate(0, 0, -(w.retainDays - 1))
	entries, err := os.ReadDir(w.dir)
	if err != nil {
		return err
	}
	prefix := w.prefix + "-"
	suffix := ".log"
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, suffix) {
			continue
		}
		dayStr := strings.TrimSuffix(strings.TrimPrefix(name, prefix), suffix)
		dayTime, err := time.ParseInLocation("2006-01-02", dayStr, w.loc)
		if err != nil {
			continue
		}
		if dayTime.Before(cutoff) {
			_ = os.Remove(filepath.Join(w.dir, name))
		}
	}
	return nil
}

func startOfDay(t time.Time, loc *time.Location) time.Time {
	y, m, d := t.In(loc).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, loc)
}
