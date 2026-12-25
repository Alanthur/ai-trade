package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"
)

// EvidenceKnobs is the whitelist of config fields that feed review evidence.config_hash.
// Intentionally narrow: strategy toggles, notional caps, research gates, GEX knobs.
// Excludes charts, LIVE credentials, telegram tokens, and unrelated daemon paths.
type EvidenceKnobs struct {
	Risk            RiskConfig               `json:"risk"`
	PolyObserveOnly bool                     `json:"poly_observe_only"`
	Strategies      []EvidenceStrategyToggle `json:"strategies"`
	NotionalCaps    EvidenceNotionalCaps     `json:"notional_caps"`
	Research        EvidenceResearchKnobs    `json:"research"`
	GEX             EvidenceGEXKnobs         `json:"gex"`
}

// EvidenceStrategyToggle is one strategy's enable/invert fingerprint entry.
type EvidenceStrategyToggle struct {
	MinEdgeOverCostBPS *float64 `json:"min_edge_over_cost_bps,omitempty"`
	ObserveOnlySymbols []string `json:"observe_only_symbols,omitempty"`
	ConfirmBreakout    bool     `json:"confirm_breakout"`
	MirrorExits        bool     `json:"mirror_exits"`
	Name               string   `json:"name"`
	Enabled            bool     `json:"enabled"`
	InvertSignals      bool     `json:"invert_signals"`
	MaxNotional        *float64 `json:"max_notional_usdt,omitempty"`
}

// EvidenceNotionalCaps covers paper-level size / loss caps that change open sizing.
type EvidenceNotionalCaps struct {
	MaxNotionalUSDT  float64 `json:"max_notional_usdt"`
	MaxDailyLossUSDT float64 `json:"max_daily_loss_usdt"`
	MinOpenMoveUSDT  float64 `json:"min_open_move_usdt"`
}

// EvidenceResearchKnobs fingerprints PAPER research gates (#1/#2/#5/#6).
type EvidenceResearchKnobs struct {
	VolScale     EvidenceVolScale     `json:"vol_scale"`
	FlipCooldown EvidenceFlipCooldown `json:"flip_cooldown"`
	RVRoute      EvidenceRVRoute      `json:"rv_route"`
	MetaLabel    EvidenceMetaLabel    `json:"meta_label"`
}

// EvidenceVolScale is the vol-scale gate whitelist.
type EvidenceVolScale struct {
	Enabled           bool     `json:"enabled"`
	Strategies        []string `json:"strategies"`
	HighPercentile    float64  `json:"high_percentile"`
	SizeMultHigh      float64  `json:"size_mult_high"`
	ExtremePercentile float64  `json:"extreme_percentile"`
	SizeMultExtreme   float64  `json:"size_mult_extreme"`
	RVWindow          int      `json:"rv_window"`
	HistoryLen        int      `json:"history_len"`
}

// EvidenceFlipCooldown is the flip-cooldown gate whitelist.
type EvidenceFlipCooldown struct {
	Enabled         bool    `json:"enabled"`
	AfterFlipMin    int     `json:"after_flip_min"`
	AfterFlickerMin int     `json:"after_flicker_min"`
	Mode            string  `json:"mode"`
	CutScoreMult    float64 `json:"cut_score_mult"`
}

// EvidenceRVRoute is the RV-route gate whitelist.
type EvidenceRVRoute struct {
	Enabled               bool     `json:"enabled"`
	LowMax                float64  `json:"low_max"`
	HighMin               float64  `json:"high_min"`
	MidSkip               bool     `json:"mid_skip"`
	TrendStrategies       []string `json:"trend_strategies"`
	ReversionStrategies   []string `json:"reversion_strategies"`
	PassthroughStrategies []string `json:"passthrough_strategies"`
}

// EvidenceMetaLabel is the meta-label gate whitelist.
type EvidenceMetaLabel struct {
	Enabled            bool    `json:"enabled"`
	MinEdgeOverCostBPS float64 `json:"min_edge_over_cost_bps"`
	RequireRegimeAlign bool    `json:"require_regime_align"`
	MaxRVPercentile    float64 `json:"max_rv_percentile"`
	MinRVPercentile    float64 `json:"min_rv_percentile"`
}

// EvidenceGEXKnobs fingerprints US GEX gating knobs (flip band hysteresis included).
type EvidenceGEXKnobs struct {
	Enabled           bool                `json:"enabled"`
	Provider          string              `json:"provider"`
	Symbols           []string            `json:"symbols"`
	MaxDTEDays        int                 `json:"max_dte_days"`
	PollSec           int                 `json:"poll_sec"`
	PositiveThreshold float64             `json:"positive_threshold"`
	NegativeThreshold float64             `json:"negative_threshold"`
	ConfirmRefreshes  int                 `json:"confirm_refreshes"`
	FlipBandPct       float64             `json:"flip_band_pct"`
	FlipBandPoints    float64             `json:"flip_band_points"`
	PersistRegime     bool                `json:"persist_regime"`
	Fallback          string              `json:"fallback"`
	Allow             map[string][]string `json:"allow"`
}

