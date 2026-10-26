package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEnabledStrategiesMulti(t *testing.T) {
	cfg := Default()
	got := EnabledStrategies(cfg)
	if len(got) < 3 {
		t.Fatalf("want multi pack, got %d", len(got))
	}
}

func TestEnabledStrategiesSingleFallback(t *testing.T) {
	cfg := Default()
	cfg.Strategies = nil
	got := EnabledStrategies(cfg)
	if len(got) != 1 || got[0].Name != "ma_crossover" {
		t.Fatalf("got %+v", got)
	}
	cfg.Strategies = []StrategyConfig{}
	got = EnabledStrategies(cfg)
	if len(got) != 1 {
		t.Fatalf("empty strategies should fall back to single, got %d", len(got))
	}
}

func TestLoadStrategiesFromYAML(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cfg.yaml")
	body := `
strategies:
  - name: tick_momentum
    qty: "0.002"
    leverage: 3
    tick_window: 10
    momentum_bps: 5
`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	got := EnabledStrategies(cfg)
	if len(got) != 1 || got[0].Name != "tick_momentum" {
		t.Fatalf("got %+v", got)
	}
	if got[0].Qty != "0.002" || got[0].TickWindow != 10 {
		t.Fatalf("knobs %+v", got[0])
	}
}
