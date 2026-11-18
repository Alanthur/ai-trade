package daemon

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"ai-trade/internal/config"
	"ai-trade/internal/exchange"
	"ai-trade/internal/strategy"
)

// ScoreContext carries inputs for a direction-gate EVENT score evaluation.
// Score is per signal event (situational), not a fixed strategy attribute.
// Example: macd_cross @ 5m reverse → low TF weight; same strategy @ 4h → high.
// Phase-1 uses a subset; situational providers may consume StretchBPS,
// LocalAccuracy, Extra later without changing the gate.
type ScoreContext struct {
	StrategyID string
	Symbol     exchange.Symbol
	Side       exchange.Side
	Invert     bool
	// Horizon resolved for THIS event ("tick"|"1m"|"5m"|"1h"|"4h"|"1d"|"event"|…).
	Horizon string
	// EventKey catalog id for THIS firing (e.g. "macd_cross/4h" or "macd.cross.4h").
	EventKey string
	// PatternQuality [0,1+] for THIS event; 0 → treat as 1.0.
	PatternQuality float64
	MoveFrac       float64
	MoveKnown      bool
	Qty            float64
	Mark           float64
	MinEdgeBPS     float64
	Regime         strategy.MarketRegime
	RegimeAllow    bool // strategy currently on regime allowlist
	// Extension hooks (unused by SimpleScoreProvider; reserved for situational boosts):
	StretchBPS    float64 // e.g. |deviation| for MR oversold/overbought
	LocalAccuracy float64 // rolling directional hit-rate [0,1]; 0 = unknown
	Extra         map[string]float64
}

// ScoreResult is a deterministic scored open EVENT (or held-leg stored event score).
type ScoreResult struct {
	Score    float64
	Parts    map[string]float64 // logged components (class, tf, event_weight, strength, …)
	Formula  string             // human-readable product chain
	EventKey string             // resolved catalog / fallback event id
	Horizon  string             // resolved TF horizon for THIS event
}

// ScoreProvider computes a comparable direction score for an open intent or held leg.
// Default: SimpleScoreProvider (YAML class × timeframe × strength × invert × regime).
// Later: wrap or replace / add ScoreModifier for stretch / rolling-accuracy / pattern detectors
// without rewriting the direction gate.
type ScoreProvider interface {
	Score(ctx ScoreContext) ScoreResult
}

// SimpleScoreProvider is the Phase-1 deterministic EVENT score provider.
//
//	event_score = class_weight × timeframe_weight × event_weight × signal_strength_bps
//	            × pattern_quality × invert_mult × regime_mult × notional_mult
//
// Scores the firing EVENT/SIGNAL, not strategy identity alone.
// class_weight = research tier base (A>B>C); timeframe_weight from THIS event's Horizon
// (5m < 1h < 4h < 1d); event_weight from optional catalog key; invert_mult when Invert.
type SimpleScoreProvider struct {
	Gate config.DirectionGateConfig
}

// Score implements ScoreProvider.
func (p SimpleScoreProvider) Score(ctx ScoreContext) ScoreResult {
	g := p.Gate
	mode := g.ScoreModeOrDefault()
	class := g.ClassWeightFor(ctx.StrategyID)
	horizon := g.ResolveHorizon(ctx.StrategyID, ctx.Horizon)
	eventKey := ctx.EventKey
	if strings.TrimSpace(eventKey) == "" {
		eventKey = g.ResolveEventKey(ctx.StrategyID, "", horizon)
	}
	tf := g.TimeframeWeightFor(horizon)
	ev := g.EventWeightFor(eventKey)
	if mode == "equal" {
		// #4 equal-weight对照: flatten research tiers / catalog / TF hierarchy.
		class, tf, ev = 1.0, 1.0, 1.0
	}
	strength := signalStrengthBPS(ctx)
	quality := ctx.PatternQuality
	if quality <= 0 {
		quality = 1.0
	}
	invertMult := 1.0
	if ctx.Invert {
		invertMult = g.InvertPenaltyOrDefault()
	}
	regimeMult := 1.0
	if ctx.Regime != strategy.MarketUnknown {
		if ctx.RegimeAllow {
			regimeMult = g.RegimeAlignBonusOrDefault()
		} else {
			regimeMult = g.RegimeMisalignMultOrDefault()
		}
	}
	notionalMult := 1.0
	if g.NotionalWeight != 0 && ctx.Mark > 0 && ctx.Qty > 0 {
		notional := ctx.Mark * ctx.Qty
		notionalMult = 1 + g.NotionalWeight*(notional/1000)
		if notionalMult < 0.1 {
			notionalMult = 0.1
		}
	}

	var score float64
	var formula string
	parts := map[string]float64{
		"class":        class,
		"tf":           tf,
		"event_weight": ev,
		"strength":     strength,
		"quality":      quality,
		"invert":       invertMult,
		"regime":       regimeMult,
		"notional":     notionalMult,
		"score_mode":   modeScoreTag(mode),
	}
	if mode == "truncated_mean" {
		// Trimmed mean of weight factors × strength (对照 to product of hierarchical weights).
		factors := []float64{class, tf, ev, quality, invertMult, regimeMult, notionalMult}
		tm := truncatedMean(factors, g.TruncatedMeanTrim)
		score = tm * strength
		parts["trim_mean"] = tm
		formula = fmt.Sprintf("mode=trim_mean evt=%s mean%.3f×%.2fbps=%.4f", eventKey, tm, strength, score)
	} else {
		score = class * tf * ev * strength * quality * invertMult * regimeMult * notionalMult
		formula = fmt.Sprintf("mode=%s evt=%s cls%.3f×tf[%s]%.2f×ev%.2f×%.2fbps×q%.2f×inv%.2f×reg%.2f×not%.2f=%.4f",
			mode, eventKey, class, horizon, tf, ev, strength, quality, invertMult, regimeMult, notionalMult, score)
	}
	if score < 0 {
		score = 0
	}
	return ScoreResult{
		Score: score, Parts: parts, Formula: formula,
		EventKey: eventKey, Horizon: horizon,
	}
}

