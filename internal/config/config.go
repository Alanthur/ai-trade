package config

import (
	"errors"
	"fmt"
	"os"

	"gopkg.in/yaml.v3"
)

const Version = "0.5.0-daemon"

// Root is the application configuration loaded from YAML.
type Root struct {
	Market   MarketConfig   `yaml:"market"`
	Symbols  []string       `yaml:"symbols"`
	Paper    PaperConfig    `yaml:"paper"`
	Risk     RiskConfig     `yaml:"risk"`
	Timezone TimezoneConfig `yaml:"timezone"`
	Daemon   DaemonConfig   `yaml:"daemon"`
	Strategy StrategyConfig `yaml:"strategy"`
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

// DaemonConfig controls the single long-running process.
type DaemonConfig struct {
	// AutoTrade enables strategy → paper order routing (default true).
	AutoTrade *bool `yaml:"auto_trade"`
	// ReviewAt is local HH:MM for yesterday's review (default "01:00").
	ReviewAt string `yaml:"review_at"`
	// QuotesPath is where latest quotes JSON is written.
	QuotesPath string `yaml:"quotes_path"`
	// PaperDir holds fills/equity JSONL.
	PaperDir string `yaml:"paper_dir"`
	// ReviewsDir holds daily review artifacts.
	ReviewsDir string `yaml:"reviews_dir"`
	// PersistQuotesEvery is how often to flush quotes JSON (seconds; default 2).
	PersistQuotesEverySec int `yaml:"persist_quotes_every_sec"`
}

// StrategyConfig selects and parameterizes the replaceable strategy.
type StrategyConfig struct {
	// Name: "ma_crossover" (default) or "manual".
	Name string `yaml:"name"`
	// Qty is the paper order size as a decimal string.
	Qty string `yaml:"qty"`
	// Leverage for opens (capped by paper.max_leverage / risk).
	Leverage int `yaml:"leverage"`
	// FastPeriod / SlowPeriod are SMA lengths on closed 1m closes.
	FastPeriod int `yaml:"fast_period"`
	SlowPeriod int `yaml:"slow_period"`
}

// AutoTradeEnabled returns whether auto paper trading is on (default true).
func (d DaemonConfig) AutoTradeEnabled() bool {
	if d.AutoTrade == nil {
		return true
	}
	return *d.AutoTrade
}

// Default returns Phase-1 defaults from the approved plan.
func Default() Root {
	auto := true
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
		Daemon: DaemonConfig{
			AutoTrade:             &auto,
			ReviewAt:              "01:00",
			QuotesPath:            "data/latest_quotes.json",
			PaperDir:              "data/paper",
			ReviewsDir:            "data/reviews",
			PersistQuotesEverySec: 2,
		},
		Strategy: StrategyConfig{
			Name:       "ma_crossover",
			Qty:        "0.001",
			Leverage:   5,
			FastPeriod: 5,
			SlowPeriod: 20,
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
	def := Default()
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
	if cfg.Daemon.AutoTrade == nil {
		t := true
		cfg.Daemon.AutoTrade = &t
	}
	if cfg.Daemon.ReviewAt == "" {
		cfg.Daemon.ReviewAt = def.Daemon.ReviewAt
	}
	if cfg.Daemon.QuotesPath == "" {
		cfg.Daemon.QuotesPath = def.Daemon.QuotesPath
	}
	if cfg.Daemon.PaperDir == "" {
		cfg.Daemon.PaperDir = def.Daemon.PaperDir
	}
	if cfg.Daemon.ReviewsDir == "" {
		cfg.Daemon.ReviewsDir = def.Daemon.ReviewsDir
	}
	if cfg.Daemon.PersistQuotesEverySec <= 0 {
		cfg.Daemon.PersistQuotesEverySec = def.Daemon.PersistQuotesEverySec
	}
	if cfg.Strategy.Name == "" {
		cfg.Strategy.Name = def.Strategy.Name
	}
	if cfg.Strategy.Qty == "" {
		cfg.Strategy.Qty = def.Strategy.Qty
	}
	if cfg.Strategy.Leverage <= 0 {
		cfg.Strategy.Leverage = def.Strategy.Leverage
	}
	if cfg.Strategy.FastPeriod <= 0 {
		cfg.Strategy.FastPeriod = def.Strategy.FastPeriod
	}
	if cfg.Strategy.SlowPeriod <= 0 {
		cfg.Strategy.SlowPeriod = def.Strategy.SlowPeriod
	}
}
