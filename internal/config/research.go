package config

import "strings"

// ResearchConfig holds PAPER learnable strategy levers from the 2026-11-19 survey (#1–#6).
// Funding / heavy RL / LLM trading are intentionally absent.
type ResearchConfig struct {
	// VolScale (#1): shrink max_notional for trend legs when RV is high.
	VolScale VolScaleConfig `yaml:"vol_scale"`
	// FlipCooldown (#2): after regime flip/flicker, refuse new opens for N minutes.
	FlipCooldown FlipCooldownConfig `yaml:"flip_cooldown"`
	// RVRoute (#5): low RV → prefer trend; high RV → prefer reversion; mid → skip.
	RVRoute RVRouteConfig `yaml:"rv_route"`
	// MetaLabel (#6): rule-based "should we take this trade?" filter (no ML).
	MetaLabel MetaLabelConfig `yaml:"meta_label"`
}

// VolScaleConfig shrinks notional for listed trend strategies at high RV percentiles.
type VolScaleConfig struct {
	Enabled            *bool    `yaml:"enabled"`
	Strategies         []string `yaml:"strategies"`
	HighPercentile     float64  `yaml:"high_percentile"`
	SizeMultHigh       float64  `yaml:"size_mult_high"`
	ExtremePercentile  float64  `yaml:"extreme_percentile"`
	SizeMultExtreme    float64  `yaml:"size_mult_extreme"`
	RVWindow           int      `yaml:"rv_window"`
	HistoryLen         int      `yaml:"history_len"`
}

// FlipCooldownConfig blocks (or cuts score of) new opens after regime transitions.
type FlipCooldownConfig struct {
	Enabled         *bool   `yaml:"enabled"`
	AfterFlipMin    int     `yaml:"after_flip_min"`
	AfterFlickerMin int     `yaml:"after_flicker_min"`
	Mode            string  `yaml:"mode"` // hard_skip | cut_score
	CutScoreMult    float64 `yaml:"cut_score_mult"`
}

// RVRouteConfig routes opens by realized-vol quantile (overlays regime allowlist).
type RVRouteConfig struct {
	Enabled               *bool    `yaml:"enabled"`
	LowMax                float64  `yaml:"low_max"`
	HighMin               float64  `yaml:"high_min"`
	MidSkip               *bool    `yaml:"mid_skip"`
	TrendStrategies       []string `yaml:"trend_strategies"`
	ReversionStrategies   []string `yaml:"reversion_strategies"`
	PassthroughStrategies []string `yaml:"passthrough_strategies"`
}

// MetaLabelConfig is a simple fee/RV/regime consistency filter before open.
type MetaLabelConfig struct {
	Enabled              *bool   `yaml:"enabled"`
	MinEdgeOverCostBPS   float64 `yaml:"min_edge_over_cost_bps"`
	RequireRegimeAlign   *bool   `yaml:"require_regime_align"`
	MaxRVPercentile      float64 `yaml:"max_rv_percentile"`
	MinRVPercentile      float64 `yaml:"min_rv_percentile"`
}

func defaultResearch() ResearchConfig {
	on := true
	return ResearchConfig{
		VolScale: VolScaleConfig{
			Enabled:           &on,
			Strategies:        []string{"supertrend", "tick_momentum", "ma_crossover"},
			HighPercentile:    0.70,
			SizeMultHigh:      0.50,
			ExtremePercentile: 0.90,
			SizeMultExtreme:   0.35,
			RVWindow:          20,
			HistoryLen:        120,
		},
		FlipCooldown: FlipCooldownConfig{
			Enabled:         &on,
			AfterFlipMin:    3,
			AfterFlickerMin: 1,
			Mode:            "hard_skip",
			CutScoreMult:    0.50,
		},
		RVRoute: RVRouteConfig{
			Enabled: &on,
			LowMax:  0.33,
			HighMin: 0.67,
			MidSkip: &on,
			TrendStrategies: []string{
				"supertrend", "tick_momentum", "ma_crossover", "ema_cross", "macd_cross",
				"donchian_breakout", "range_breakout",
			},
			ReversionStrategies: []string{
				"mean_reversion", "rsi_reversion", "bollinger_bounce",
				"short_term_reversal", "overnight_fade",
			},
			PassthroughStrategies: []string{
				"poly_news", "macro_event_scalp", "us_session_track",
			},
		},
		MetaLabel: MetaLabelConfig{
			Enabled:            &on,
			MinEdgeOverCostBPS: 4,
			RequireRegimeAlign: &on,
			MaxRVPercentile:    0.95,
			MinRVPercentile:    0,
		},
	}
}

func (c VolScaleConfig) VolScaleEnabled() bool {
	return c.Enabled == nil || *c.Enabled
}

