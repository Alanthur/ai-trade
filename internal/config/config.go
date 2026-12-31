package config

import (
	"errors"
	"fmt"
	"math"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const Version = "0.39.0-paper-experiments"

// Root is the application configuration loaded from YAML.
type Root struct {
	SuperTrendTrials SuperTrendTrials `yaml:"supertrend_trials"`
	Market           MarketConfig     `yaml:"market"`
	Symbols          []string         `yaml:"symbols"`
	// SymbolSets names reusable tradeable lists (crypto, us_index). Strategies may
	// reference them via symbol_set. Expanded into Symbols for market-data subscribe.
	SymbolSets map[string][]string `yaml:"symbol_sets"`
	// Exchange selects one or more venues (binance|gate) + paper vs live execution (default auto → paper).
	Exchange ExchangeConfig `yaml:"exchange"`
	// Execution holds cross-cutting open/exit toggles (invert losers, etc.).
	Execution ExecutionConfig `yaml:"execution"`
	Paper     PaperConfig     `yaml:"paper"`
	Risk      RiskConfig      `yaml:"risk"`
	Timezone  TimezoneConfig  `yaml:"timezone"`
	Daemon    DaemonConfig    `yaml:"daemon"`
	// Strategy is the single-strategy mode (used when Strategies is empty).
	Strategy StrategyConfig `yaml:"strategy"`
	// Strategies enables concurrent multi-strategy paper books when non-empty.
	Strategies []StrategyConfig `yaml:"strategies"`
	// Signals configures news + Polymarket steering (paper only).
	Signals SignalsConfig `yaml:"signals"`
	// Charts configures 5m candlestick PNG rendering from live 1m bars.
	Charts ChartsConfig `yaml:"charts"`
	// USEquity configures free public US index/ETF lead polling for us_session_track.
	USEquity USEquityConfig `yaml:"us_equity"`
	// Regime is the central trend_up/trend_down/ranging classifier + strategy allowlists.
	// Primary = crypto (BTC) + optional news/poly blend. US-index opens use GEX instead.
	Regime RegimeGatingConfig `yaml:"regime"`
	// GEX configures dealer-gamma US-index regime (SPY/QQQ options); news-free for US path.
	GEX GEXConfig `yaml:"gex"`
	// Research holds PAPER learnable levers (#1–#6 from strategy-research survey). No funding/RL/LLM.
	Research ResearchConfig `yaml:"research"`
	// Telegram optional async trade fill notifications (open/close) to groups and/or DMs.
	Telegram TelegramConfig `yaml:"telegram"`
}

// TelegramConfig posts concise fill summaries via Bot API when enabled + credentials set.
// Prefer env over YAML (never commit real tokens).
// enabled=false OR empty token OR no destinations → no-op (daemon still runs).
// chat_id / dm_chat_id accept comma-separated values (spaces trimmed); empty entries ignored.
type TelegramConfig struct {
	// Enabled master latch (default false). Must be true AND non-empty token + ≥1 destination to push.
	Enabled *bool `yaml:"enabled"`
	// BotToken from @BotFather (prefer env).
	BotToken string `yaml:"bot_token"`
	// ChatID is group/supergroup chat id(s), often negative; comma-separated for multiple groups.
	ChatID string `yaml:"chat_id"`
	// DMChatID is personal DM chat id(s) (user id as chat_id); comma-separated for multiple people.
	DMChatID string `yaml:"dm_chat_id"`
	// BotTokenEnv default AITRADE_TELEGRAM_BOT_TOKEN.
	BotTokenEnv string `yaml:"bot_token_env"`
	// ChatIDEnv default AITRADE_TELEGRAM_CHAT_ID.
	ChatIDEnv string `yaml:"chat_id_env"`
	// DMChatIDEnv default AITRADE_TELEGRAM_DM_CHAT_ID (also accepts AITRADE_TELEGRAM_USER_ID as alias).
	DMChatIDEnv string `yaml:"dm_chat_id_env"`
	// TimeoutSec HTTP timeout for sendMessage (default 5).
	TimeoutSec int `yaml:"timeout_sec"`
}

// TelegramEnabled reports whether the YAML latch is on (default false).
func (t TelegramConfig) TelegramEnabled() bool {
	return t.Enabled != nil && *t.Enabled
}

// ExecutionConfig holds cross-cutting execution semantics shared by paper/live routers.
type ExecutionConfig struct {
	// InvertSignal flips open side (buy↔sell) and mirrors TP/SL for EVERY strategy.
	// Prefer per-strategy invert_signals for selective loser-as-contrarian mode.
	InvertSignal bool `yaml:"invert_signal"`
	// DirectionGate enforces one net open direction across all strategy books.
	// Same-direction opens stack; opposite opens compare scores (displace or reject).
	DirectionGate DirectionGateConfig `yaml:"direction_gate"`
}

// DirectionGateConfig is the global one-direction / score-displace gate (default ON).
// See docs/direction-score-gate-2026-11-16.md and docs/direction-score-research-2026-11-16.md.
type DirectionGateConfig struct {
	// Enabled master latch (default true). false → legacy multi-direction books allowed.
	Enabled *bool `yaml:"enabled"`
	// HeldAggregate how to combine scores of currently held opposing legs: "max" (default) or "sum".
	HeldAggregate string `yaml:"held_aggregate"`
	// InvertPenalty multiplies score for invert_signals books (Tier D; default 0.55).
	InvertPenalty float64 `yaml:"invert_penalty"`
	// NotionalWeight optional size term: score *= (1 + notional_weight * notional_usdt/1000). 0 = ignore size.
	NotionalWeight float64 `yaml:"notional_weight"`
	// RegimeAlignBonus multiplies when strategy class matches current regime (default 1.10).
	RegimeAlignBonus float64 `yaml:"regime_align_bonus"`
	// RegimeMisalignMult multiplies when strategy class mismatches regime (default 0.95).
	RegimeMisalignMult float64 `yaml:"regime_misalign_mult"`
	// ClassWeights per-strategy base multipliers (research tiers A>B>C). Missing → DefaultWeight.
	// These are BASE tiers only — final event score also multiplies timeframe + modifiers.
	ClassWeights map[string]float64 `yaml:"class_weights"`
	// DefaultWeight used when strategy id absent from ClassWeights (default 1.0).
	DefaultWeight float64 `yaml:"default_weight"`
	// TimeframeWeights map horizon labels → multipliers (5m < 1h < 4h < 1d).
	// Event score uses the signal's Horizon (per event), not a fixed strategy attribute.
	TimeframeWeights map[string]float64 `yaml:"timeframe_weights"`
	// StrategyHorizons default Horizon when Signal.Horizon is empty (strategy id → label).
	StrategyHorizons map[string]string `yaml:"strategy_horizons"`
	// DefaultHorizon used when both Signal.Horizon and StrategyHorizons miss (default "1m").
	DefaultHorizon string `yaml:"default_horizon"`
	// EventWeights optional per-event-key multipliers (catalog keys from scorable-signal-events).
	// Missing key → 1.0. Lets future catalogs boost/cut specific trigger events without code changes.
	EventWeights map[string]float64 `yaml:"event_weights"`
	// ScoreMode (#4): weighted (default) | equal | truncated_mean —对照 ensemble scoring.
	ScoreMode string `yaml:"score_mode"`
	// TruncatedMeanTrim fraction trimmed from each tail when ScoreMode=truncated_mean (default 0).
	TruncatedMeanTrim float64 `yaml:"truncated_mean_trim"`
}

// ScoreModeOrDefault returns weighted|equal|truncated_mean (default weighted).
func (d DirectionGateConfig) ScoreModeOrDefault() string {
	switch strings.ToLower(strings.TrimSpace(d.ScoreMode)) {
	case "equal", "equal_weight", "eq":
		return "equal"
	case "truncated_mean", "trim", "trimmed_mean":
		return "truncated_mean"
	default:
		return "weighted"
	}
}

// DirectionGateEnabled reports whether the global one-direction gate is on (default true).
func (d DirectionGateConfig) DirectionGateEnabled() bool {
	if d.Enabled == nil {
		return true
	}
	return *d.Enabled
}

// HeldAggregateMode returns "max" or "sum" (default max).
func (d DirectionGateConfig) HeldAggregateMode() string {
	switch strings.ToLower(strings.TrimSpace(d.HeldAggregate)) {
	case "sum":
		return "sum"
	default:
		return "max"
	}
}

// InvertPenaltyOrDefault returns the invert demotion multiplier (default 0.55).
func (d DirectionGateConfig) InvertPenaltyOrDefault() float64 {
	if d.InvertPenalty <= 0 {
		return 0.55
	}
	return d.InvertPenalty
}

// RegimeAlignBonusOrDefault returns the regime-align multiplier (default 1.10).
func (d DirectionGateConfig) RegimeAlignBonusOrDefault() float64 {
	if d.RegimeAlignBonus <= 0 {
		return 1.10
	}
	return d.RegimeAlignBonus
}

// RegimeMisalignMultOrDefault returns the regime-misalign multiplier (default 0.95).
func (d DirectionGateConfig) RegimeMisalignMultOrDefault() float64 {
	if d.RegimeMisalignMult <= 0 {
		return 0.95
	}
	return d.RegimeMisalignMult
}

// DefaultWeightOrDefault returns the fallback class weight (default 1.0).
func (d DirectionGateConfig) DefaultWeightOrDefault() float64 {
	if d.DefaultWeight <= 0 {
		return 1.0
	}
	return d.DefaultWeight
}

// ClassWeightFor returns the configured class weight for a strategy id.
func (d DirectionGateConfig) ClassWeightFor(strategyID string) float64 {
	if d.ClassWeights != nil {
		if w, ok := d.ClassWeights[strategyID]; ok && w > 0 {
			return w
		}
	}
	return d.DefaultWeightOrDefault()
}

// TimeframeWeightFor returns the horizon multiplier (default 0.80 when unknown).
func (d DirectionGateConfig) TimeframeWeightFor(horizon string) float64 {
	h := NormalizeHorizon(horizon)
	if d.TimeframeWeights != nil {
		if w, ok := d.TimeframeWeights[h]; ok && w > 0 {
			return w
		}
		if w, ok := d.TimeframeWeights["default"]; ok && w > 0 {
			return w
		}
	}
	if w, ok := DefaultTimeframeWeights()[h]; ok {
		return w
	}
	return 0.80
}

// ResolveHorizon picks Signal.Horizon, else strategy default, else DefaultHorizon.
func (d DirectionGateConfig) ResolveHorizon(strategyID, signalHorizon string) string {
	if h := NormalizeHorizon(signalHorizon); h != "" && h != "default" {
		return h
	}
	if d.StrategyHorizons != nil {
		if h := NormalizeHorizon(d.StrategyHorizons[strategyID]); h != "" {
			return h
		}
	}
	if h := NormalizeHorizon(d.DefaultHorizon); h != "" {
		return h
	}
	return "1m"
}

// ResolveEventKey returns Signal.EventKey or "<strategy>/<horizon>".
func (d DirectionGateConfig) ResolveEventKey(strategyID, signalEventKey, horizon string) string {
	if k := strings.TrimSpace(signalEventKey); k != "" {
		return k
	}
	h := d.ResolveHorizon(strategyID, horizon)
	return strategyID + "/" + h
}

// EventWeightFor returns catalog event multiplier (default 1.0).
func (d DirectionGateConfig) EventWeightFor(eventKey string) float64 {
	if d.EventWeights == nil || strings.TrimSpace(eventKey) == "" {
		return 1.0
	}
	if w, ok := d.EventWeights[eventKey]; ok && w > 0 {
		return w
	}
	return 1.0
}

// NormalizeHorizon lowercases and trims a horizon label.
func NormalizeHorizon(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}

// DefaultDirectionGateWeights returns research-tier A/B/C base weights (invert via InvertPenalty).
// These are bases only — each open event multiplies by its own timeframe/horizon weight.
func DefaultDirectionGateWeights() map[string]float64 {
	return map[string]float64{
		// Tier A — trend / breakout (co-moving BTC/ETH/index directional judgment)
		"supertrend":        1.40,
		"donchian_breakout": 1.35,
		"range_breakout":    1.30,
		// Tier B — momentum / event
		"ma_crossover":      1.10,
		"ema_cross":         1.10,
		"us_session_track":  1.10,
		"macd_cross":        1.05,
		"macro_event_scalp": 1.05,
		"poly_news":         1.00,
		// Tier C — MR / short-horizon / fade (weak portfolio displacers)
		"short_term_reversal": 0.90,
		"overnight_fade":      0.90,
		"bollinger_bounce":    0.85,
		"mean_reversion":      0.80,
		"rsi_reversion":       0.80,
		"tick_momentum":       0.75,
	}
}

// DefaultTimeframeWeights: shorter horizons weigh less for portfolio displacement
// (5m < 1h < 4h < 1d). Tunable via YAML.
func DefaultTimeframeWeights() map[string]float64 {
	return map[string]float64{
		"tick":    0.55,
		"1m":      0.70,
		"5m":      0.85,
		"15m":     0.95,
		"1h":      1.10,
		"4h":      1.35,
		"1d":      1.55,
		"event":   1.00,
		"default": 0.80,
	}
}

// DefaultStrategyHorizons maps strategy id → default Signal horizon when unset.
func DefaultStrategyHorizons() map[string]string {
	return map[string]string{
		"tick_momentum":       "tick",
		"ma_crossover":        "1m",
		"ema_cross":           "1m",
		"macd_cross":          "1m",
		"supertrend":          "1m",
		"donchian_breakout":   "1m",
		"range_breakout":      "1m",
		"bollinger_bounce":    "1m",
		"mean_reversion":      "1m",
		"rsi_reversion":       "1m",
		"poly_news":           "event",
		"macro_event_scalp":   "event",
		"us_session_track":    "15m",
		"short_term_reversal": "15m",
		"overnight_fade":      "1d",
	}
}

// DefaultEventWeights returns Phase-1 catalog event_id multipliers
// (docs/scorable-signal-events-2026-11-16.md relative bands).
func DefaultEventWeights() map[string]float64 {
	return map[string]float64{
		"supertrend.flip_long":      1.15,
		"supertrend.flip_short":     1.15,
		"donchian.break_high":       1.15,
		"donchian.break_low":        1.15,
		"range.break_high":          1.12,
		"range.break_low":           1.12,
		"ma.golden_cross":           1.00,
		"ma.death_cross":            1.00,
		"ema.golden_cross":          1.00,
		"ema.death_cross":           1.00,
		"macd.golden_cross":         1.00,
		"macd.death_cross":          1.00,
		"us_session.rth_lead_long":  1.00,
		"us_session.rth_lead_short": 1.00,
		"macro.fomc_window":         1.05,
		"macro.cpi_window":          1.00,
		"macro.nfp_window":          1.00,
		"macro.fed_speech_window":   1.00,
		"macro.ppi_window":          0.95,
		"macro.pce_window":          0.95,
		"macro.other_window":        0.90,
		"poly.news_poly_aligned":    1.00,
		"str.open_impulse_fade":     0.90,
		"overnight.rth_close_fade":  0.90,
		"overnight.next_day_fade":   0.90,
		"overnight.weekend_fade":    0.90,
		"boll.touch_lower_fade":     0.90,
		"boll.touch_upper_fade":     0.90,
		"rsi.extreme_oversold":      0.90,
		"rsi.extreme_overbought":    0.90,
		"mr.mark_stretch_long":      0.85,
		"mr.mark_stretch_short":     0.85,
		"tick.momentum_burst_up":    0.85,
		"tick.momentum_burst_down":  0.85,
	}
}

// defaultDirectionGate returns the ON-by-default global direction gate.
func defaultDirectionGate() DirectionGateConfig {
	on := true
	return DirectionGateConfig{
		Enabled:            &on,
		HeldAggregate:      "max",
		InvertPenalty:      0.55,
		NotionalWeight:     0,
		RegimeAlignBonus:   1.10,
		RegimeMisalignMult: 0.95,
		ClassWeights:       DefaultDirectionGateWeights(),
		DefaultWeight:      1.0,
		TimeframeWeights:   DefaultTimeframeWeights(),
		StrategyHorizons:   DefaultStrategyHorizons(),
		DefaultHorizon:     "1m",
		EventWeights:       DefaultEventWeights(),
	}
}

// ExchangeConfig controls paper vs live order routing across pluggable venues.
// Conservative default: venues=[binance,gate], mode=auto, live_trading_enabled=false,
// empty keys → PAPER for every venue.
//
// Asset split (2026-11-17): Binance = BTC/ETH only; Gate = US-index CFD only.
// Each venue may override Mode / LiveTradingEnabled independently so operators can
// run e.g. crypto PAPER + Gate CFD LIVE (or the reverse) without a global-only switch.
// Prefer env secrets over YAML (never commit real keys).
type ExchangeConfig struct {
	// Venues is the preferred multi-select list (binance | gate). Orders route to
	// the intersection of these, the strategy allowlist (if set), and symbol support.
	// Empty → fall back to a one-element list from Name (backward compatible).
	Venues []string `yaml:"venues"`
	// Name is the legacy single-select venue id (binance | gate, default binance).
	// Used when Venues is empty; still kept in sync as the primary/banner default.
	Name string `yaml:"name"`
	// Mode: auto | paper | live (default auto). Default for venues that omit their own mode.
	Mode string `yaml:"mode"`
	// LiveTradingEnabled is the default safety latch inherited by venues that omit their own.
	// Live on a venue still requires that venue's latch (or this default) AND non-empty keys.
	LiveTradingEnabled bool              `yaml:"live_trading_enabled"`
	Binance            BinanceKeysConfig `yaml:"binance"`
	// Gate US-index CFD adapter (crypto BTC/ETH stays on Binance). Empty keys → PAPER.
	Gate GateKeysConfig `yaml:"gate"`
}

// VenueMode returns the effective mode for a venue (per-venue override or global).
func (e ExchangeConfig) VenueMode(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "binance":
		if m := strings.TrimSpace(e.Binance.Mode); m != "" {
			return m
		}
	case "gate":
		if m := strings.TrimSpace(e.Gate.Mode); m != "" {
			return m
		}
	}
	return e.Mode
}