func modeScoreTag(mode string) float64 {
	switch mode {
	case "equal":
		return 1
	case "truncated_mean":
		return 2
	default:
		return 0
	}
}

func truncatedMean(xs []float64, trimFrac float64) float64 {
	if len(xs) == 0 {
		return 1
	}
	cp := append([]float64(nil), xs...)
	sort.Float64s(cp)
	trim := int(math.Floor(float64(len(cp)) * trimFrac))
	if trim < 0 {
		trim = 0
	}
	if trim*2 >= len(cp) {
		trim = 0
	}
	cp = cp[trim : len(cp)-trim]
	sum := 0.0
	for _, v := range cp {
		sum += v
	}
	return sum / float64(len(cp))
}

func signalStrengthBPS(ctx ScoreContext) float64 {
	if ctx.MoveKnown && ctx.MoveFrac > 0 {
		return math.Abs(ctx.MoveFrac) * 10000
	}
	if ctx.MinEdgeBPS > 0 {
		return ctx.MinEdgeBPS
	}
	return 18 // paper default edge proxy
}

// CompositeScoreProvider applies optional ScoreModifier hooks after a base provider.
// Phase-1 ships with no modifiers; future situational boosts (e.g. deep MR stretch,
// multi-TF pattern detectors) register here without rewriting the gate.
type CompositeScoreProvider struct {
	Base      ScoreProvider
	Modifiers []ScoreModifier
}

// ScoreModifier can boost/penalize a ScoreResult from situational context
// (e.g. deep MR stretch → temporary reverse-displacement boost).
type ScoreModifier interface {
	Name() string
	Modify(ctx ScoreContext, in ScoreResult) ScoreResult
}

// Score implements ScoreProvider by chaining Base then Modifiers.
func (c CompositeScoreProvider) Score(ctx ScoreContext) ScoreResult {
	base := c.Base
	if base == nil {
		base = SimpleScoreProvider{}
	}
	out := base.Score(ctx)
	for _, m := range c.Modifiers {
		if m == nil {
			continue
		}
		prev := out.Score
		out = m.Modify(ctx, out)
		if out.Parts == nil {
			out.Parts = map[string]float64{}
		}
		out.Parts["mod_"+m.Name()] = out.Score / math.Max(prev, 1e-9)
		out.Formula = out.Formula + fmt.Sprintf("|%s→%.4f", m.Name(), out.Score)
	}
	return out
}

// trendFamily / fadeFamily classify strategies for regime align heuristics.
func isTrendFamily(id string) bool {
	switch strings.ToLower(strings.TrimSpace(id)) {
	case "supertrend", "donchian_breakout", "range_breakout",
		"ma_crossover", "ema_cross", "macd_cross", "us_session_track":
		return true
	default:
		return false
	}
}

func isFadeFamily(id string) bool {
	switch strings.ToLower(strings.TrimSpace(id)) {
	case "mean_reversion", "rsi_reversion", "bollinger_bounce",
		"tick_momentum", "short_term_reversal", "overnight_fade":
		return true
	default:
		return false
	}
}

// regimeClassAligned reports whether the strategy class fits the committed regime.
// Used when RegimeAllow is unavailable (held-leg fallback); gate prefers RegimeAllow.
func regimeClassAligned(strategyID string, reg strategy.MarketRegime) bool {
	switch reg {
	case strategy.MarketTrendUp, strategy.MarketTrendDown:
		return isTrendFamily(strategyID)
	case strategy.MarketRanging:
		return isFadeFamily(strategyID)
	default:
		return false
	}
}