func (c FlipCooldownConfig) FlipCooldownEnabled() bool {
	return c.Enabled == nil || *c.Enabled
}

func (c RVRouteConfig) RVRouteEnabled() bool {
	return c.Enabled == nil || *c.Enabled
}

func (c RVRouteConfig) MidSkipEnabled() bool {
	return c.MidSkip == nil || *c.MidSkip
}

func (c MetaLabelConfig) MetaLabelEnabled() bool {
	return c.Enabled == nil || *c.Enabled
}

func (c MetaLabelConfig) RequireAlign() bool {
	return c.RequireRegimeAlign == nil || *c.RequireRegimeAlign
}

func (c FlipCooldownConfig) ModeOrDefault() string {
	switch strings.ToLower(strings.TrimSpace(c.Mode)) {
	case "cut_score", "cut", "score":
		return "cut_score"
	default:
		return "hard_skip"
	}
}

func (c VolScaleConfig) AppliesTo(strategyID string) bool {
	id := strings.ToLower(strings.TrimSpace(strategyID))
	for _, s := range c.Strategies {
		if strings.ToLower(strings.TrimSpace(s)) == id {
			return true
		}
	}
	return false
}

func inStrategyList(list []string, id string) bool {
	want := strings.ToLower(strings.TrimSpace(id))
	for _, s := range list {
		if strings.ToLower(strings.TrimSpace(s)) == want {
			return true
		}
	}
	return false
}

func (c RVRouteConfig) IsTrend(id string) bool {
	return inStrategyList(c.TrendStrategies, id)
}

func (c RVRouteConfig) IsReversion(id string) bool {
	return inStrategyList(c.ReversionStrategies, id)
}

func (c RVRouteConfig) IsPassthrough(id string) bool {
	return inStrategyList(c.PassthroughStrategies, id)
}

func mergeResearch(base, overlay ResearchConfig) ResearchConfig {
	out := base
	out.VolScale = mergeVolScale(out.VolScale, overlay.VolScale)
	out.FlipCooldown = mergeFlipCooldown(out.FlipCooldown, overlay.FlipCooldown)
	out.RVRoute = mergeRVRoute(out.RVRoute, overlay.RVRoute)
	out.MetaLabel = mergeMetaLabel(out.MetaLabel, overlay.MetaLabel)
	return out
}

func mergeVolScale(base, overlay VolScaleConfig) VolScaleConfig {
	out := base
	if overlay.Enabled != nil {
		out.Enabled = overlay.Enabled
	}
	if len(overlay.Strategies) > 0 {
		out.Strategies = append([]string(nil), overlay.Strategies...)
	}
	if overlay.HighPercentile > 0 {
		out.HighPercentile = overlay.HighPercentile
	}
	if overlay.SizeMultHigh > 0 {
		out.SizeMultHigh = overlay.SizeMultHigh
	}
	if overlay.ExtremePercentile > 0 {
		out.ExtremePercentile = overlay.ExtremePercentile
	}
	if overlay.SizeMultExtreme > 0 {
		out.SizeMultExtreme = overlay.SizeMultExtreme
	}
	if overlay.RVWindow > 0 {
		out.RVWindow = overlay.RVWindow
	}
	if overlay.HistoryLen > 0 {
		out.HistoryLen = overlay.HistoryLen
	}
	return out
}

func mergeFlipCooldown(base, overlay FlipCooldownConfig) FlipCooldownConfig {
	out := base
	if overlay.Enabled != nil {
		out.Enabled = overlay.Enabled
	}
	if overlay.AfterFlipMin > 0 {
		out.AfterFlipMin = overlay.AfterFlipMin
	}
	if overlay.AfterFlickerMin > 0 {
		out.AfterFlickerMin = overlay.AfterFlickerMin
	}
	if strings.TrimSpace(overlay.Mode) != "" {
		out.Mode = overlay.Mode
	}
	if overlay.CutScoreMult > 0 {
		out.CutScoreMult = overlay.CutScoreMult
	}
	return out
}

func mergeRVRoute(base, overlay RVRouteConfig) RVRouteConfig {
	out := base
	if overlay.Enabled != nil {
		out.Enabled = overlay.Enabled
	}
	if overlay.LowMax > 0 {
		out.LowMax = overlay.LowMax
	}
	if overlay.HighMin > 0 {
		out.HighMin = overlay.HighMin
	}
	if overlay.MidSkip != nil {
		out.MidSkip = overlay.MidSkip
	}
	if len(overlay.TrendStrategies) > 0 {
		out.TrendStrategies = append([]string(nil), overlay.TrendStrategies...)
	}
	if len(overlay.ReversionStrategies) > 0 {
		out.ReversionStrategies = append([]string(nil), overlay.ReversionStrategies...)
	}
	if len(overlay.PassthroughStrategies) > 0 {
		out.PassthroughStrategies = append([]string(nil), overlay.PassthroughStrategies...)
	}
	return out
}