// VenueLiveTradingEnabled returns the effective LIVE latch for a venue.
// Per-venue pointer overrides the global default when set.
func (e ExchangeConfig) VenueLiveTradingEnabled(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "binance":
		if e.Binance.LiveTradingEnabled != nil {
			return *e.Binance.LiveTradingEnabled
		}
	case "gate":
		if e.Gate.LiveTradingEnabled != nil {
			return *e.Gate.LiveTradingEnabled
		}
	}
	return e.LiveTradingEnabled
}

// EnabledVenues returns the normalized, de-duplicated venue list after per-venue
// enabled filters. Prefer Venues; if empty, treat Name as a one-element list (legacy).
// exchange.<venue>.enabled:false excludes that venue even when listed in venues.
func (e ExchangeConfig) EnabledVenues() []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(e.Venues)+1)
	add := func(raw string) {
		n := strings.ToLower(strings.TrimSpace(raw))
		if n == "" {
			return
		}
		if _, ok := seen[n]; ok {
			return
		}
		if !e.venueEnabled(n) {
			return
		}
		seen[n] = struct{}{}
		out = append(out, n)
	}
	for _, v := range e.Venues {
		add(v)
	}
	if len(out) == 0 {
		add(e.Name)
	}
	if len(out) == 0 {
		// Name/venues filtered out entirely → fall back to binance when it is enabled.
		if e.venueEnabled("binance") {
			out = []string{"binance"}
		}
	}
	return out
}

func (e ExchangeConfig) venueEnabled(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "gate":
		return e.Gate.IsEnabled()
	case "binance":
		return e.Binance.IsEnabled()
	default:
		return true
	}
}

// BinanceKeysConfig holds optional YAML keys (prefer env) for USDT-M trading.
// Binance book = crypto BTC/ETH only (not US indices).
type BinanceKeysConfig struct {
	// Enabled filters this venue out of EnabledVenues when explicitly false.
	// nil / omitted → true (listed venues participate).
	Enabled *bool `yaml:"enabled"`
	// Mode optional per-venue override: auto | paper | live (empty → inherit exchange.mode).
	Mode string `yaml:"mode"`
	// LiveTradingEnabled optional per-venue latch (nil → inherit exchange.live_trading_enabled).
	LiveTradingEnabled *bool  `yaml:"live_trading_enabled"`
	APIKey             string `yaml:"api_key"`
	APISecret          string `yaml:"api_secret"`
	APIKeyEnv          string `yaml:"api_key_env"`    // default BINANCE_API_KEY
	APISecretEnv       string `yaml:"api_secret_env"` // default BINANCE_API_SECRET
	// UseTestnet forces futures testnet REST hosts when true.
	UseTestnet bool `yaml:"use_testnet"`
}

// IsEnabled reports whether this venue may participate (default true).
func (b BinanceKeysConfig) IsEnabled() bool {
	return b.Enabled == nil || *b.Enabled
}

// GateKeysConfig holds optional YAML keys (prefer env) for Gate.io.
// Routing book = US-index TradFi CFD only (SPY/QQQ/DIA → US500/NAS100/US30).
// Crypto BTC/ETH stays on Binance — Gate futures mapping is not used for order routing.
type GateKeysConfig struct {
	// Enabled filters this venue out of EnabledVenues when explicitly false.
	// nil / omitted → true. LIVE still needs keys + this venue's latch (or global).
	Enabled *bool `yaml:"enabled"`
	// Mode optional per-venue override: auto | paper | live (empty → inherit exchange.mode).
	Mode string `yaml:"mode"`
	// LiveTradingEnabled optional per-venue latch (nil → inherit exchange.live_trading_enabled).
	LiveTradingEnabled *bool  `yaml:"live_trading_enabled"`
	APIKey             string `yaml:"api_key"`
	APISecret          string `yaml:"api_secret"`
	APIKeyEnv          string `yaml:"api_key_env"`    // default GATE_API_KEY
	APISecretEnv       string `yaml:"api_secret_env"` // default GATE_API_SECRET
	// Settle is retained for Gate REST construction (unused for CFD-only routing).
	Settle string `yaml:"settle"`
	// UseTestnet forces Gate testnet REST hosts when true.
	UseTestnet bool `yaml:"use_testnet"`
	// CFDEnabled gates LIVE Gate TradFi/CFD paths for US indices (default true).
	// MapSymbol still maps SPYUSDT→US500 etc. for paper routing when false;
	// LIVE PlaceMarket on CFD symbols errors if explicitly false.
	CFDEnabled *bool `yaml:"cfd_enabled"`
}

// CFDOn reports whether Gate CFD LIVE paths are enabled (default true).
func (g GateKeysConfig) CFDOn() bool {
	return g.CFDEnabled == nil || *g.CFDEnabled
}

// IsEnabled reports whether this venue may participate (default true).
func (g GateKeysConfig) IsEnabled() bool {
	return g.Enabled == nil || *g.Enabled
}

// RegimeGatingConfig is the central market-regime engine (default refresh 60s).
// Price structure (EMA sep / ATR / BB width on marks or 5m closes) is blended with
// Polymarket+news steering bias; weights are documented here and in default.yaml.
// Commit uses dead-zone keep-prev + confirm_refreshes + Schmitt score_enter/exit.
type RegimeGatingConfig struct {
	// Enabled: nil/true = gate opens by allowlist; false = legacy per-strategy dual-MA only.
	Enabled *bool `yaml:"enabled"`
	// RefreshSec recomputes raw candidate every N seconds (default 60). Allowlist updates on commit only.
	RefreshSec int `yaml:"refresh_sec"`
	// FlattenOnFlip: true = reduce-only close mismatched books on flip; false (default) = block new opens only.
	FlattenOnFlip bool `yaml:"flatten_on_flip"`

	// PriceWeight vs PolyNewsWeight: blend of structure vs foresight (default 0.80 / 0.20).
	PriceWeight    float64 `yaml:"price_weight"`
	PolyNewsWeight float64 `yaml:"poly_news_weight"`

	FastWindow  int     `yaml:"fast_window"`
	SlowWindow  int     `yaml:"slow_window"`
	TrendSepBPS float64 `yaml:"trend_sep_bps"`
	ChopSepBPS  float64 `yaml:"chop_sep_bps"`
	ATRWindow   int     `yaml:"atr_window"`
	ATRTrendMin float64 `yaml:"atr_trend_min"`
	BBPeriod    int     `yaml:"bb_period"`
	BBWidthChop float64 `yaml:"bb_width_chop"`

	// ConfirmRefreshes: consecutive matching candidates before commit (default 3).
	ConfirmRefreshes int `yaml:"confirm_refreshes"`
	// ScoreEnter / ScoreExit: Schmitt thresholds on blended score (enter trend |s|>=H, exit |s|<=L).
	ScoreEnter float64 `yaml:"score_enter"`
	ScoreExit  float64 `yaml:"score_exit"`

	// Allow maps regime → strategy ids allowed to open. Empty list = deny all for that regime.
	Allow map[string][]string `yaml:"allow"`
}

// RegimeEnabled reports whether central regime gating is on (default true).
func (r RegimeGatingConfig) RegimeEnabled() bool {
	if r.Enabled == nil {
		return true
	}
	return *r.Enabled
}

// GEXConfig drives US-index vol-vs-trend gating from options dealer gamma (GEX).
// Crypto keeps regime + news/poly; US fails closed to price_structure (never news).
type GEXConfig struct {
	Enabled *bool `yaml:"enabled"`
	// Provider: cboe (default; free delayed CDN, no API key). yahoo crumb is flaky — not default.
	Provider string `yaml:"provider"`
	// Symbols are ETF option underlyings (SPY≈S&P500, QQQ≈Nasdaq-100).
	Symbols []string `yaml:"symbols"`
	// MaxDTEDays keeps nearest ~1 week expiries (0 = include expiry day).
	MaxDTEDays int `yaml:"max_dte_days"`
	// PollSec refresh interval (default 300).
	PollSec int `yaml:"poll_sec"`
	// PersistDir stores latest.json + daily JSONL under data/ (paper-safe).
	PersistDir string `yaml:"persist_dir"`
	// PositiveThreshold / NegativeThreshold on net GEX (USD per 1% move). Default 0.
	PositiveThreshold float64 `yaml:"positive_threshold"`
	NegativeThreshold float64 `yaml:"negative_threshold"`
	// ConfirmRefreshes hysteresis before committing US regime (default 2).
	ConfirmRefreshes int `yaml:"confirm_refreshes"`
	// FlipBandPct: half-band around gamma flip as % of spot (default 0.20).
	// Spot inside [flip−band, flip+band] keeps the committed regime (anti-chatter).
	FlipBandPct float64 `yaml:"flip_band_pct"`
	// FlipBandPoints: absolute half-band in underlying points; when > 0 overrides pct.
	FlipBandPoints float64 `yaml:"flip_band_points"`
	// PersistRegime: restore last committed US regime across restarts (default true).
	PersistRegime *bool `yaml:"persist_regime"`
	// Fallback: price_structure (default) | unknown. Never news/poly for US.
	Fallback string `yaml:"fallback"`
	// Allow maps ranging|trend|trend_up|trend_down|unknown → strategy ids for US opens.
	Allow map[string][]string `yaml:"allow"`
}

// GEXEnabled reports whether US GEX gating is on (default true).
func (g GEXConfig) GEXEnabled() bool {
	if g.Enabled == nil {
		return true
	}
	return *g.Enabled
}

// PersistRegimeEnabled reports whether last US regime is restored (default true).
func (g GEXConfig) PersistRegimeEnabled() bool {
	if g.PersistRegime == nil {
		return true
	}
	return *g.PersistRegime
}

