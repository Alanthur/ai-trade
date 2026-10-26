package config

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

const Version = "0.6.0-hft-pack"

// Root is the application configuration loaded from YAML.
type Root struct {
	Market   MarketConfig   `yaml:"market"`
	Symbols  []string       `yaml:"symbols"`
	Paper    PaperConfig    `yaml:"paper"`
	Risk     RiskConfig     `yaml:"risk"`
	Timezone TimezoneConfig `yaml:"timezone"`
	Daemon   DaemonConfig   `yaml:"daemon"`
	// Strategy is the single-strategy mode (used when Strategies is empty).
	Strategy StrategyConfig `yaml:"strategy"`
	// Strategies enables concurrent multi-strategy paper books when non-empty.
	Strategies []StrategyConfig `yaml:"strategies"`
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
	// PaperDir holds fills/equity JSONL (or per-strategy subdirs in multi mode).
	PaperDir string `yaml:"paper_dir"`
	// ReviewsDir holds daily review artifacts.
	ReviewsDir string `yaml:"reviews_dir"`
	// PersistQuotesEvery is how often to flush quotes JSON (seconds; default 2).
	PersistQuotesEverySec int `yaml:"persist_quotes_every_sec"`
}

// StrategyConfig selects and parameterizes one replaceable short-horizon strategy.
type StrategyConfig struct {
	// Name: ma_crossover | tick_momentum | mean_reversion | range_breakout | manual
	Name string `yaml:"name"`
	// Qty is the paper order size as a decimal string.
	Qty string `yaml:"qty"`
	// Leverage for opens (capped by paper.max_leverage / risk).
	Leverage int `yaml:"leverage"`

	// MA crossover (1m closes)
	FastPeriod int `yaml:"fast_period"`
	SlowPeriod int `yaml:"slow_period"`

	// Tick / aggTrade momentum
	TickWindow  int     `yaml:"tick_window"`
	MomentumBPS float64 `yaml:"momentum_bps"`

	// Mark mean reversion
	MarkWindow   int     `yaml:"mark_window"`
	ReversionBPS float64 `yaml:"reversion_bps"`

	// Range breakout (1m high/low)
	RangeBars   int     `yaml:"range_bars"`
	BreakoutBPS float64 `yaml:"breakout_bps"`
}

// AutoTradeEnabled returns whether auto paper trading is on (default true).
func (d DaemonConfig) AutoTradeEnabled() bool {
	if d.AutoTrade == nil {
		return true
	}
	return *d.AutoTrade
}

// Default returns Phase-1 defaults with a multi-strategy HFT paper pack enabled.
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
		Strategies: []StrategyConfig{
			{
				Name: "ma_crossover", Qty: "0.001", Leverage: 5,
				FastPeriod: 5, SlowPeriod: 20,
			},
			{
				Name: "tick_momentum", Qty: "0.001", Leverage: 5,
				TickWindow: 20, MomentumBPS: 8,
			},
			{
				Name: "mean_reversion", Qty: "0.001", Leverage: 5,
				MarkWindow: 30, ReversionBPS: 12,
			},
			{
				Name: "range_breakout", Qty: "0.001", Leverage: 5,
				RangeBars: 15, BreakoutBPS: 5,
			},
		},
	}
}

// EnabledStrategies returns the strategies that should run.
// Non-empty Strategies wins; otherwise a single Strategy entry.
func EnabledStrategies(root Root) []StrategyConfig {
	if len(root.Strategies) > 0 {
		out := make([]StrategyConfig, 0, len(root.Strategies))
		for _, c := range root.Strategies {
			c = withStrategyDefaults(c, root.Strategy)
			if strings.TrimSpace(c.Name) == "" {
				continue
			}
			out = append(out, c)
		}
		return out
	}
	c := withStrategyDefaults(root.Strategy, Default().Strategy)
	if strings.TrimSpace(c.Name) == "" {
		c.Name = "ma_crossover"
	}
	return []StrategyConfig{c}
}

// Load reads YAML from path and merges with defaults for zero fields.
func Load(path string) (Root, error) {
	cfg := Default()
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, fmt.Errorf("read config: %w", err)
	}
	// Start from zero so empty strategies: [] can clear the default multi pack.
	loaded := Root{}
	if err := yaml.Unmarshal(data, &loaded); err != nil {
		return Default(), fmt.Errorf("parse config: %w", err)
	}
	cfg = mergeRoot(Default(), loaded)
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
		if _, statErr := os.Stat(path); os.IsNotExist(statErr) {
			return Default()
		}
		return cfg
	}
	return cfg
}

