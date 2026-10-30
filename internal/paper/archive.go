package paper

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ArchiveName is the reserved subdirectory that holds prior paper book archives.
const ArchiveName = "_archive"

// ArchiveResult describes one archive+prepare cycle under data/paper.
type ArchiveResult struct {
	ArchiveDir string
	Stamp      string
	Moved      []string // strategy book directory names moved
}

// ArchiveStrategyBooks moves each strategy dir under paperRoot (except _archive)
// into paperRoot/_archive/<stamp>/, then recreates empty strategy dirs listed in keepIDs
// (or recreates whatever was moved when keepIDs is empty).
func ArchiveStrategyBooks(paperRoot string, stamp string, keepIDs []string) (ArchiveResult, error) {
	if strings.TrimSpace(paperRoot) == "" {
		return ArchiveResult{}, fmt.Errorf("paper: empty paper root")
	}
	if stamp == "" {
		stamp = time.Now().Format("20060102_150405")
	}
	if err := os.MkdirAll(paperRoot, 0o755); err != nil {
		return ArchiveResult{}, fmt.Errorf("paper root: %w", err)
	}

	archiveRoot := filepath.Join(paperRoot, ArchiveName, stamp)
	if err := os.MkdirAll(archiveRoot, 0o755); err != nil {
		return ArchiveResult{}, fmt.Errorf("mkdir archive: %w", err)
	}

	entries, err := os.ReadDir(paperRoot)
	if err != nil {
		return ArchiveResult{}, fmt.Errorf("read paper dir: %w", err)
	}

	var moved []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if name == ArchiveName {
			continue
		}
		src := filepath.Join(paperRoot, name)
		dst := filepath.Join(archiveRoot, name)
		if err := os.Rename(src, dst); err != nil {
			return ArchiveResult{}, fmt.Errorf("archive move %s: %w", name, err)
		}
		moved = append(moved, name)
	}

	recreate := keepIDs
	if len(recreate) == 0 {
		recreate = moved
	}
	for _, id := range recreate {
		id = strings.TrimSpace(id)
		if id == "" || id == ArchiveName {
			continue
		}
		dir := StrategyBookDir(paperRoot, id)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return ArchiveResult{}, fmt.Errorf("recreate book %s: %w", id, err)
		}
	}

	return ArchiveResult{
		ArchiveDir: archiveRoot,
		Stamp:      stamp,
		Moved:      moved,
	}, nil
}