// USEquityConfig is the Phase-1 US cash-session lead (signal only; still crypto paper).
type USEquityConfig struct {
	// Enabled: nil/true = poll when us_session_track book present; false = never poll.
	Enabled *bool `yaml:"enabled"`
	// Provider: yahoo (default, no API key) | finnhub (optional; needs api_key_env).
	Provider string `yaml:"provider"`
	// Symbols are ETF/index proxies (Yahoo tickers), e.g. SPY, QQQ.
	Symbols []string `yaml:"symbols"`
	// LookbackMin is the short-horizon return window in minutes.
	LookbackMin int `yaml:"lookback_min"`
	// ReturnBPS is the abs avg-return threshold for risk-on/off.
	ReturnBPS float64 `yaml:"return_bps"`
	// UseEMACross optionally requires fast/slow EMA agreement on the first symbol.
	UseEMACross *bool `yaml:"use_ema_cross"`
	EMAFast     int   `yaml:"ema_fast"`
	EMASlow     int   `yaml:"ema_slow"`
	// PollSec is the Yahoo/Finnhub poll interval during RTH (outside RTH: idle heartbeat).
	PollSec int `yaml:"poll_sec"`
	// APIKeyEnv is only needed for provider=finnhub (e.g. FINNHUB_API_KEY). Yahoo needs none.
	APIKeyEnv string `yaml:"api_key_env"`
}

// USEquityEnabled reports whether US equity lead polling is on (default true).
func (u USEquityConfig) USEquityEnabled() bool {
	if u.Enabled == nil {
		return true
	}
	return *u.Enabled
}

// EMACrossEnabled reports whether EMA confirmation is on (default true).
func (u USEquityConfig) EMACrossEnabled() bool {
	if u.UseEMACross == nil {
		return true
	}
	return *u.UseEMACross
}

type MarketConfig struct {
	// ID e.g. binance_usdm_mainnet_public
	ID string `yaml:"id"`
}

// defaultExchange returns conservative paper-first exchange settings.
func defaultExchange() ExchangeConfig {
	return ExchangeConfig{
		Venues:             []string{"binance"},
		Name:               "binance",
		Mode:               "auto",
		LiveTradingEnabled: false,
		Binance: BinanceKeysConfig{
			APIKey:       "",
			APISecret:    "",
			APIKeyEnv:    "BINANCE_API_KEY",
			APISecretEnv: "BINANCE_API_SECRET",
			UseTestnet:   false,
		},
		Gate: GateKeysConfig{
			APIKey:       "",
			APISecret:    "",
			APIKeyEnv:    "GATE_API_KEY",
			APISecretEnv: "GATE_API_SECRET",
			Settle:       "usdt",
			UseTestnet:   false,
		},
	}
}

type PaperConfig struct {
	InitialEquityUSDT float64 `yaml:"initial_equity_usdt"`
	MaxLeverage       int     `yaml:"max_leverage"`
	// TakerFeeRate e.g. 0.0004 = 0.04%
	TakerFeeRate float64 `yaml:"taker_fee_rate"`
	// SlippageBPS one-way slippage in basis points (e.g. 4)
	SlippageBPS float64 `yaml:"slippage_bps"`
	// MinCloseAbsPnLUSDT: skip reduce/close/flip when |realized| < this (default 10; 0 disables).
	// Pointer so YAML can explicitly set 0. Bypassed by stop_loss_bps / take_profit_bps (see helpers).
	MinCloseAbsPnLUSDT *float64 `yaml:"min_close_abs_pnl_usdt"`
	// MinHoldSec: block ALL closes until position held this many seconds (default 60; 0 disables).
	// No emergency stop before min hold except optional hard liquidation (not implemented in paper).
	MinHoldSec *int `yaml:"min_hold_sec"`
	// MinOpenMoveUSDT: size open qty so move_usdt >= this within book margin×leverage (default 8; 0 disables).
	MinOpenMoveUSDT *float64 `yaml:"min_open_move_usdt"`
	// MinOpenTargetPnLUSDT: optional soft size-up within margin so qty*mark*(min_edge_bps/1e4) >= this
	// (default 0 = off; prefer min_open_move_usdt). Legacy AT-11 size-up key.
	MinOpenTargetPnLUSDT *float64 `yaml:"min_open_target_pnl_usdt"`
	// MinEdgeBPS is the assumed edge (bps) for soft size-up and poly_news open-move proxy (default 18).
	// Should exceed taker RT (~8 bps fee + ~8 bps slip) so size-up is not fee-negative by construction.
	MinEdgeBPS *float64 `yaml:"min_edge_bps"`
	// MaxNotionalUSDT caps mark*qty on opens (default 6000; 0 disables). Prevents 100x size-up
	// from always filling max margin — RT fees stay << expected edge dollars.
	MaxNotionalUSDT *float64 `yaml:"max_notional_usdt"`
	// MaxDailyLossUSDT: per-strategy calendar-day realized PnL floor; at/under −this, pause new opens
	// until next local day cut (or auto-reset). Default 80; 0 disables.
	MaxDailyLossUSDT *float64 `yaml:"max_daily_loss_usdt"`
	// StopLossBPS: primary stop — unrealized/realized loss vs notional in bps (default 40; 0 off).
	// Should be ≥ round-trip fee+slip (~16 bps). Can close even when |pnl| < min_close_abs_pnl_usdt.
	StopLossBPS *float64 `yaml:"stop_loss_bps"`
	// TakeProfitBPS: primary take-profit in bps of notional (default 80; 0 off). Asymmetric vs stop.
	TakeProfitBPS *float64 `yaml:"take_profit_bps"`
	// StopLossAbsPnLUSDT: deprecated as primary; optional abs USDT stop (default 0 = off). Prefer stop_loss_bps.
	StopLossAbsPnLUSDT *float64 `yaml:"stop_loss_abs_pnl_usdt"`
	// TakeProfitAbsPnLUSDT: optional abs USDT TP (default 0 = off). Prefer take_profit_bps.
	TakeProfitAbsPnLUSDT *float64 `yaml:"take_profit_abs_pnl_usdt"`
	// PauseFundingAbs: skip new opens when |lastFundingRate| >= this (e.g. 0.0005 = 5 bps/8h). 0 disables.
	PauseFundingAbs *float64 `yaml:"pause_funding_abs"`
	// FundingPollSec how often to refresh public premiumIndex (default 60).
	FundingPollSec int `yaml:"funding_poll_sec"`
	// AutoResetOnBlock: test-mode soft trip — when pool DD / depleted equity blocks opens,
	// write a segment review, archive books, and reset to initial_equity_usdt in-process (default true).
	// When false, preserve hard-block (opens stay rejected until manual intervention).
	AutoResetOnBlock *bool `yaml:"auto_reset_on_block"`
	// AutoResetCooldownSec minimum seconds between auto-resets (default 300).
	AutoResetCooldownSec int `yaml:"auto_reset_cooldown_sec"`
	// AutoResetConsecutiveRejects: fire after this many consecutive pool-DD (or margin) rejects (default 5).
	AutoResetConsecutiveRejects int `yaml:"auto_reset_consecutive_rejects"`
}

// MaxNotionalFloor returns the open notional cap in USDT (default 6000; 0 disables).
func (p PaperConfig) MaxNotionalFloor() float64 {
	if p.MaxNotionalUSDT != nil {
		return *p.MaxNotionalUSDT
	}
	return 6000
}

// MaxDailyLossFloor returns per-strategy day loss pause threshold (default 80; 0 disables).
func (p PaperConfig) MaxDailyLossFloor() float64 {
	if p.MaxDailyLossUSDT != nil {
		return *p.MaxDailyLossUSDT
	}
	return 80
}

// AutoResetEnabled reports whether paper auto-reset is on (default true for continuous paper testing).
func (p PaperConfig) AutoResetEnabled() bool {
	if p.AutoResetOnBlock == nil {
		return true
	}
	return *p.AutoResetOnBlock
}

// AutoResetCooldown returns the cooldown between resets (default 300s).
func (p PaperConfig) AutoResetCooldown() time.Duration {
	sec := p.AutoResetCooldownSec
	if sec <= 0 {
		sec = 300
	}
	return time.Duration(sec) * time.Second
}

// AutoResetRejectThreshold returns consecutive reject count before reset (default 5; min 1).
func (p PaperConfig) AutoResetRejectThreshold() int {
	n := p.AutoResetConsecutiveRejects
	if n <= 0 {
		return 5
	}
	return n
}

// CloseAbsPnLFloor returns the close gate in USDT (default 10).
func (p PaperConfig) CloseAbsPnLFloor() float64 {
	if p.MinCloseAbsPnLUSDT != nil {
		return *p.MinCloseAbsPnLUSDT
	}
	return 10
}

// OpenMoveFloor returns the open-move gate in USDT (default 8; 0 disables).
func (p PaperConfig) OpenMoveFloor() float64 {
	if p.MinOpenMoveUSDT != nil {
		return *p.MinOpenMoveUSDT
	}
	return 8
}

// OpenTargetPnL returns the optional soft size-up target in USDT (default 0 = off).
func (p PaperConfig) OpenTargetPnL() float64 {
	if p.MinOpenTargetPnLUSDT != nil {
		return *p.MinOpenTargetPnLUSDT
	}
	return 0
}

// EdgeBPS returns the assumed move in bps for soft size-up / poly_news proxy (default 18).
func (p PaperConfig) EdgeBPS() float64 {
	if p.MinEdgeBPS != nil {
		return *p.MinEdgeBPS
	}
	return 18
}

// MinHoldDuration returns the minimum hold time (default 120s; 0 disables).
func (p PaperConfig) MinHoldDuration() time.Duration {
	sec := 120
	if p.MinHoldSec != nil {
		sec = *p.MinHoldSec
	}
	if sec <= 0 {
		return 0
	}
	return time.Duration(sec) * time.Second
}

// StopLossBPSFloor returns stop-loss in bps of notional (default 40; 0 disables).
func (p PaperConfig) StopLossBPSFloor() float64 {
	if p.StopLossBPS != nil {
		return *p.StopLossBPS
	}
	return 40
}

// TakeProfitBPSFloor returns take-profit in bps of notional (default 80; 0 disables).
func (p PaperConfig) TakeProfitBPSFloor() float64 {
	if p.TakeProfitBPS != nil {
		return *p.TakeProfitBPS
	}
	return 80
}

// StopLossFloor returns optional abs USDT stop (default 0 = off; prefer StopLossBPSFloor).
func (p PaperConfig) StopLossFloor() float64 {
	if p.StopLossAbsPnLUSDT != nil {
		return *p.StopLossAbsPnLUSDT
	}
	return 0
}

// TakeProfitFloor returns optional abs USDT take-profit (default 0 = off; prefer TakeProfitBPSFloor).
func (p PaperConfig) TakeProfitFloor() float64 {
	if p.TakeProfitAbsPnLUSDT != nil {
		return *p.TakeProfitAbsPnLUSDT
	}
	return 0
}

// FundingPauseAbs returns |funding| threshold to pause opens (default 0.0005; 0 disables).
func (p PaperConfig) FundingPauseAbs() float64 {
	if p.PauseFundingAbs != nil {
		return *p.PauseFundingAbs
	}
	return 0.0005
}

func float64Ptr(v float64) *float64 { return &v }
func intPtr(v int) *int             { return &v }
func boolPtr(v bool) *bool          { return &v }

type RiskConfig struct {
	MaxConsecutiveLosses  int     `yaml:"max_consecutive_losses"`
	LossPauseHours        int     `yaml:"loss_pause_hours"`
	MaxBookDrawdownPct    float64 `yaml:"max_book_drawdown_pct"`
	MaxSymbolNotionalUSDT float64 `yaml:"max_symbol_notional_usdt"`
	MaxMarkAgeSec         int     `yaml:"max_mark_age_sec"`
	StopBypassMinHold     bool    `yaml:"stop_bypass_min_hold"`
	MaxDrawdownPct        float64 `yaml:"max_drawdown_pct"`
	WarnDrawdownPct       float64 `yaml:"warn_drawdown_pct"`
}

type TimezoneConfig struct {
	// DayCut: "local" uses the machine local timezone for daily cut.
	DayCut string `yaml:"day_cut"`
}

