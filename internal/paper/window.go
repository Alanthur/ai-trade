package paper

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// WindowRoots returns all ledger segments intersecting [start, end), oldest
// first. Directory stamps are local reset times, i.e. the END of a segment.
func WindowRoots(root string, start, end time.Time) ([]string, error) {
	dir := filepath.Join(root, ArchiveName)
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	var roots []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		t, err := time.ParseInLocation("20060102_150405", entry.Name(), start.Location())
		if err != nil || t.Before(start) {
			continue
		}
		roots = append(roots, filepath.Join(dir, entry.Name()))
		if !t.Before(end) {
			return roots, nil
		}
	}
	return append(roots, root), nil
}

// LoadFillsForWindow retains prior opens in the first segment for overnight
// fee matching. Callers apply the lower time bound after reconstructing costs.
func LoadFillsForWindow(root string, start, end time.Time) ([]Fill, error) {
	roots, err := WindowRoots(root, start, end)
	if err != nil {
		return nil, err
	}
	var out []Fill
	for _, dir := range roots {
		rows, err := LoadAllFills(dir)
		if err != nil {
			return nil, err
		}
		for _, f := range rows {
			if f.Time.Before(end) {
				out = append(out, f)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Time.Before(out[j].Time) })
	return out, nil
}
