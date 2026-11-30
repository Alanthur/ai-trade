package gex

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// PersistSnapshot writes latest.json and a dated JSONL line under dir (paper-safe).
func PersistSnapshot(dir string, snap Snapshot) error {
	if dir == "" {
		return fmt.Errorf("gex: empty persist dir")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	payload, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	latest := filepath.Join(dir, "latest.json")
	tmp := latest + ".tmp"
	if err := os.WriteFile(tmp, payload, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, latest); err != nil {
		return err
	}
	day := snap.At
	if day.IsZero() {
		day = time.Now().UTC()
	}
	linePath := filepath.Join(dir, fmt.Sprintf("gex-%s.jsonl", day.Format("2006-01-02")))
	line, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(linePath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write(append(line, '\n')); err != nil {
		return err
	}
	return nil
}