// DaemonConfig controls the single long-running process.
type DaemonConfig struct {
	// AutoTrade enables strategy → paper order routing (default true).
	AutoTrade *bool `yaml:"auto_trade"`
	// ReviewAt is local HH:MM for yesterday's review (default "00:01").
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

// ChartsConfig controls higher-interval OHLC aggregation and PNG rendering.
type ChartsConfig struct {
	// Enabled master switch (default true).
	Enabled *bool `yaml:"enabled"`
	// Interval e.g. "5m" (default 5m).
	Interval string `yaml:"interval"`
	// RenderEvery e.g. "2h" — wall-clock chart window length + schedule cadence (default 2h).
	// Scheduler fires at each window end + 1m (e.g. 17:01 for the 15:00–17:00 window).
	RenderEvery string `yaml:"render_every"`
	// Lookback is OHLC retention only (memory + JSONL), not the candle count on a chart.
	// Default 48 (≥ one 2h/5m window of 24 bars). Charts draw open_time ∈ [windowStart, windowEnd).
	Lookback int `yaml:"lookback"`
	// OutputDir for PNG files (default data/charts).
	OutputDir string `yaml:"output_dir"`
	// PersistDir optional JSONL of sealed OHLC only (default data/klines/5m). Empty disables.
	PersistDir string `yaml:"persist_dir"`
	// ColorStyle: "ashare" = up red / down green (default); "western" = up green / down red.
	ColorStyle string `yaml:"color_style"`
}

// ChartsEnabled returns whether PNG chart scheduling/rendering is on (default false).
// 5m OHLC aggregation may still run for regime even when this is false.
func (c ChartsConfig) ChartsEnabled() bool {
	if c.Enabled == nil {
		return false
	}
	return *c.Enabled
}

// SignalsConfig controls news/Polymarket polling and strategy steering.
type SignalsConfig struct {
	// Enabled master switch (default true when section present; Default() enables).
	Enabled *bool `yaml:"enabled"`
	// Dir persists JSONL + latest.json (default data/signals).
	Dir        string                  `yaml:"dir"`
	News       NewsSignalsConfig       `yaml:"news"`
	Polymarket PolymarketSignalsConfig `yaml:"polymarket"`
	Steering   SteeringConfig          `yaml:"steering"`
}

// NewsSignalsConfig selects a news provider.
type NewsSignalsConfig struct {
	Enabled *bool `yaml:"enabled"`
	// Provider: rss | cryptopanic | auto (default auto).
	Provider string `yaml:"provider"`
	// PollIntervalSec default 300.
	PollIntervalSec int `yaml:"poll_interval_sec"`
	// APIKeyEnv is the env var holding CryptoPanic auth token (default CRYPTOPANIC_AUTH_TOKEN).
	APIKeyEnv string `yaml:"api_key_env"`
	// RSSFeeds optional override list.
	RSSFeeds []string `yaml:"rss_feeds"`
	Limit    int      `yaml:"limit"`
}

// PolymarketSignalsConfig configures Gamma public search.
type PolymarketSignalsConfig struct {
	Enabled         *bool    `yaml:"enabled"`
	PollIntervalSec int      `yaml:"poll_interval_sec"`
	Keywords        []string `yaml:"keywords"`
	Limit           int      `yaml:"limit"`
	// BaseURL override (default https://gamma-api.polymarket.com).
	BaseURL string `yaml:"base_url"`
}

// SteeringConfig maps signals → strategy weights / size.
type SteeringConfig struct {
	PolyObserveOnly bool    `yaml:"poly_observe_only"`
	Enabled         *bool   `yaml:"enabled"`
	PollIntervalSec int     `yaml:"poll_interval_sec"`
	MinNewsAbsScore float64 `yaml:"min_news_abs_score"`
	PolyYesBullish  float64 `yaml:"poly_yes_bullish"`
	PolyYesBearish  float64 `yaml:"poly_yes_bearish"`
	SizeMultMin     float64 `yaml:"size_mult_min"`
	SizeMultMax     float64 `yaml:"size_mult_max"`
	AlignBoost      float64 `yaml:"align_boost"`
	// RejectAgainstBias hard-skips opens that fight a clear long/short bias
	// (bias=short + buy, or bias=long + sell). Neutral never rejects.
	// 11/10 default false → soft size damp via steerSignal × size_mult_min; nil fallback still true.
	RejectAgainstBias *bool `yaml:"reject_against_bias"`
}

// RejectAgainstBiasEnabled reports whether opposite-bias opens are hard-skipped.
// Explicit default in Default() is false (soft damp); nil fallback remains true for legacy overlays.
func (s SteeringConfig) RejectAgainstBiasEnabled() bool {
	if s.RejectAgainstBias == nil {
		return true
	}
	return *s.RejectAgainstBias
}

// SignalsEnabled returns whether the signals subsystem is on (default true).
func (s SignalsConfig) SignalsEnabled() bool {
	if s.Enabled == nil {
		return true
	}
	return *s.Enabled
}

// StrategyConfig selects and parameterizes one replaceable short-horizon strategy.
type StrategyConfig struct {
	MinEdgeOverCostBPS *float64 `yaml:"min_edge_over_cost_bps"`
	ObserveOnlySymbols []string `yaml:"observe_only_symbols"`
	MirrorExits        *bool    `yaml:"mirror_exits"`
	ConfirmBreakout    bool     `yaml:"confirm_breakout"`
	// Name: ma_crossover | tick_momentum | mean_reversion | range_breakout | poly_news |
	// rsi_reversion | bollinger_bounce | ema_cross | macd_cross | donchian_breakout | supertrend |
	// us_session_track | short_term_reversal | overnight_fade | macro_event_scalp | manual
	Name string `yaml:"name"`
	// Enabled: nil/true = run; false = keep YAML entry but skip book (preferred over delete).
	Enabled *bool `yaml:"enabled"`
	// Qty is the paper order size as a decimal string.
	Qty string `yaml:"qty"`
	// Leverage for opens (capped by paper.max_leverage / risk).
	Leverage int `yaml:"leverage"`

	// MA / EMA crossover (1m closes)
	FastPeriod int `yaml:"fast_period"`
	SlowPeriod int `yaml:"slow_period"`

	// Tick / aggTrade momentum
	TickWindow  int     `yaml:"tick_window"`
	MomentumBPS float64 `yaml:"momentum_bps"`

	// Mark mean reversion
	MarkWindow   int     `yaml:"mark_window"`
	ReversionBPS float64 `yaml:"reversion_bps"`

	// Range / Donchian breakout (1m high/low)
	RangeBars   int     `yaml:"range_bars"`
	BreakoutBPS float64 `yaml:"breakout_bps"`

	// RSI reversion
	RSIPeriod       int     `yaml:"rsi_period"`
	RSIOversold     float64 `yaml:"rsi_oversold"`
	RSIOverbought   float64 `yaml:"rsi_overbought"`
	SlowMAPeriod    int     `yaml:"slow_ma_period"`
	UseSlowMAFilter bool    `yaml:"use_slow_ma_filter"`

	// Bollinger bounce
	BollPeriod   int     `yaml:"boll_period"`
	BollStdDev   float64 `yaml:"boll_std_dev"`
	MinBandwidth float64 `yaml:"min_bandwidth"`

	// MACD (falls back to fast_period/slow_period when unset)
	MACDFast        int  `yaml:"macd_fast"`
	MACDSlow        int  `yaml:"macd_slow"`
	MACDSignal      int  `yaml:"macd_signal"`
	MACDRequireZero bool `yaml:"macd_require_zero"`

	// Donchian (falls back to range_bars)
	DonchianPeriod int `yaml:"donchian_period"`
	// DonchianVotePeriods (#3): multi-lookback vote into one signal; empty → single Period.
	DonchianVotePeriods []int `yaml:"donchian_vote_periods"`
	// DonchianVoteMin minimum agreeing windows (default: majority of VotePeriods).
	DonchianVoteMin int `yaml:"donchian_vote_min"`

	// SuperTrend
	SuperTrendPeriod int     `yaml:"supertrend_period"`
	SuperTrendMult   float64 `yaml:"supertrend_mult"`

	// Short-term reversal / US-open fade (SPY·QQQ lead → crypto paper)
	OpenWindowMin      int     `yaml:"open_window_min"`
	FadeUntilMin       int     `yaml:"fade_until_min"`
	MinFadeAfterMin    int     `yaml:"min_fade_after_min"`
	ImpulseBPS         float64 `yaml:"impulse_bps"`
	ReversalFrac       float64 `yaml:"reversal_frac"`
	PullbackBPS        float64 `yaml:"pullback_bps"`
	FlowWindow         int     `yaml:"flow_window"`
	RequireFlowConfirm *bool   `yaml:"require_flow_confirm"`
	BuyRatioMin        float64 `yaml:"buy_ratio_min"`
	SupportLookback    int     `yaml:"support_lookback"` // reserved / unused by STR

	// Overnight fade / next-day reversal after large prior ET-day move
	LargeMoveBPS        float64 `yaml:"large_move_bps"`
	LeadMoveBPS         float64 `yaml:"lead_move_bps"`
	LeadCalmBPS         float64 `yaml:"lead_calm_bps"`
	LeadCalmTriggerBPS  float64 `yaml:"lead_calm_trigger_bps"`
	LeadLookbackDays    int     `yaml:"lead_lookback_days"`
	UseCryptoDay        *bool   `yaml:"use_crypto_day"`
	UseLeadDay          *bool   `yaml:"use_lead_day"`
	RequireBoth         *bool   `yaml:"require_both"`
	EntryStartMin       int     `yaml:"entry_start_min"`
	EntryEndMin         int     `yaml:"entry_end_min"`
	WeekendEntry        *bool   `yaml:"weekend_entry"`
	CloseEntry          *bool   `yaml:"close_entry"`
	CloseWindowMin      int     `yaml:"close_window_min"`
	FridayThresholdMult float64 `yaml:"friday_threshold_mult"`
	FridaySizeMult      float64 `yaml:"friday_size_mult"`
	SundayExitHourET    int     `yaml:"sunday_exit_hour_et"`
	SundayExitMinET     int     `yaml:"sunday_exit_min_et"`
	MaxOpensPerDay      int     `yaml:"max_opens_per_day"`

	// Macro event scalp (US CPI/NFP/FOMC/Fed Chair speech windows → index/crypto paper)
	PostWindowSec      int     `yaml:"post_window_sec"`
	PrePadSec          int     `yaml:"pre_pad_sec"`
	MaxHoldSec         int     `yaml:"max_hold_sec"`
	MinNewsAbsScore    float64 `yaml:"min_news_abs_score"`
	LeadConfirmBPS     float64 `yaml:"lead_confirm_bps"`
	RequireLeadConfirm *bool   `yaml:"require_lead_confirm"`
	RequireAligned     *bool   `yaml:"require_aligned"`
	CalendarPath       string  `yaml:"calendar_path"`
	OneSymbolPerEvent  *bool   `yaml:"one_symbol_per_event"`
	EnableFedSpeech    *bool   `yaml:"enable_fed_speech"`
	SpeechWindowSec    int     `yaml:"speech_window_sec"`
	RequireSpeechTone  *bool   `yaml:"require_speech_tone"`

	// CooldownSec min seconds between fires per symbol (0 → strategy default; <0 disables).
	CooldownSec int `yaml:"cooldown_sec"`
	// LossCooldownSec extra pause after a losing close (0 → strategy default; <0 disables).
	LossCooldownSec int `yaml:"loss_cooldown_sec"`
	// DisableRegimeGate turns off dual-MA trend/chop gating for this strategy.
	DisableRegimeGate bool `yaml:"disable_regime_gate"`

	// MinOpenMoveUSDT overrides paper.min_open_move_usdt for this strategy (nil = inherit).
	MinOpenMoveUSDT *float64 `yaml:"min_open_move_usdt"`
	// MaxNotionalUSDT overrides paper.max_notional_usdt for this strategy (nil = inherit).
	MaxNotionalUSDT *float64 `yaml:"max_notional_usdt"`
	// MaxDailyLossUSDT overrides paper.max_daily_loss_usdt for this strategy (nil = inherit).
	MaxDailyLossUSDT *float64 `yaml:"max_daily_loss_usdt"`
	// StopLossBPS overrides paper.stop_loss_bps for this strategy (nil = inherit).
	// Applied before invert mirror (invert swaps with TakeProfitBPS).
	StopLossBPS *float64 `yaml:"stop_loss_bps"`
	// TakeProfitBPS overrides paper.take_profit_bps for this strategy (nil = inherit).
	// Applied before invert mirror — e.g. take_profit_bps:60 + invert → stop_loss=60.
	TakeProfitBPS *float64 `yaml:"take_profit_bps"`
	// OneSymbolOpen: when true, reject a new open if this book already holds any other symbol.
	// Used by us_session_track to block BTC+ETH same-window stacks (nil/false = off).
	OneSymbolOpen *bool `yaml:"one_symbol_open"`
	// RejectAgainstBias: when true, hard-skip opens that fight a clear steering long/short
	// bias for this book only (overrides global signals.steering.reject_against_bias=false
	// soft-damp path). nil/false = inherit global soft against-soft size damp.
	RejectAgainstBias *bool `yaml:"reject_against_bias"`
	// InvertSignals: treat this strategy as a contrarian indicator — flip open side
	// (buy↔sell) and mirror exit thresholds (paper stop_loss_bps ↔ take_profit_bps,
	// and abs stop ↔ abs TP when set). nil/false = normal direction. OR'd with
	// execution.invert_signal. First-pass: mark recent autopsy loss leaders statically;
	// future: auto-list from rolling review stats.
	InvertSignals *bool `yaml:"invert_signals"`

	// Symbols is an explicit tradeable allowlist for this book (wins over symbol_set).
	Symbols []string `yaml:"symbols"`
	// SymbolSet names a root.symbol_sets entry (crypto | us_index | all). Empty → name default:
	// overnight_fade / short_term_reversal / macro_event_scalp → us_index; else crypto.
	// Use "all" (crypto∪us_index) so indicator strategies can trade US indices via config.
	SymbolSet string `yaml:"symbol_set"`

	// Venues optionally scopes this strategy to a subset of exchange.venues
	// (e.g. [binance, gate] for us_index TradFi+CFD). Empty = all configured venues
	// that MapSymbol/support the symbol.
	Venues []string `yaml:"venues"`
	// Exchange is a singular legacy/alias for a one-element venues allowlist
	// (e.g. exchange: binance). Ignored when Venues is non-empty.
	Exchange string `yaml:"exchange"`
}

// VenueAllowlist returns the normalized strategy venue filter.
// Empty means "all configured venues that support the symbol".
func (s StrategyConfig) VenueAllowlist() []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(s.Venues)+1)
	add := func(raw string) {
		n := strings.ToLower(strings.TrimSpace(raw))
		if n == "" {
			return
		}
		if _, ok := seen[n]; ok {
			return
		}
		seen[n] = struct{}{}
		out = append(out, n)
	}
	for _, v := range s.Venues {
		add(v)
	}
	if len(out) == 0 {
		add(s.Exchange)
	}
	return out
}

// OneSymbolOpenEnabled reports whether this strategy allows only one open symbol at a time.
func (s StrategyConfig) OneSymbolOpenEnabled() bool {
	return s.OneSymbolOpen != nil && *s.OneSymbolOpen
}

