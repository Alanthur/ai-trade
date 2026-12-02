package config

import (
	"testing"
)

func TestConfigEvidenceHashStable(t *testing.T) {
	cfg := Default()
	h1 := ConfigEvidenceHash(cfg)
	h2 := ConfigEvidenceHash(cfg)
	if h1 == "" || h1 != h2 {
		t.Fatalf("hash unstable: %q vs %q", h1, h2)
	}
	if len(h1) != 64 {
		t.Fatalf("want sha256 hex len 64, got %d (%s)", len(h1), h1)
	}
}

func TestConfigEvidenceHashChangesOnStrategyToggle(t *testing.T) {
	cfg := Default()
	base := ConfigEvidenceHash(cfg)
	if len(cfg.Strategies) == 0 {
		t.Fatal("default strategies empty")
	}
	off := false
	cfg.Strategies[0].Enabled = &off
	got := ConfigEvidenceHash(cfg)
	if got == base {
		t.Fatalf("disabling strategy should change config_hash")
	}
}

func TestConfigEvidenceHashChangesOnGEXBand(t *testing.T) {
	cfg := Default()
	base := ConfigEvidenceHash(cfg)
	cfg.GEX.FlipBandPct = cfg.GEX.FlipBandPct + 0.05
	got := ConfigEvidenceHash(cfg)
	if got == base {
		t.Fatalf("gex flip_band_pct change should alter config_hash")
	}
}

func TestConfigEvidenceHashIgnoresCharts(t *testing.T) {
	cfg := Default()
	base := ConfigEvidenceHash(cfg)
	cfg.Charts.Enabled = boolPtr(true)
	cfg.Charts.Lookback = 999
	got := ConfigEvidenceHash(cfg)
	if got != base {
		t.Fatalf("charts knobs must not affect config_hash whitelist")
	}
}

func TestBuildEvidenceKnobsSortedStrategies(t *testing.T) {
	cfg := Default()
	knobs := BuildEvidenceKnobs(cfg)
	if len(knobs.Strategies) < 2 {
		t.Fatalf("expected multi strategies, got %d", len(knobs.Strategies))
	}
	for i := 1; i < len(knobs.Strategies); i++ {
		if knobs.Strategies[i-1].Name > knobs.Strategies[i].Name {
			t.Fatalf("strategies not sorted: %v before %v", knobs.Strategies[i-1].Name, knobs.Strategies[i].Name)
		}
	}
}
