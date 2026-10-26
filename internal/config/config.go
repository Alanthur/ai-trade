package config

import (
	"errors"
	"fmt"
	"os"

	"gopkg.in/yaml.v3"
)

const Version = "0.4.0-review"

// Root is the application configuration loaded from YAML.
type Root struct {
	Market   MarketConfig   `yaml:"market"`
	Symbols  []string       `yaml:"symbols"`
	Paper    PaperConfig    `yaml:"paper"`
	Risk     RiskConfig     `yaml:"risk"`
	Timezone TimezoneConfig `yaml:"timezone"`
}

type MarketConfig struct {
	// ID e.g. binance_usdm_mainnet_public
	ID string `yaml:"id"`
}

type PaperConfig struct {
	InitialEquityUSDT float64 `yaml:"initial_equity_usdt"`
	MaxLeverage       int     `yaml:"max_leverage"`
	// TakerFeeRate e.g. 0.0004 = 0.04%
	TakerFeeRate float64 `yaml:"taker_fee_rate"`
	// SlippageBPS one-way slippage in basis points (e.g. 4)
	SlippageBPS float64 `yaml:"slippage_bps"`
}

type RiskConfig struct {
	MaxDrawdownPct  float64 `yaml:"max_drawdown_pct"`
	WarnDrawdownPct float64 `yaml:"warn_drawdown_pct"`
}

type TimezoneConfig struct {
	// DayCut: "local" uses the machine local timezone for daily cut.
	DayCut string `yaml:"day_cut"`
}

// Default returns Phase-1 defaults from the approved plan.
func Default() Root {
	return Root{
		Market:  MarketConfig{ID: "binance_usdm_mainnet_public"},
		Symbols: []string{"BTCUSDT", "ETHUSDT"},
		Paper: PaperConfig{
			InitialEquityUSDT: 500,
			MaxLeverage:       100,
			TakerFeeRate:      0.0004,
			SlippageBPS:       4,
		},
		Risk: RiskConfig{
			MaxDrawdownPct:  20,
			WarnDrawdownPct: 12,
		},
		Timezone: TimezoneConfig{
			DayCut: "local",
		},
	}
}

// Load reads YAML from path and merges with defaults for zero fields.
func Load(path string) (Root, error) {
	cfg := Default()
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, fmt.Errorf("read config: %w", err)
	}
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return Default(), fmt.Errorf("parse config: %w", err)
	}
	applyDefaults(&cfg)
	return cfg, nil
}

// LoadOrDefault loads path; on missing file returns Default().
func LoadOrDefault(path string) Root {
	cfg, err := Load(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Default()
		}
		// If path missing via wrapped read error:
		if _, statErr := os.Stat(path); os.IsNotExist(statErr) {
			return Default()
		}
		return cfg
	}
	return cfg
}

func applyDefaults(cfg *Root) {
	if cfg.Market.ID == "" {
		cfg.Market.ID = "binance_usdm_mainnet_public"
	}
	if len(cfg.Symbols) == 0 {
		cfg.Symbols = []string{"BTCUSDT", "ETHUSDT"}
	}
	if cfg.Paper.InitialEquityUSDT == 0 {
		cfg.Paper.InitialEquityUSDT = 500
	}
	if cfg.Paper.MaxLeverage == 0 {
		cfg.Paper.MaxLeverage = 100
	}
	if cfg.Paper.TakerFeeRate == 0 {
		cfg.Paper.TakerFeeRate = 0.0004
	}
	if cfg.Paper.SlippageBPS == 0 {
		cfg.Paper.SlippageBPS = 4
	}
	if cfg.Risk.MaxDrawdownPct == 0 {
		cfg.Risk.MaxDrawdownPct = 20
	}
	if cfg.Risk.WarnDrawdownPct == 0 {
		cfg.Risk.WarnDrawdownPct = 12
	}
	if cfg.Timezone.DayCut == "" {
		cfg.Timezone.DayCut = "local"
	}
}