// RejectAgainstBiasEnabled reports whether this strategy hard-skips against-steer opens.
func (s StrategyConfig) RejectAgainstBiasEnabled() bool {
	return s.RejectAgainstBias != nil && *s.RejectAgainstBias
}

// MirrorExitsEnabled preserves the legacy exit swap unless explicitly disabled.
func (s StrategyConfig) MirrorExitsEnabled(exec ExecutionConfig) bool {
	return s.InvertSignalsEnabled(exec) && (s.MirrorExits == nil || *s.MirrorExits)
}

// InvertSignalsEnabled reports whether this strategy flips the open side.
// Global execution.invert_signal forces all strategies; else honor per-strategy flag.
func (s StrategyConfig) InvertSignalsEnabled(exec ExecutionConfig) bool {
	if exec.InvertSignal {
		return true
	}
	return s.InvertSignals != nil && *s.InvertSignals
}

// MirrorExitThresholds swaps stop/take-profit levels for invert mode
// (原止损→我们止盈, 原止盈→我们止损).
func MirrorExitThresholds(stop, take float64) (mirroredStop, mirroredTake float64) {
	return take, stop
}

// IsEnabled reports whether the strategy should run (default true).
func (s StrategyConfig) IsEnabled() bool {
	if s.Enabled == nil {
		return true
	}
	return *s.Enabled
}

// OpenMoveFloor returns this strategy's open-move gate, falling back to paper when unset.
func (s StrategyConfig) OpenMoveFloor(paper PaperConfig) float64 {
	if s.MinOpenMoveUSDT != nil {
		return *s.MinOpenMoveUSDT
	}
	return paper.OpenMoveFloor()
}

// MaxNotionalFloor returns this strategy's notional cap, falling back to paper when unset.
func (s StrategyConfig) MaxNotionalFloor(paper PaperConfig) float64 {
	if s.MaxNotionalUSDT != nil {
		return *s.MaxNotionalUSDT
	}
	return paper.MaxNotionalFloor()
}

// MaxDailyLossFloor returns this strategy's day-loss pause, falling back to paper when unset.
func (s StrategyConfig) MaxDailyLossFloor(paper PaperConfig) float64 {
	if s.MaxDailyLossUSDT != nil {
		return *s.MaxDailyLossUSDT
	}
	return paper.MaxDailyLossFloor()
}

// StopLossBPSFloor returns this strategy's stop-loss bps, falling back to paper when unset.
func (s StrategyConfig) StopLossBPSFloor(paper PaperConfig) float64 {
	if s.StopLossBPS != nil {
		return *s.StopLossBPS
	}
	return paper.StopLossBPSFloor()
}

// TakeProfitBPSFloor returns this strategy's take-profit bps, falling back to paper when unset.
func (s StrategyConfig) TakeProfitBPSFloor(paper PaperConfig) float64 {
	if s.TakeProfitBPS != nil {
		return *s.TakeProfitBPS
	}
	return paper.TakeProfitBPSFloor()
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
		Market:     MarketConfig{ID: "binance_usdm_mainnet_public"},
		Symbols:    []string{"BTCUSDT", "ETHUSDT", "SPYUSDT", "QQQUSDT", "DIAUSDT"},
		SymbolSets: BuiltinSymbolSets(),
		Exchange:   defaultExchange(),
		Execution: ExecutionConfig{
			InvertSignal:  false,
			DirectionGate: defaultDirectionGate(),
		},
		Research: defaultResearch(),
		Paper: PaperConfig{
			InitialEquityUSDT:           500,
			MaxLeverage:                 100,
			TakerFeeRate:                0.0004,
			SlippageBPS:                 4,
			MinCloseAbsPnLUSDT:          float64Ptr(10),
			MinHoldSec:                  intPtr(120),
			MinOpenMoveUSDT:             float64Ptr(8),
			MinOpenTargetPnLUSDT:        float64Ptr(0),
			MinEdgeBPS:                  float64Ptr(18),
			MaxNotionalUSDT:             float64Ptr(6000),
			MaxDailyLossUSDT:            float64Ptr(80),
			StopLossBPS:                 float64Ptr(40),
			TakeProfitBPS:               float64Ptr(80),
			StopLossAbsPnLUSDT:          float64Ptr(0),
			TakeProfitAbsPnLUSDT:        float64Ptr(0),
			PauseFundingAbs:             float64Ptr(0.0005),
			FundingPollSec:              60,
			AutoResetOnBlock:            boolPtr(true),
			AutoResetCooldownSec:        300,
			AutoResetConsecutiveRejects: 5,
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
			ReviewAt:              "00:01",
			QuotesPath:            "data/latest_quotes.json",
			PaperDir:              "data/paper",
			ReviewsDir:            "data/reviews",
			PersistQuotesEverySec: 2,
		},
		Strategy: StrategyConfig{
			Name:       "ma_crossover",
			Qty:        "0.001",
			Leverage:   100,
			FastPeriod: 8,
			SlowPeriod: 34,
		},
		Strategies: []StrategyConfig{
			{
				// symbol_set all = crypto ∪ us_index (SPY/QQQ/DIA) via config, not clone.
				Name: "ma_crossover", Qty: "0.001", Leverage: 100,
				SymbolSet: SymbolSetAll, Venues: []string{"binance", "gate"},
				FastPeriod: 8, SlowPeriod: 34,
			},
			{
				// 11/10 autopsy loss leader → invert (contrarian) for PAPER sample.
				// 11/27 P0: crypto-only + longer loss cooldown; hard-reject against-steer.
				Name: "tick_momentum", Qty: "0.001", Leverage: 100,
				SymbolSet: SymbolSetCrypto, Venues: []string{"binance", "gate"},
				InvertSignals: boolPtr(true), RejectAgainstBias: boolPtr(true),
				TickWindow: 28, MomentumBPS: 20, CooldownSec: 150, LossCooldownSec: 600,
			},
			{
				// 11/10 autopsy loss leader → invert.
				Name: "mean_reversion", Qty: "0.001", Leverage: 100,
				SymbolSet: SymbolSetAll, Venues: []string{"binance", "gate"},
				InvertSignals: boolPtr(true),
				MarkWindow:    45, ReversionBPS: 30, CooldownSec: 180, LossCooldownSec: 360,
			},
			{
				// Re-enabled 11/11 (was config-disabled to decorrelate vs donchian).
				Name: "range_breakout", Qty: "0.001", Leverage: 100, Enabled: boolPtr(true),
				SymbolSet: SymbolSetAll, Venues: []string{"binance", "gate"},
				RangeBars: 20, BreakoutBPS: 14, CooldownSec: 180, LossCooldownSec: 300,
			},
			{
				// Crypto-news steered — stay on crypto book (not US index).
				Name: "poly_news", Qty: "0.001", Leverage: 100,
				SymbolSet: SymbolSetCrypto,
			},
			// Quant pack: full six enabled (rsi/ema/macd/donch + bollinger + supertrend).
			{
				// Winner / ranging gate — keep normal direction (no invert).
				Name: "rsi_reversion", Qty: "0.001", Leverage: 100, Enabled: boolPtr(true),
				SymbolSet: SymbolSetAll, Venues: []string{"binance", "gate"},
				RSIPeriod: 14, RSIOversold: 25, RSIOverbought: 75,
				UseSlowMAFilter: true, SlowMAPeriod: 50,
				CooldownSec: 300, LossCooldownSec: 600,
			},
			{
				Name: "ema_cross", Qty: "0.001", Leverage: 100,
				SymbolSet: SymbolSetAll, Venues: []string{"binance", "gate"},
				FastPeriod: 12, SlowPeriod: 26, CooldownSec: 120, LossCooldownSec: 180,
			},
			{
				// 11/10 autopsy worst single leg → invert.
				Name: "macd_cross", Qty: "0.001", Leverage: 100,
				SymbolSet: SymbolSetAll, Venues: []string{"binance", "gate"},
				InvertSignals: boolPtr(true),
				MACDFast:      12, MACDSlow: 26, MACDSignal: 9, MACDRequireZero: true,
				CooldownSec: 180, LossCooldownSec: 300,
			},
			{
				Name: "donchian_breakout", Qty: "0.001", Leverage: 100,
				SymbolSet: SymbolSetAll, Venues: []string{"binance", "gate"},
				DonchianPeriod: 20, BreakoutBPS: 12, CooldownSec: 180, LossCooldownSec: 300,
			},
			{
				Name: "bollinger_bounce", Qty: "0.001", Leverage: 100, Enabled: boolPtr(true),
				SymbolSet: SymbolSetAll, Venues: []string{"binance", "gate"},
				BollPeriod: 20, BollStdDev: 2, MinBandwidth: 0.006,
				CooldownSec: 120, LossCooldownSec: 240,
			},
			{
				// 11/27 P0: one_symbol_open + hard-reject against-steer (stop dual-leg SL spray).
				Name: "supertrend", Qty: "0.001", Leverage: 100, Enabled: boolPtr(true),
				SymbolSet: SymbolSetAll, Venues: []string{"binance", "gate"},
				OneSymbolOpen: boolPtr(true), RejectAgainstBias: boolPtr(true),
				SuperTrendPeriod: 10, SuperTrendMult: 3,
				CooldownSec: 120, LossCooldownSec: 180,
			},
			{
				// 11/10 winner — US lead → crypto paper; stay crypto (not index orders).
				Name: "us_session_track", Qty: "0.001", Leverage: 100,
				SymbolSet:   SymbolSetCrypto,
				CooldownSec: 180, LossCooldownSec: 300,
			},
			{
				// US-open fade (ORR / morning-gap style) → Gate CFD us_index; own book.
				Name: "short_term_reversal", Qty: "0.01", Leverage: 100, Enabled: boolPtr(true),
				SymbolSet:     SymbolSetUSIndex,
				Venues:        []string{"gate"}, // US-index Gate CFD only
				OpenWindowMin: 15, FadeUntilMin: 30, MinFadeAfterMin: 5,
				ImpulseBPS: 18, ReversalFrac: 0.35, PullbackBPS: 8,
				FlowWindow: 30, BuyRatioMin: 0.52, RequireFlowConfirm: boolPtr(true),
				CooldownSec: 180, LossCooldownSec: 300,
			},
			{
				// Prior ET-day large-move → next-day / weekend fade on Gate CFD us_index; own book.
				Name: "overnight_fade", Qty: "0.01", Leverage: 100, Enabled: boolPtr(true),
				SymbolSet:    SymbolSetUSIndex,
				Venues:       []string{"gate"}, // US-index Gate CFD only
				LargeMoveBPS: 200, LeadMoveBPS: 200,
				LeadCalmBPS: 50, LeadCalmTriggerBPS: 100, LeadLookbackDays: 3,
				EntryStartMin: 0, EntryEndMin: 90,
				FridayThresholdMult: 0.85, FridaySizeMult: 1.15,
				WeekendEntry: boolPtr(true),
				CloseEntry:   boolPtr(true), CloseWindowMin: 15,
				SundayExitHourET: 20, SundayExitMinET: 0,
				MaxOpensPerDay: 1,
				CooldownSec:    300, LossCooldownSec: 600,
			},
			{
				// US macro event scalp (CPI/NFP/FOMC/Fed Chair speech) on Gate CFD us_index — own book.
				Name: "macro_event_scalp", Qty: "0.01", Leverage: 100, Enabled: boolPtr(true),
				SymbolSet:     SymbolSetUSIndex,
				Venues:        []string{"gate"}, // US-index Gate CFD only
				PostWindowSec: 900, PrePadSec: 30, MaxHoldSec: 600,
				MinNewsAbsScore: 0.12, LeadConfirmBPS: 8,
				RequireLeadConfirm: boolPtr(false), RequireAligned: boolPtr(false),
				CalendarPath:      "data/macro/calendar.json",
				OneSymbolPerEvent: boolPtr(true),
				EnableFedSpeech:   boolPtr(true), SpeechWindowSec: 1200, RequireSpeechTone: boolPtr(true),
				CooldownSec: 120, LossCooldownSec: 300,
			},
		},
		Signals:  defaultSignals(),
		Charts:   defaultCharts(),
		USEquity: defaultUSEquity(),
		Regime:   defaultRegime(),
		GEX:      defaultGEX(),
		Telegram: defaultTelegram(),
	}
}

func defaultTelegram() TelegramConfig {
	off := false
	return TelegramConfig{
		Enabled:     &off,
		BotToken:    "",
		ChatID:      "",
		DMChatID:    "",
		BotTokenEnv: "AITRADE_TELEGRAM_BOT_TOKEN",
		ChatIDEnv:   "AITRADE_TELEGRAM_CHAT_ID",
		DMChatIDEnv: "AITRADE_TELEGRAM_DM_CHAT_ID",
		TimeoutSec:  5,
	}
}

func defaultRegime() RegimeGatingConfig {
	on := true
	trendPack := []string{
		"ma_crossover", "ema_cross", "macd_cross", "donchian_breakout",
		"range_breakout", "tick_momentum", "us_session_track", "poly_news", "supertrend",
		"short_term_reversal", "overnight_fade", "macro_event_scalp",
	}
	rangePack := []string{"mean_reversion", "rsi_reversion", "bollinger_bounce", "short_term_reversal", "overnight_fade", "macro_event_scalp"}
	return RegimeGatingConfig{
		Enabled:          &on,
		RefreshSec:       60,
		FlattenOnFlip:    false,
		PriceWeight:      0.80,
		PolyNewsWeight:   0.20,
		FastWindow:       20,
		SlowWindow:       60,
		TrendSepBPS:      14,
		ChopSepBPS:       3,
		ATRWindow:        20,
		ATRTrendMin:      0.0005,
		BBPeriod:         20,
		BBWidthChop:      0.008,
		ConfirmRefreshes: 3,
		ScoreEnter:       0.45,
		ScoreExit:        0.25,
		Allow: map[string][]string{
			"trend_up":   append([]string(nil), trendPack...),
			"trend_down": append([]string(nil), trendPack...),
			"ranging":    append([]string(nil), rangePack...),
			"unknown":    {},
		},
	}
}

