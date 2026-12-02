package gex

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// RegimeState is the last committed US GEX regime (survives restarts).
type RegimeState struct {
	Regime        string    `json:"regime"`
	At            time.Time `json:"at"`
	Flip          float64   `json:"flip,omitempty"`
	FlipOK        bool      `json:"flip_ok,omitempty"`
	Spot          float64   `json:"spot,omitempty"`
	DistToFlipPct float64   `json:"dist_to_flip_pct,omitempty"`
	BandHalfWidth float64   `json:"band_half_width,omitempty"`
	PrimarySymbol string    `json:"primary_symbol,omitempty"`
	NetGEXBn      float64   `json:"net_gex_bn,omitempty"`
}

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

// PersistRegimeState writes regime_state.json under dir.
func PersistRegimeState(dir string, st RegimeState) error {
	if dir == "" {
		return fmt.Errorf("gex: empty persist dir")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	payload, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(dir, "regime_state.json")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, payload, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// LoadRegimeState reads regime_state.json; ok=false when missing/corrupt.
func LoadRegimeState(dir string) (RegimeState, bool) {
	if dir == "" {
		return RegimeState{}, false
	}
	path := filepath.Join(dir, "regime_state.json")
	b, err := os.ReadFile(path)
	if err != nil {
		return RegimeState{}, false
	}
	var st RegimeState
	if err := json.Unmarshal(b, &st); err != nil {
		return RegimeState{}, false
	}
	if strings.TrimSpace(st.Regime) == "" {
		return RegimeState{}, false
	}
	return st, true
}