// BuildEvidenceKnobs extracts the stable whitelist from Root.
func BuildEvidenceKnobs(root Root) EvidenceKnobs {
	strats := make([]EvidenceStrategyToggle, 0)
	if len(root.Strategies) > 0 {
		for _, c := range root.Strategies {
			c = withStrategyDefaults(c, root.Strategy)
			name := strings.TrimSpace(c.Name)
			if name == "" {
				continue
			}
			strats = append(strats, EvidenceStrategyToggle{
				Name:               name,
				Enabled:            c.IsEnabled(),
				InvertSignals:      c.InvertSignalsEnabled(root.Execution),
				MirrorExits:        c.MirrorExitsEnabled(root.Execution),
				ConfirmBreakout:    c.ConfirmBreakout,
				ObserveOnlySymbols: c.ObserveOnlySymbols,
				MinEdgeOverCostBPS: c.MinEdgeOverCostBPS,
				MaxNotional:        c.MaxNotionalUSDT,
			})
		}
	} else {
		c := withStrategyDefaults(root.Strategy, Default().Strategy)
		name := strings.TrimSpace(c.Name)
		if name == "" {
			name = "ma_crossover"
		}
		strats = append(strats, EvidenceStrategyToggle{
			Name:               name,
			Enabled:            c.IsEnabled(),
			InvertSignals:      c.InvertSignalsEnabled(root.Execution),
			MirrorExits:        c.MirrorExitsEnabled(root.Execution),
			ConfirmBreakout:    c.ConfirmBreakout,
			ObserveOnlySymbols: c.ObserveOnlySymbols,
			MinEdgeOverCostBPS: c.MinEdgeOverCostBPS,
			MaxNotional:        c.MaxNotionalUSDT,
		})
	}
	sort.Slice(strats, func(i, j int) bool {
		return strats[i].Name < strats[j].Name
	})

	rs := root.Research
	allow := cloneStringListMap(root.GEX.Allow)

	return EvidenceKnobs{
		Strategies:      strats,
		Risk:            root.Risk,
		PolyObserveOnly: root.Signals.Steering.PolyObserveOnly,
		NotionalCaps: EvidenceNotionalCaps{
			MaxNotionalUSDT:  root.Paper.MaxNotionalFloor(),
			MaxDailyLossUSDT: root.Paper.MaxDailyLossFloor(),
			MinOpenMoveUSDT:  root.Paper.OpenMoveFloor(),
		},
		Research: EvidenceResearchKnobs{
			VolScale: EvidenceVolScale{
				Enabled:           rs.VolScale.VolScaleEnabled(),
				Strategies:        sortedCopy(rs.VolScale.Strategies),
				HighPercentile:    rs.VolScale.HighPercentile,
				SizeMultHigh:      rs.VolScale.SizeMultHigh,
				ExtremePercentile: rs.VolScale.ExtremePercentile,
				SizeMultExtreme:   rs.VolScale.SizeMultExtreme,
				RVWindow:          rs.VolScale.RVWindow,
				HistoryLen:        rs.VolScale.HistoryLen,
			},
			FlipCooldown: EvidenceFlipCooldown{
				Enabled:         rs.FlipCooldown.FlipCooldownEnabled(),
				AfterFlipMin:    rs.FlipCooldown.AfterFlipMin,
				AfterFlickerMin: rs.FlipCooldown.AfterFlickerMin,
				Mode:            rs.FlipCooldown.ModeOrDefault(),
				CutScoreMult:    rs.FlipCooldown.CutScoreMult,
			},
			RVRoute: EvidenceRVRoute{
				Enabled:               rs.RVRoute.RVRouteEnabled(),
				LowMax:                rs.RVRoute.LowMax,
				HighMin:               rs.RVRoute.HighMin,
				MidSkip:               rs.RVRoute.MidSkipEnabled(),
				TrendStrategies:       sortedCopy(rs.RVRoute.TrendStrategies),
				ReversionStrategies:   sortedCopy(rs.RVRoute.ReversionStrategies),
				PassthroughStrategies: sortedCopy(rs.RVRoute.PassthroughStrategies),
			},
			MetaLabel: EvidenceMetaLabel{
				Enabled:            rs.MetaLabel.MetaLabelEnabled(),
				MinEdgeOverCostBPS: rs.MetaLabel.MinEdgeOverCostBPS,
				RequireRegimeAlign: rs.MetaLabel.RequireAlign(),
				MaxRVPercentile:    rs.MetaLabel.MaxRVPercentile,
				MinRVPercentile:    rs.MetaLabel.MinRVPercentile,
			},
		},
		GEX: EvidenceGEXKnobs{
			Enabled:           root.GEX.GEXEnabled(),
			Provider:          strings.TrimSpace(root.GEX.Provider),
			Symbols:           sortedCopy(root.GEX.Symbols),
			MaxDTEDays:        root.GEX.MaxDTEDays,
			PollSec:           root.GEX.PollSec,
			PositiveThreshold: root.GEX.PositiveThreshold,
			NegativeThreshold: root.GEX.NegativeThreshold,
			ConfirmRefreshes:  root.GEX.ConfirmRefreshes,
			FlipBandPct:       root.GEX.FlipBandPct,
			FlipBandPoints:    root.GEX.FlipBandPoints,
			PersistRegime:     root.GEX.PersistRegimeEnabled(),
			Fallback:          strings.TrimSpace(root.GEX.Fallback),
			Allow:             allow,
		},
	}
}

// ConfigEvidenceHash returns a stable sha256 hex of BuildEvidenceKnobs(root).
func ConfigEvidenceHash(root Root) string {
	return HashEvidenceKnobs(BuildEvidenceKnobs(root))
}

// HashEvidenceKnobs canonical-JSON hashes the whitelist knobs.
func HashEvidenceKnobs(knobs EvidenceKnobs) string {
	raw, err := json.Marshal(knobs)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func sortedCopy(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}

func cloneStringListMap(in map[string][]string) map[string][]string {
	if len(in) == 0 {
		return nil
	}
	keys := make([]string, 0, len(in))
	for k := range in {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make(map[string][]string, len(keys))
	for _, k := range keys {
		out[k] = sortedCopy(in[k])
	}
	return out
}