func defaultGEX() GEXConfig {
	on := true
	trendPack := []string{
		"ma_crossover", "ema_cross", "macd_cross", "donchian_breakout",
		"range_breakout", "supertrend",
		"short_term_reversal", "overnight_fade", "macro_event_scalp",
	}
	rangePack := []string{
		"mean_reversion", "rsi_reversion", "bollinger_bounce",
		"short_term_reversal", "overnight_fade", "macro_event_scalp",
	}
	return GEXConfig{
		Enabled:           &on,
		Provider:          "cboe",
		Symbols:           []string{"SPY", "QQQ"},
		MaxDTEDays:        7,
		PollSec:           300,
		PersistDir:        "data/gex",
		PositiveThreshold: 0,
		NegativeThreshold: 0,
		ConfirmRefreshes:  2,
		FlipBandPct:       0.20,
		FlipBandPoints:    0,
		PersistRegime:     &on,
		Fallback:          "price_structure",
		Allow: map[string][]string{
			"trend_up":   append([]string(nil), trendPack...),
			"trend_down": append([]string(nil), trendPack...),
			"trend":      append([]string(nil), trendPack...),
			"ranging":    append([]string(nil), rangePack...),
			"unknown":    {},
		},
	}
}

func defaultUSEquity() USEquityConfig {
	on := true
	return USEquityConfig{
		Enabled:     &on,
		Provider:    "yahoo",
		Symbols:     []string{"SPY", "QQQ", "DIA"},
		LookbackMin: 15,
		// 11/04 tighten 12→18; 11/06 loosen 18→14; 11/10 sample-gather 14→12.
		ReturnBPS:   12,
		UseEMACross: &on,
		EMAFast:     5,
		EMASlow:     12,
		PollSec:     60,
		// Finnhub free tier optional fallback — set provider: finnhub + api_key_env.
		APIKeyEnv: "FINNHUB_API_KEY",
	}
}

func defaultCharts() ChartsConfig {
	off := false
	return ChartsConfig{
		Enabled:     &off, // PNG scheduler off; 5m OHLC agg still used by regime
		Interval:    "5m",
		RenderEvery: "2h",
		Lookback:    48,
		OutputDir:   "data/charts",
		PersistDir:  "data/klines/5m",
		ColorStyle:  "ashare",
	}
}

func defaultSignals() SignalsConfig {
	on := true
	return SignalsConfig{
		Enabled: &on,
		Dir:     "data/signals",
		News: NewsSignalsConfig{
			Enabled:         &on,
			Provider:        "auto",
			PollIntervalSec: 300,
			APIKeyEnv:       "CRYPTOPANIC_AUTH_TOKEN",
			Limit:           40,
		},
		Polymarket: PolymarketSignalsConfig{
			Enabled:         &on,
			PollIntervalSec: 180,
			Keywords:        []string{"bitcoin", "ethereum", "BTC", "ETH", "crypto"},
			Limit:           25,
		},
		Steering: SteeringConfig{
			Enabled:         &on,
			PollIntervalSec: 60,
			MinNewsAbsScore: 0.15,
			PolyYesBullish:  0.58,
			PolyYesBearish:  0.42,
			SizeMultMin:     0.4,
			SizeMultMax:     1.0,
			AlignBoost:      0.2,
			// 11/10 sample-gather: soft size damp (steerSignal × size_mult_min) instead of hard skip.
			RejectAgainstBias: boolPtr(false),
		},
	}
}