func mergeRoot(base, overlay Root) Root {
	out := base
	if overlay.Market.ID != "" {
		out.Market = overlay.Market
	}
	if len(overlay.Symbols) > 0 {
		out.Symbols = overlay.Symbols
	}
	if overlay.Paper.InitialEquityUSDT != 0 {
		out.Paper.InitialEquityUSDT = overlay.Paper.InitialEquityUSDT
	}
	if overlay.Paper.MaxLeverage != 0 {
		out.Paper.MaxLeverage = overlay.Paper.MaxLeverage
	}
	if overlay.Paper.TakerFeeRate != 0 {
		out.Paper.TakerFeeRate = overlay.Paper.TakerFeeRate
	}
	if overlay.Paper.SlippageBPS != 0 {
		out.Paper.SlippageBPS = overlay.Paper.SlippageBPS
	}
	if overlay.Risk.MaxDrawdownPct != 0 {
		out.Risk.MaxDrawdownPct = overlay.Risk.MaxDrawdownPct
	}
	if overlay.Risk.WarnDrawdownPct != 0 {
		out.Risk.WarnDrawdownPct = overlay.Risk.WarnDrawdownPct
	}
	if overlay.Timezone.DayCut != "" {
		out.Timezone = overlay.Timezone
	}
	if overlay.Daemon.AutoTrade != nil {
		out.Daemon.AutoTrade = overlay.Daemon.AutoTrade
	}
	if overlay.Daemon.ReviewAt != "" {
		out.Daemon.ReviewAt = overlay.Daemon.ReviewAt
	}
	if overlay.Daemon.QuotesPath != "" {
		out.Daemon.QuotesPath = overlay.Daemon.QuotesPath
	}
	if overlay.Daemon.PaperDir != "" {
		out.Daemon.PaperDir = overlay.Daemon.PaperDir
	}
	if overlay.Daemon.ReviewsDir != "" {
		out.Daemon.ReviewsDir = overlay.Daemon.ReviewsDir
	}
	if overlay.Daemon.PersistQuotesEverySec != 0 {
		out.Daemon.PersistQuotesEverySec = overlay.Daemon.PersistQuotesEverySec
	}
	if overlay.Strategy.Name != "" || overlay.Strategy.Qty != "" {
		out.Strategy = overlay.Strategy
	}
	// Explicit strategies key in YAML (including empty list) replaces defaults.
	// Detect via checking if overlay unmarshaled any strategies OR strategy-only mode:
	// We use a sentinel: if Strategies is nil and Strategy was set alone, keep defaults
	// unless file intentionally set strategies: []. yaml.v3 sets nil for missing key
	// and empty slice for []. So nil → keep default multi; non-nil → use overlay.
	if overlay.Strategies != nil {
		out.Strategies = overlay.Strategies
	}
	return out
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
	cfg.Strategy = withStrategyDefaults(cfg.Strategy, def.Strategy)
	for i := range cfg.Strategies {
		cfg.Strategies[i] = withStrategyDefaults(cfg.Strategies[i], def.Strategy)
	}
}

func withStrategyDefaults(c, def StrategyConfig) StrategyConfig {
	if c.Name == "" {
		c.Name = def.Name
	}
	if c.Qty == "" {
		c.Qty = def.Qty
	}
	if c.Leverage <= 0 {
		c.Leverage = def.Leverage
	}
	if c.FastPeriod <= 0 {
		c.FastPeriod = def.FastPeriod
	}
	if c.SlowPeriod <= 0 {
		c.SlowPeriod = def.SlowPeriod
	}
	if c.TickWindow <= 0 {
		c.TickWindow = 20
	}
	if c.MomentumBPS <= 0 {
		c.MomentumBPS = 8
	}
	if c.MarkWindow <= 0 {
		c.MarkWindow = 30
	}
	if c.ReversionBPS <= 0 {
		c.ReversionBPS = 12
	}
	if c.RangeBars <= 0 {
		c.RangeBars = 15
	}
	if c.BreakoutBPS < 0 {
		c.BreakoutBPS = 5
	}
	// BreakoutBPS == 0 is valid (exact high/low break).
	if c.BreakoutBPS == 0 && strings.EqualFold(c.Name, "range_breakout") {
		// leave 0
	} else if c.BreakoutBPS == 0 {
		c.BreakoutBPS = 5
	}
	return c
}