func mergeMetaLabel(base, overlay MetaLabelConfig) MetaLabelConfig {
	out := base
	if overlay.Enabled != nil {
		out.Enabled = overlay.Enabled
	}
	if overlay.MinEdgeOverCostBPS != 0 {
		out.MinEdgeOverCostBPS = overlay.MinEdgeOverCostBPS
	}
	if overlay.RequireRegimeAlign != nil {
		out.RequireRegimeAlign = overlay.RequireRegimeAlign
	}
	if overlay.MaxRVPercentile > 0 {
		out.MaxRVPercentile = overlay.MaxRVPercentile
	}
	// MinRVPercentile may be 0 intentionally; only override when Max set or Enabled present.
	if overlay.Enabled != nil || overlay.MaxRVPercentile > 0 || overlay.MinEdgeOverCostBPS != 0 {
		out.MinRVPercentile = overlay.MinRVPercentile
	}
	return out
}

func applyResearchDefaults(r *ResearchConfig) {
	def := defaultResearch()
	if r.VolScale.Enabled == nil {
		r.VolScale.Enabled = def.VolScale.Enabled
	}
	if len(r.VolScale.Strategies) == 0 {
		r.VolScale.Strategies = append([]string(nil), def.VolScale.Strategies...)
	}
	if r.VolScale.HighPercentile <= 0 {
		r.VolScale.HighPercentile = def.VolScale.HighPercentile
	}
	if r.VolScale.SizeMultHigh <= 0 {
		r.VolScale.SizeMultHigh = def.VolScale.SizeMultHigh
	}
	if r.VolScale.ExtremePercentile <= 0 {
		r.VolScale.ExtremePercentile = def.VolScale.ExtremePercentile
	}
	if r.VolScale.SizeMultExtreme <= 0 {
		r.VolScale.SizeMultExtreme = def.VolScale.SizeMultExtreme
	}
	if r.VolScale.RVWindow <= 0 {
		r.VolScale.RVWindow = def.VolScale.RVWindow
	}
	if r.VolScale.HistoryLen <= 0 {
		r.VolScale.HistoryLen = def.VolScale.HistoryLen
	}
	if r.FlipCooldown.Enabled == nil {
		r.FlipCooldown.Enabled = def.FlipCooldown.Enabled
	}
	if r.FlipCooldown.AfterFlipMin <= 0 {
		r.FlipCooldown.AfterFlipMin = def.FlipCooldown.AfterFlipMin
	}
	if r.FlipCooldown.AfterFlickerMin <= 0 {
		r.FlipCooldown.AfterFlickerMin = def.FlipCooldown.AfterFlickerMin
	}
	if strings.TrimSpace(r.FlipCooldown.Mode) == "" {
		r.FlipCooldown.Mode = def.FlipCooldown.Mode
	}
	if r.FlipCooldown.CutScoreMult <= 0 {
		r.FlipCooldown.CutScoreMult = def.FlipCooldown.CutScoreMult
	}
	if r.RVRoute.Enabled == nil {
		r.RVRoute.Enabled = def.RVRoute.Enabled
	}
	if r.RVRoute.LowMax <= 0 {
		r.RVRoute.LowMax = def.RVRoute.LowMax
	}
	if r.RVRoute.HighMin <= 0 {
		r.RVRoute.HighMin = def.RVRoute.HighMin
	}
	if r.RVRoute.MidSkip == nil {
		r.RVRoute.MidSkip = def.RVRoute.MidSkip
	}
	if len(r.RVRoute.TrendStrategies) == 0 {
		r.RVRoute.TrendStrategies = append([]string(nil), def.RVRoute.TrendStrategies...)
	}
	if len(r.RVRoute.ReversionStrategies) == 0 {
		r.RVRoute.ReversionStrategies = append([]string(nil), def.RVRoute.ReversionStrategies...)
	}
	if len(r.RVRoute.PassthroughStrategies) == 0 {
		r.RVRoute.PassthroughStrategies = append([]string(nil), def.RVRoute.PassthroughStrategies...)
	}
	if r.MetaLabel.Enabled == nil {
		r.MetaLabel.Enabled = def.MetaLabel.Enabled
	}
	if r.MetaLabel.MinEdgeOverCostBPS < 0 {
		r.MetaLabel.MinEdgeOverCostBPS = def.MetaLabel.MinEdgeOverCostBPS
	}
	if r.MetaLabel.RequireRegimeAlign == nil {
		r.MetaLabel.RequireRegimeAlign = def.MetaLabel.RequireRegimeAlign
	}
	if r.MetaLabel.MaxRVPercentile <= 0 {
		r.MetaLabel.MaxRVPercentile = def.MetaLabel.MaxRVPercentile
	}
}