// EnabledStrategies returns the strategies that should run.
// Non-empty Strategies wins; otherwise a single Strategy entry.
// Entries with enabled: false are skipped (config flag preferred over delete).
func EnabledStrategies(root Root) []StrategyConfig {
	if len(root.Strategies) > 0 {
		out := make([]StrategyConfig, 0, len(root.Strategies))
		for _, c := range root.Strategies {
			c = withStrategyDefaults(c, root.Strategy)
			if strings.TrimSpace(c.Name) == "" || !c.IsEnabled() {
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
	if !c.IsEnabled() {
		return nil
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
	if err := cfg.SuperTrendTrials.Validate(); err != nil {
		return cfg, err
	}
	n, hours := cfg.Risk.MaxConsecutiveLosses, cfg.Risk.LossPauseHours
	if n < 0 || hours < 0 || (n == 0) != (hours == 0) || hours > int(math.MaxInt64/(2*time.Hour)) {
		return cfg, fmt.Errorf("risk: set max_consecutive_losses and loss_pause_hours to positive values together, or both zero")
	}
	for _, s := range append([]StrategyConfig{cfg.Strategy}, cfg.Strategies...) {
		if edge := s.MinEdgeOverCostBPS; edge != nil && (*edge < 0 || math.IsNaN(*edge) || math.IsInf(*edge, 0)) {
			return cfg, fmt.Errorf("strategy %s: invalid min_edge_over_cost_bps", s.Name)
		}
	}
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
	out.SuperTrendTrials = overlay.SuperTrendTrials
	if overlay.Market.ID != "" {
		out.Market = overlay.Market
	}
	if len(overlay.Symbols) > 0 {
		out.Symbols = overlay.Symbols
	}
	if len(overlay.SymbolSets) > 0 {
		if out.SymbolSets == nil {
			out.SymbolSets = map[string][]string{}
		}
		for k, v := range overlay.SymbolSets {
			if len(v) == 0 {
				continue
			}
			out.SymbolSets[k] = append([]string(nil), v...)
		}
	}
	out.Exchange = mergeExchange(out.Exchange, overlay.Exchange)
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
	if overlay.Paper.MinCloseAbsPnLUSDT != nil {
		out.Paper.MinCloseAbsPnLUSDT = overlay.Paper.MinCloseAbsPnLUSDT
	}
	if overlay.Paper.MinHoldSec != nil {
		out.Paper.MinHoldSec = overlay.Paper.MinHoldSec
	}
	if overlay.Paper.MinOpenMoveUSDT != nil {
		out.Paper.MinOpenMoveUSDT = overlay.Paper.MinOpenMoveUSDT
	}
	if overlay.Paper.MinOpenTargetPnLUSDT != nil {
		out.Paper.MinOpenTargetPnLUSDT = overlay.Paper.MinOpenTargetPnLUSDT
	}
	if overlay.Paper.MinEdgeBPS != nil {
		out.Paper.MinEdgeBPS = overlay.Paper.MinEdgeBPS
	}
	if overlay.Paper.MaxNotionalUSDT != nil {
		out.Paper.MaxNotionalUSDT = overlay.Paper.MaxNotionalUSDT
	}
	if overlay.Paper.MaxDailyLossUSDT != nil {
		out.Paper.MaxDailyLossUSDT = overlay.Paper.MaxDailyLossUSDT
	}
	if overlay.Paper.StopLossBPS != nil {
		out.Paper.StopLossBPS = overlay.Paper.StopLossBPS
	}
	if overlay.Paper.TakeProfitBPS != nil {
		out.Paper.TakeProfitBPS = overlay.Paper.TakeProfitBPS
	}
	if overlay.Paper.StopLossAbsPnLUSDT != nil {
		out.Paper.StopLossAbsPnLUSDT = overlay.Paper.StopLossAbsPnLUSDT
	}
	if overlay.Paper.TakeProfitAbsPnLUSDT != nil {
		out.Paper.TakeProfitAbsPnLUSDT = overlay.Paper.TakeProfitAbsPnLUSDT
	}
	if overlay.Paper.PauseFundingAbs != nil {
		out.Paper.PauseFundingAbs = overlay.Paper.PauseFundingAbs
	}
	if overlay.Paper.FundingPollSec != 0 {
		out.Paper.FundingPollSec = overlay.Paper.FundingPollSec
	}
	if overlay.Paper.AutoResetOnBlock != nil {
		out.Paper.AutoResetOnBlock = overlay.Paper.AutoResetOnBlock
	}
	if overlay.Paper.AutoResetCooldownSec != 0 {
		out.Paper.AutoResetCooldownSec = overlay.Paper.AutoResetCooldownSec
	}
	if overlay.Paper.AutoResetConsecutiveRejects != 0 {
		out.Paper.AutoResetConsecutiveRejects = overlay.Paper.AutoResetConsecutiveRejects
	}
	out.Risk.MaxConsecutiveLosses = overlay.Risk.MaxConsecutiveLosses
	out.Risk.LossPauseHours = overlay.Risk.LossPauseHours
	out.Risk.MaxBookDrawdownPct = overlay.Risk.MaxBookDrawdownPct
	out.Risk.MaxSymbolNotionalUSDT = overlay.Risk.MaxSymbolNotionalUSDT
	out.Risk.MaxMarkAgeSec = overlay.Risk.MaxMarkAgeSec
	out.Risk.StopBypassMinHold = overlay.Risk.StopBypassMinHold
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
	out.Signals = mergeSignals(out.Signals, overlay.Signals)
	out.Charts = mergeCharts(out.Charts, overlay.Charts)
	out.USEquity = mergeUSEquity(out.USEquity, overlay.USEquity)
	out.Regime = mergeRegime(out.Regime, overlay.Regime)
	out.GEX = mergeGEX(out.GEX, overlay.GEX)
	out.Research = mergeResearch(out.Research, overlay.Research)
	out.Telegram = mergeTelegram(out.Telegram, overlay.Telegram)
	out.Execution = mergeExecution(out.Execution, overlay.Execution)
	return out
}

func mergeExecution(base, overlay ExecutionConfig) ExecutionConfig {
	out := base
	// InvertSignal is bool; honor explicit true from overlay (default remains false).
	if overlay.InvertSignal {
		out.InvertSignal = true
	}
	out.DirectionGate = mergeDirectionGate(out.DirectionGate, overlay.DirectionGate)
	return out
}

func mergeDirectionGate(base, overlay DirectionGateConfig) DirectionGateConfig {
	out := base
	if overlay.Enabled != nil {
		out.Enabled = overlay.Enabled
	}
	if strings.TrimSpace(overlay.HeldAggregate) != "" {
		out.HeldAggregate = overlay.HeldAggregate
	}
	if overlay.InvertPenalty > 0 {
		out.InvertPenalty = overlay.InvertPenalty
	}
	if overlay.NotionalWeight != 0 {
		out.NotionalWeight = overlay.NotionalWeight
	}
	if strings.TrimSpace(overlay.ScoreMode) != "" {
		out.ScoreMode = overlay.ScoreMode
	}
	if overlay.TruncatedMeanTrim > 0 {
		out.TruncatedMeanTrim = overlay.TruncatedMeanTrim
	}
	if overlay.RegimeAlignBonus > 0 {
		out.RegimeAlignBonus = overlay.RegimeAlignBonus
	}
	if overlay.RegimeMisalignMult > 0 {
		out.RegimeMisalignMult = overlay.RegimeMisalignMult
	}
	if overlay.DefaultWeight > 0 {
		out.DefaultWeight = overlay.DefaultWeight
	}
	if len(overlay.ClassWeights) > 0 {
		if out.ClassWeights == nil {
			out.ClassWeights = map[string]float64{}
		}
		for k, v := range overlay.ClassWeights {
			if v > 0 {
				out.ClassWeights[k] = v
			}
		}
	}
	if len(overlay.TimeframeWeights) > 0 {
		if out.TimeframeWeights == nil {
			out.TimeframeWeights = map[string]float64{}
		}
		for k, v := range overlay.TimeframeWeights {
			if v > 0 {
				out.TimeframeWeights[k] = v
			}
		}
	}
	if len(overlay.StrategyHorizons) > 0 {
		if out.StrategyHorizons == nil {
			out.StrategyHorizons = map[string]string{}
		}
		for k, v := range overlay.StrategyHorizons {
			if strings.TrimSpace(v) != "" {
				out.StrategyHorizons[k] = v
			}
		}
	}
	if strings.TrimSpace(overlay.DefaultHorizon) != "" {
		out.DefaultHorizon = overlay.DefaultHorizon
	}
	if len(overlay.EventWeights) > 0 {
		if out.EventWeights == nil {
			out.EventWeights = map[string]float64{}
		}
		for k, v := range overlay.EventWeights {
			if v > 0 {
				out.EventWeights[k] = v
			}
		}
	}
	return out
}

func mergeTelegram(base, overlay TelegramConfig) TelegramConfig {
	out := base
	if overlay.Enabled != nil {
		out.Enabled = overlay.Enabled
	}
	if overlay.BotToken != "" {
		out.BotToken = overlay.BotToken
	}
	if overlay.ChatID != "" {
		out.ChatID = overlay.ChatID
	}
	if overlay.DMChatID != "" {
		out.DMChatID = overlay.DMChatID
	}
	if overlay.BotTokenEnv != "" {
		out.BotTokenEnv = overlay.BotTokenEnv
	}
	if overlay.ChatIDEnv != "" {
		out.ChatIDEnv = overlay.ChatIDEnv
	}
	if overlay.DMChatIDEnv != "" {
		out.DMChatIDEnv = overlay.DMChatIDEnv
	}
	if overlay.TimeoutSec != 0 {
		out.TimeoutSec = overlay.TimeoutSec
	}
	return out
}

func mergeExchange(base, overlay ExchangeConfig) ExchangeConfig {
	out := base
	if overlay.Venues != nil {
		out.Venues = append([]string(nil), overlay.Venues...)
	}
	if overlay.Name != "" {
		out.Name = overlay.Name
	}
	if overlay.Mode != "" {
		out.Mode = overlay.Mode
	}
	// LiveTradingEnabled is bool; honor explicit true, and false when mode/keys block present.
	if overlay.Name != "" || overlay.Mode != "" || len(overlay.Venues) > 0 || overlay.LiveTradingEnabled ||
		overlay.Binance.APIKey != "" || overlay.Binance.APISecret != "" ||
		overlay.Binance.APIKeyEnv != "" || overlay.Binance.APISecretEnv != "" ||
		overlay.Binance.UseTestnet || overlay.Binance.Enabled != nil ||
		overlay.Gate.APIKey != "" || overlay.Gate.APISecret != "" ||
		overlay.Gate.APIKeyEnv != "" || overlay.Gate.APISecretEnv != "" ||
		overlay.Gate.Settle != "" || overlay.Gate.UseTestnet || overlay.Gate.Enabled != nil {
		out.LiveTradingEnabled = overlay.LiveTradingEnabled
	}
	if overlay.Binance.Enabled != nil {
		out.Binance.Enabled = overlay.Binance.Enabled
	}
	if overlay.Binance.APIKey != "" {
		out.Binance.APIKey = overlay.Binance.APIKey
	}
	if overlay.Binance.APISecret != "" {
		out.Binance.APISecret = overlay.Binance.APISecret
	}
	if overlay.Binance.APIKeyEnv != "" {
		out.Binance.APIKeyEnv = overlay.Binance.APIKeyEnv
	}
	if overlay.Binance.APISecretEnv != "" {
		out.Binance.APISecretEnv = overlay.Binance.APISecretEnv
	}
	if overlay.Binance.UseTestnet {
		out.Binance.UseTestnet = true
	}
	if overlay.Gate.Enabled != nil {
		out.Gate.Enabled = overlay.Gate.Enabled
	}
	if overlay.Gate.APIKey != "" {
		out.Gate.APIKey = overlay.Gate.APIKey
	}
	if overlay.Gate.APISecret != "" {
		out.Gate.APISecret = overlay.Gate.APISecret
	}
	if overlay.Gate.APIKeyEnv != "" {
		out.Gate.APIKeyEnv = overlay.Gate.APIKeyEnv
	}
	if overlay.Gate.APISecretEnv != "" {
		out.Gate.APISecretEnv = overlay.Gate.APISecretEnv
	}
	if overlay.Gate.Settle != "" {
		out.Gate.Settle = overlay.Gate.Settle
	}
	if overlay.Gate.UseTestnet {
		out.Gate.UseTestnet = true
	}
	return out
}

func mergeGEX(base, overlay GEXConfig) GEXConfig {
	out := base
	if overlay.Enabled != nil {
		out.Enabled = overlay.Enabled
	}
	if overlay.Provider != "" {
		out.Provider = overlay.Provider
	}
	if len(overlay.Symbols) > 0 {
		out.Symbols = overlay.Symbols
	}
	if overlay.MaxDTEDays != 0 {
		out.MaxDTEDays = overlay.MaxDTEDays
	}
	if overlay.PollSec != 0 {
		out.PollSec = overlay.PollSec
	}
	if overlay.PersistDir != "" {
		out.PersistDir = overlay.PersistDir
	}
	if overlay.PositiveThreshold != 0 {
		out.PositiveThreshold = overlay.PositiveThreshold
	}
	if overlay.NegativeThreshold != 0 {
		out.NegativeThreshold = overlay.NegativeThreshold
	}
	if overlay.ConfirmRefreshes != 0 {
		out.ConfirmRefreshes = overlay.ConfirmRefreshes
	}
	if overlay.FlipBandPct != 0 {
		out.FlipBandPct = overlay.FlipBandPct
	}
	if overlay.FlipBandPoints != 0 {
		out.FlipBandPoints = overlay.FlipBandPoints
	}
	if overlay.PersistRegime != nil {
		out.PersistRegime = overlay.PersistRegime
	}
	if overlay.Fallback != "" {
		out.Fallback = overlay.Fallback
	}
	if overlay.Allow != nil {
		out.Allow = overlay.Allow
	}
	return out
}

func mergeRegime(base, overlay RegimeGatingConfig) RegimeGatingConfig {
	out := base
	if overlay.Enabled != nil {
		out.Enabled = overlay.Enabled
	}
	if overlay.RefreshSec != 0 {
		out.RefreshSec = overlay.RefreshSec
	}
	// FlattenOnFlip is bool; honor explicit true from overlay, and false when Enabled was set
	// together with a full regime block. YAML false zero-value: only override when regime key present.
	if overlay.Enabled != nil || overlay.RefreshSec != 0 || overlay.PriceWeight != 0 ||
		overlay.PolyNewsWeight != 0 || overlay.Allow != nil || overlay.FlattenOnFlip {
		out.FlattenOnFlip = overlay.FlattenOnFlip
	}
	if overlay.PriceWeight != 0 {
		out.PriceWeight = overlay.PriceWeight
	}
	if overlay.PolyNewsWeight != 0 {
		out.PolyNewsWeight = overlay.PolyNewsWeight
	}
	if overlay.FastWindow != 0 {
		out.FastWindow = overlay.FastWindow
	}
	if overlay.SlowWindow != 0 {
		out.SlowWindow = overlay.SlowWindow
	}
	if overlay.TrendSepBPS != 0 {
		out.TrendSepBPS = overlay.TrendSepBPS
	}
	if overlay.ChopSepBPS != 0 {
		out.ChopSepBPS = overlay.ChopSepBPS
	}
	if overlay.ATRWindow != 0 {
		out.ATRWindow = overlay.ATRWindow
	}
	if overlay.ATRTrendMin != 0 {
		out.ATRTrendMin = overlay.ATRTrendMin
	}
	if overlay.BBPeriod != 0 {
		out.BBPeriod = overlay.BBPeriod
	}
	if overlay.BBWidthChop != 0 {
		out.BBWidthChop = overlay.BBWidthChop
	}
	if overlay.ConfirmRefreshes != 0 {
		out.ConfirmRefreshes = overlay.ConfirmRefreshes
	}
	if overlay.ScoreEnter != 0 {
		out.ScoreEnter = overlay.ScoreEnter
	}
	if overlay.ScoreExit != 0 {
		out.ScoreExit = overlay.ScoreExit
	}
	if overlay.Allow != nil {
		out.Allow = overlay.Allow
	}
	return out
}

func mergeUSEquity(base, overlay USEquityConfig) USEquityConfig {
	out := base
	if overlay.Enabled != nil {
		out.Enabled = overlay.Enabled
	}
	if overlay.Provider != "" {
		out.Provider = overlay.Provider
	}
	if len(overlay.Symbols) > 0 {
		out.Symbols = overlay.Symbols
	}
	if overlay.LookbackMin != 0 {
		out.LookbackMin = overlay.LookbackMin
	}
	if overlay.ReturnBPS != 0 {
		out.ReturnBPS = overlay.ReturnBPS
	}
	if overlay.UseEMACross != nil {
		out.UseEMACross = overlay.UseEMACross
	}
	if overlay.EMAFast != 0 {
		out.EMAFast = overlay.EMAFast
	}
	if overlay.EMASlow != 0 {
		out.EMASlow = overlay.EMASlow
	}
	if overlay.PollSec != 0 {
		out.PollSec = overlay.PollSec
	}
	if overlay.APIKeyEnv != "" {
		out.APIKeyEnv = overlay.APIKeyEnv
	}
	return out
}

func mergeCharts(base, overlay ChartsConfig) ChartsConfig {
	out := base
	if overlay.Enabled != nil {
		out.Enabled = overlay.Enabled
	}
	if overlay.Interval != "" {
		out.Interval = overlay.Interval
	}
	if overlay.RenderEvery != "" {
		out.RenderEvery = overlay.RenderEvery
	}
	if overlay.Lookback != 0 {
		out.Lookback = overlay.Lookback
	}
	if overlay.OutputDir != "" {
		out.OutputDir = overlay.OutputDir
	}
	// PersistDir: allow explicit empty via sentinel? Keep non-empty overlay only.
	if overlay.PersistDir != "" {
		out.PersistDir = overlay.PersistDir
	}
	if overlay.ColorStyle != "" {
		out.ColorStyle = overlay.ColorStyle
	}
	return out
}

func mergeSignals(base, overlay SignalsConfig) SignalsConfig {
	out := base
	if overlay.Enabled != nil {
		out.Enabled = overlay.Enabled
	}
	if overlay.Dir != "" {
		out.Dir = overlay.Dir
	}
	if overlay.News.Enabled != nil {
		out.News.Enabled = overlay.News.Enabled
	}
	if overlay.News.Provider != "" {
		out.News.Provider = overlay.News.Provider
	}
	if overlay.News.PollIntervalSec != 0 {
		out.News.PollIntervalSec = overlay.News.PollIntervalSec
	}
	if overlay.News.APIKeyEnv != "" {
		out.News.APIKeyEnv = overlay.News.APIKeyEnv
	}
	if len(overlay.News.RSSFeeds) > 0 {
		out.News.RSSFeeds = overlay.News.RSSFeeds
	}
	if overlay.News.Limit != 0 {
		out.News.Limit = overlay.News.Limit
	}
	if overlay.Polymarket.Enabled != nil {
		out.Polymarket.Enabled = overlay.Polymarket.Enabled
	}
	if overlay.Polymarket.PollIntervalSec != 0 {
		out.Polymarket.PollIntervalSec = overlay.Polymarket.PollIntervalSec
	}
	if len(overlay.Polymarket.Keywords) > 0 {
		out.Polymarket.Keywords = overlay.Polymarket.Keywords
	}
	if overlay.Polymarket.Limit != 0 {
		out.Polymarket.Limit = overlay.Polymarket.Limit
	}
	if overlay.Polymarket.BaseURL != "" {
		out.Polymarket.BaseURL = overlay.Polymarket.BaseURL
	}
	out.Steering.PolyObserveOnly = overlay.Steering.PolyObserveOnly
	if overlay.Steering.Enabled != nil {
		out.Steering.Enabled = overlay.Steering.Enabled
	}
	if overlay.Steering.PollIntervalSec != 0 {
		out.Steering.PollIntervalSec = overlay.Steering.PollIntervalSec
	}
	if overlay.Steering.MinNewsAbsScore != 0 {
		out.Steering.MinNewsAbsScore = overlay.Steering.MinNewsAbsScore
	}
	if overlay.Steering.PolyYesBullish != 0 {
		out.Steering.PolyYesBullish = overlay.Steering.PolyYesBullish
	}
	if overlay.Steering.PolyYesBearish != 0 {
		out.Steering.PolyYesBearish = overlay.Steering.PolyYesBearish
	}
	if overlay.Steering.SizeMultMin != 0 {
		out.Steering.SizeMultMin = overlay.Steering.SizeMultMin
	}
	if overlay.Steering.SizeMultMax != 0 {
		out.Steering.SizeMultMax = overlay.Steering.SizeMultMax
	}
	if overlay.Steering.AlignBoost != 0 {
		out.Steering.AlignBoost = overlay.Steering.AlignBoost
	}
	if overlay.Steering.RejectAgainstBias != nil {
		out.Steering.RejectAgainstBias = overlay.Steering.RejectAgainstBias
	}
	return out
}

func applyDefaults(cfg *Root) {
	def := Default()
	if cfg.Market.ID == "" {
		cfg.Market.ID = "binance_usdm_mainnet_public"
	}
	EnsureSymbolSets(cfg)
	if len(cfg.Symbols) == 0 {
		cfg.Symbols = []string{"BTCUSDT", "ETHUSDT"}
	}
	applyExchangeDefaults(&cfg.Exchange)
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
	if cfg.Paper.MinCloseAbsPnLUSDT == nil {
		cfg.Paper.MinCloseAbsPnLUSDT = float64Ptr(10)
	}
	if cfg.Paper.MinHoldSec == nil {
		cfg.Paper.MinHoldSec = intPtr(120)
	}
	if cfg.Paper.MinOpenMoveUSDT == nil {
		cfg.Paper.MinOpenMoveUSDT = float64Ptr(8)
	}
	if cfg.Paper.MinOpenTargetPnLUSDT == nil {
		cfg.Paper.MinOpenTargetPnLUSDT = float64Ptr(0)
	}
	if cfg.Paper.MinEdgeBPS == nil {
		cfg.Paper.MinEdgeBPS = float64Ptr(18)
	}
	if cfg.Paper.MaxNotionalUSDT == nil {
		cfg.Paper.MaxNotionalUSDT = float64Ptr(6000)
	}
	if cfg.Paper.MaxDailyLossUSDT == nil {
		cfg.Paper.MaxDailyLossUSDT = float64Ptr(80)
	}
	if cfg.Paper.StopLossBPS == nil {
		cfg.Paper.StopLossBPS = float64Ptr(40)
	}
	if cfg.Paper.TakeProfitBPS == nil {
		cfg.Paper.TakeProfitBPS = float64Ptr(80)
	}
	if cfg.Paper.StopLossAbsPnLUSDT == nil {
		cfg.Paper.StopLossAbsPnLUSDT = float64Ptr(0)
	}
	if cfg.Paper.TakeProfitAbsPnLUSDT == nil {
		cfg.Paper.TakeProfitAbsPnLUSDT = float64Ptr(0)
	}
	if cfg.Paper.PauseFundingAbs == nil {
		cfg.Paper.PauseFundingAbs = float64Ptr(0.0005)
	}
	if cfg.Paper.FundingPollSec <= 0 {
		cfg.Paper.FundingPollSec = 60
	}
	if cfg.Paper.AutoResetOnBlock == nil {
		cfg.Paper.AutoResetOnBlock = boolPtr(true)
	}
	if cfg.Paper.AutoResetCooldownSec <= 0 {
		cfg.Paper.AutoResetCooldownSec = 300
	}
	if cfg.Paper.AutoResetConsecutiveRejects <= 0 {
		cfg.Paper.AutoResetConsecutiveRejects = 5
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
	ApplyStrategySymbolDefaults(&cfg.Strategy)
	for i := range cfg.Strategies {
		cfg.Strategies[i] = withStrategyDefaults(cfg.Strategies[i], def.Strategy)
		ApplyStrategySymbolDefaults(&cfg.Strategies[i])
	}
	cfg.Symbols = ExpandMarketSymbols(*cfg)
	applySignalsDefaults(&cfg.Signals)
	applyChartsDefaults(&cfg.Charts)
	applyUSEquityDefaults(&cfg.USEquity)
	applyRegimeDefaults(&cfg.Regime)
	applyGEXDefaults(&cfg.GEX)
	applyResearchDefaults(&cfg.Research)
	applyTelegramDefaults(&cfg.Telegram)
	applyDirectionGateDefaults(&cfg.Execution.DirectionGate)
}

func applyDirectionGateDefaults(d *DirectionGateConfig) {
	def := defaultDirectionGate()
	if d.Enabled == nil {
		d.Enabled = def.Enabled
	}
	if strings.TrimSpace(d.HeldAggregate) == "" {
		d.HeldAggregate = def.HeldAggregate
	}
	if d.InvertPenalty <= 0 {
		d.InvertPenalty = def.InvertPenalty
	}
	if d.RegimeAlignBonus <= 0 {
		d.RegimeAlignBonus = def.RegimeAlignBonus
	}
	if d.RegimeMisalignMult <= 0 {
		d.RegimeMisalignMult = def.RegimeMisalignMult
	}
	if d.DefaultWeight <= 0 {
		d.DefaultWeight = def.DefaultWeight
	}
	if d.ClassWeights == nil {
		d.ClassWeights = DefaultDirectionGateWeights()
	} else {
		// Fill missing strategy ids from research defaults; keep explicit YAML overrides.
		for k, v := range DefaultDirectionGateWeights() {
			if _, ok := d.ClassWeights[k]; !ok {
				d.ClassWeights[k] = v
			}
		}
	}
	if d.TimeframeWeights == nil {
		d.TimeframeWeights = DefaultTimeframeWeights()
	} else {
		for k, v := range DefaultTimeframeWeights() {
			if _, ok := d.TimeframeWeights[k]; !ok {
				d.TimeframeWeights[k] = v
			}
		}
	}
	if d.StrategyHorizons == nil {
		d.StrategyHorizons = DefaultStrategyHorizons()
	} else {
		for k, v := range DefaultStrategyHorizons() {
			if _, ok := d.StrategyHorizons[k]; !ok {
				d.StrategyHorizons[k] = v
			}
		}
	}
	if strings.TrimSpace(d.DefaultHorizon) == "" {
		d.DefaultHorizon = "1m"
	}
	if d.EventWeights == nil {
		d.EventWeights = DefaultEventWeights()
	} else {
		for k, v := range DefaultEventWeights() {
			if _, ok := d.EventWeights[k]; !ok {
				d.EventWeights[k] = v
			}
		}
	}
}

func applyTelegramDefaults(t *TelegramConfig) {
	def := defaultTelegram()
	if t.Enabled == nil {
		t.Enabled = def.Enabled
	}
	if t.BotTokenEnv == "" {
		t.BotTokenEnv = def.BotTokenEnv
	}
	if t.ChatIDEnv == "" {
		t.ChatIDEnv = def.ChatIDEnv
	}
	if t.DMChatIDEnv == "" {
		t.DMChatIDEnv = def.DMChatIDEnv
	}
	if t.TimeoutSec <= 0 {
		t.TimeoutSec = def.TimeoutSec
	}
}

func applyExchangeDefaults(e *ExchangeConfig) {
	def := defaultExchange()
	if strings.TrimSpace(e.Name) == "" {
		e.Name = def.Name
	}
	if e.Venues == nil {
		// Missing key → default single venue. Explicit venues: [] stays empty and
		// EnabledVenues() falls back to Name.
		e.Venues = append([]string(nil), def.Venues...)
	}
	if strings.TrimSpace(e.Mode) == "" {
		e.Mode = def.Mode
	}
	if e.Binance.APIKeyEnv == "" {
		e.Binance.APIKeyEnv = def.Binance.APIKeyEnv
	}
	if e.Binance.APISecretEnv == "" {
		e.Binance.APISecretEnv = def.Binance.APISecretEnv
	}
	if e.Gate.APIKeyEnv == "" {
		e.Gate.APIKeyEnv = def.Gate.APIKeyEnv
	}
	if e.Gate.APISecretEnv == "" {
		e.Gate.APISecretEnv = def.Gate.APISecretEnv
	}
	if strings.TrimSpace(e.Gate.Settle) == "" {
		e.Gate.Settle = def.Gate.Settle
	}
}

func applyGEXDefaults(g *GEXConfig) {
	def := defaultGEX()
	if g.Enabled == nil {
		g.Enabled = def.Enabled
	}
	if strings.TrimSpace(g.Provider) == "" {
		g.Provider = def.Provider
	}
	if len(g.Symbols) == 0 {
		g.Symbols = append([]string(nil), def.Symbols...)
	}
	if g.MaxDTEDays <= 0 {
		g.MaxDTEDays = def.MaxDTEDays
	}
	if g.PollSec <= 0 {
		g.PollSec = def.PollSec
	}
	if strings.TrimSpace(g.PersistDir) == "" {
		g.PersistDir = def.PersistDir
	}
	if g.ConfirmRefreshes <= 0 {
		g.ConfirmRefreshes = def.ConfirmRefreshes
	}
	if g.FlipBandPct == 0 && g.FlipBandPoints == 0 {
		g.FlipBandPct = def.FlipBandPct
	}
	if g.PersistRegime == nil {
		g.PersistRegime = def.PersistRegime
	}
	if strings.TrimSpace(g.Fallback) == "" {
		g.Fallback = def.Fallback
	}
	if g.Allow == nil {
		g.Allow = def.Allow
	} else {
		for k, v := range def.Allow {
			if _, ok := g.Allow[k]; !ok {
				g.Allow[k] = append([]string(nil), v...)
			}
		}
	}
}

func applyRegimeDefaults(r *RegimeGatingConfig) {
	def := defaultRegime()
	if r.Enabled == nil {
		r.Enabled = def.Enabled
	}
	if r.RefreshSec <= 0 {
		r.RefreshSec = def.RefreshSec
	}
	if r.PriceWeight <= 0 {
		r.PriceWeight = def.PriceWeight
	}
	if r.PolyNewsWeight <= 0 {
		r.PolyNewsWeight = def.PolyNewsWeight
	}
	if r.FastWindow <= 0 {
		r.FastWindow = def.FastWindow
	}
	if r.SlowWindow <= 0 {
		r.SlowWindow = def.SlowWindow
	}
	if r.TrendSepBPS <= 0 {
		r.TrendSepBPS = def.TrendSepBPS
	}
	if r.ChopSepBPS <= 0 {
		r.ChopSepBPS = def.ChopSepBPS
	}
	if r.ATRWindow <= 0 {
		r.ATRWindow = def.ATRWindow
	}
	if r.ATRTrendMin <= 0 {
		r.ATRTrendMin = def.ATRTrendMin
	}
	if r.BBPeriod <= 0 {
		r.BBPeriod = def.BBPeriod
	}
	if r.BBWidthChop <= 0 {
		r.BBWidthChop = def.BBWidthChop
	}
	if r.ConfirmRefreshes <= 0 {
		r.ConfirmRefreshes = def.ConfirmRefreshes
	}
	if r.ScoreEnter <= 0 {
		r.ScoreEnter = def.ScoreEnter
	}
	if r.ScoreExit <= 0 {
		r.ScoreExit = def.ScoreExit
	}
	if r.ScoreExit >= r.ScoreEnter {
		r.ScoreExit = r.ScoreEnter * 0.55
	}
	if r.Allow == nil {
		r.Allow = def.Allow
	} else {
		for k, v := range def.Allow {
			if _, ok := r.Allow[k]; !ok {
				r.Allow[k] = append([]string(nil), v...)
			}
		}
	}
}

func applyUSEquityDefaults(u *USEquityConfig) {
	def := defaultUSEquity()
	if u.Enabled == nil {
		u.Enabled = def.Enabled
	}
	if u.Provider == "" {
		u.Provider = def.Provider
	}
	if len(u.Symbols) == 0 {
		u.Symbols = def.Symbols
	}
	if u.LookbackMin <= 0 {
		u.LookbackMin = def.LookbackMin
	}
	if u.ReturnBPS <= 0 {
		u.ReturnBPS = def.ReturnBPS
	}
	if u.UseEMACross == nil {
		u.UseEMACross = def.UseEMACross
	}
	if u.EMAFast <= 0 {
		u.EMAFast = def.EMAFast
	}
	if u.EMASlow <= 0 {
		u.EMASlow = def.EMASlow
	}
	if u.PollSec <= 0 {
		u.PollSec = def.PollSec
	}
	if u.APIKeyEnv == "" {
		u.APIKeyEnv = def.APIKeyEnv
	}
}

func applyChartsDefaults(c *ChartsConfig) {
	def := defaultCharts()
	if c.Enabled == nil {
		c.Enabled = def.Enabled
	}
	if c.Interval == "" {
		c.Interval = def.Interval
	}
	if c.RenderEvery == "" {
		c.RenderEvery = def.RenderEvery
	}
	if c.Lookback <= 0 {
		c.Lookback = def.Lookback
	}
	if c.OutputDir == "" {
		c.OutputDir = def.OutputDir
	}
	if c.PersistDir == "" {
		c.PersistDir = def.PersistDir
	}
	if c.ColorStyle == "" {
		c.ColorStyle = def.ColorStyle
	}
}

func applySignalsDefaults(s *SignalsConfig) {
	def := defaultSignals()
	if s.Enabled == nil {
		s.Enabled = def.Enabled
	}
	if s.Dir == "" {
		s.Dir = def.Dir
	}
	if s.News.Enabled == nil {
		s.News.Enabled = def.News.Enabled
	}
	if s.News.Provider == "" {
		s.News.Provider = def.News.Provider
	}
	if s.News.PollIntervalSec <= 0 {
		s.News.PollIntervalSec = def.News.PollIntervalSec
	}
	if s.News.APIKeyEnv == "" {
		s.News.APIKeyEnv = def.News.APIKeyEnv
	}
	if s.News.Limit <= 0 {
		s.News.Limit = def.News.Limit
	}
	if s.Polymarket.Enabled == nil {
		s.Polymarket.Enabled = def.Polymarket.Enabled
	}
	if s.Polymarket.PollIntervalSec <= 0 {
		s.Polymarket.PollIntervalSec = def.Polymarket.PollIntervalSec
	}
	if len(s.Polymarket.Keywords) == 0 {
		s.Polymarket.Keywords = def.Polymarket.Keywords
	}
	if s.Polymarket.Limit <= 0 {
		s.Polymarket.Limit = def.Polymarket.Limit
	}
	if s.Steering.Enabled == nil {
		s.Steering.Enabled = def.Steering.Enabled
	}
	if s.Steering.PollIntervalSec <= 0 {
		s.Steering.PollIntervalSec = def.Steering.PollIntervalSec
	}
	if s.Steering.MinNewsAbsScore == 0 {
		s.Steering.MinNewsAbsScore = def.Steering.MinNewsAbsScore
	}
	if s.Steering.PolyYesBullish == 0 {
		s.Steering.PolyYesBullish = def.Steering.PolyYesBullish
	}
	if s.Steering.PolyYesBearish == 0 {
		s.Steering.PolyYesBearish = def.Steering.PolyYesBearish
	}
	if s.Steering.SizeMultMin == 0 {
		s.Steering.SizeMultMin = def.Steering.SizeMultMin
	}
	if s.Steering.SizeMultMax == 0 {
		s.Steering.SizeMultMax = def.Steering.SizeMultMax
	}
	if s.Steering.AlignBoost == 0 {
		s.Steering.AlignBoost = def.Steering.AlignBoost
	}
	if s.Steering.RejectAgainstBias == nil {
		s.Steering.RejectAgainstBias = def.Steering.RejectAgainstBias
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
		c.TickWindow = 28
	}
	if c.MomentumBPS <= 0 {
		c.MomentumBPS = 20
	}
	if c.MarkWindow <= 0 {
		c.MarkWindow = 45
	}
	if c.ReversionBPS <= 0 {
		c.ReversionBPS = 30
	}
	if c.RangeBars <= 0 {
		c.RangeBars = 20
	}
	if c.BreakoutBPS < 0 {
		c.BreakoutBPS = 10
	}
	// BreakoutBPS == 0 is valid (exact high/low break).
	if c.BreakoutBPS == 0 && (strings.EqualFold(c.Name, "range_breakout") || strings.EqualFold(c.Name, "donchian_breakout")) {
		// leave 0
	} else if c.BreakoutBPS == 0 {
		c.BreakoutBPS = 10
	}
	if c.FastPeriod <= 0 {
		c.FastPeriod = 8
	}
	if c.SlowPeriod <= 0 {
		c.SlowPeriod = 34
	}
	if c.RSIPeriod <= 0 {
		c.RSIPeriod = 14
	}
	if c.RSIOversold <= 0 {
		c.RSIOversold = 30
	}
	if c.RSIOverbought <= 0 {
		c.RSIOverbought = 70
	}
	if c.SlowMAPeriod <= 0 {
		c.SlowMAPeriod = 50
	}
	if c.BollPeriod <= 0 {
		c.BollPeriod = 20
	}
	if c.BollStdDev <= 0 {
		c.BollStdDev = 2
	}
	if c.MinBandwidth <= 0 {
		c.MinBandwidth = 0.006
	}
	if c.MACDFast <= 0 {
		c.MACDFast = 12
	}
	if c.MACDSlow <= 0 {
		c.MACDSlow = 26
	}
	if c.MACDSignal <= 0 {
		c.MACDSignal = 9
	}
	if c.DonchianPeriod <= 0 {
		c.DonchianPeriod = 20
	}
	if c.SuperTrendPeriod <= 0 {
		c.SuperTrendPeriod = 10
	}
	if c.SuperTrendMult <= 0 {
		c.SuperTrendMult = 3
	}
	return c
}
