package daemon

import (
	"fmt"
	"strings"
	"time"

	"ai-trade/internal/exchange"
	"ai-trade/internal/strategy"
)

// researchOpenGate applies survey levers #2 (flip/mid skip), #5 (RV route), #6 (meta-label).
// Returns skip=true with a stable reason code when the open should be refused.
// Does not invert or disable strategy legs permanently — situational filter only.
func (a *App) researchOpenGate(b *book, sig strategy.Signal) (skip bool, reason string) {
	if a == nil || b == nil || sig.ReduceOnly || sig.ForceClose {
		return false, ""
	}
	if a.opts.SmokeAutoTrade {
		return false, ""
	}
	rc := a.cfg.Research
	now := time.Now()
	if a.opts.Clock != nil {
		now = a.opts.Clock.Now()
	}

	// #2 flip / flicker cooldown (hard_skip mode). US uses GEX/usPrice flip clock.
	if skip, why := a.flipCooldownBlocks(now, sig.Symbol); skip {
		return true, why
	}

	rvPct, rvOK := a.rvPercentile(sig.Symbol)

	// #5 RV quantile routing (+ mid skip).
	if skip, why := a.rvRouteBlocks(b.id, rvPct, rvOK); skip {
		return true, why
	}

	// #6 rule-based meta-label.
	if skip, why := a.metaLabelBlocks(b, sig, rvPct, rvOK); skip {
		return true, why
	}

	_ = rc
	return false, ""
}

func (a *App) flipCooldownBlocks(now time.Time, symbol exchange.Symbol) (bool, string) {
	fc := a.cfg.Research.FlipCooldown
	if !fc.FlipCooldownEnabled() || fc.ModeOrDefault() != "hard_skip" {
		return false, ""
	}
	if isUSIndexTradeSymbol(symbol) {
		var flipAt time.Time
		if a.usGEX != nil && a.usGEX.Enabled() {
			flipAt = a.usGEX.LastFlipAt()
		} else if a.usPrice != nil {
			flipAt = a.usPrice.LastFlipAt()
		}
		if !flipAt.IsZero() && fc.AfterFlipMin > 0 {
			until := flipAt.Add(time.Duration(fc.AfterFlipMin) * time.Minute)
			if now.Before(until) {
				return true, fmt.Sprintf("us_flip_cooldown until=%s after_flip_min=%d",
					until.Format(time.RFC3339), fc.AfterFlipMin)
			}
		}
		return false, ""
	}
	r := a.regimeFor(symbol)
	if r == nil || !r.Enabled() {
		return false, ""
	}
	if flipAt := r.LastFlipAt(); !flipAt.IsZero() && fc.AfterFlipMin > 0 {
		until := flipAt.Add(time.Duration(fc.AfterFlipMin) * time.Minute)
		if now.Before(until) {
			return true, fmt.Sprintf("flip_cooldown until=%s after_flip_min=%d",
				until.Format(time.RFC3339), fc.AfterFlipMin)
		}
	}
	if flickAt := r.LastFlickerAt(); !flickAt.IsZero() && fc.AfterFlickerMin > 0 {
		until := flickAt.Add(time.Duration(fc.AfterFlickerMin) * time.Minute)
		if now.Before(until) {
			return true, fmt.Sprintf("flicker_cooldown until=%s after_flicker_min=%d",
				until.Format(time.RFC3339), fc.AfterFlickerMin)
		}
	}
	return false, ""
}

func (a *App) rvPercentile(symbols ...exchange.Symbol) (float64, bool) {
	if a == nil || a.regime == nil {
		return 0, false
	}
	if len(symbols) != 0 {
		return a.regimeFor(symbols[0]).RVPercentile()
	}
	return a.regime.RVPercentile()
}

func (a *App) rvRouteBlocks(strategyID string, rvPct float64, rvOK bool) (bool, string) {
	rr := a.cfg.Research.RVRoute
	if !rr.RVRouteEnabled() {
		return false, ""
	}
	if !rvOK {
		return false, "" // warm-up: do not hard-block solely on missing RV
	}
	id := strings.ToLower(strings.TrimSpace(strategyID))
	if rr.IsPassthrough(id) {
		// Mid-skip still applies to passthrough when configured.
		if rr.MidSkipEnabled() && rvPct > rr.LowMax && rvPct < rr.HighMin {
			return true, fmt.Sprintf("rv_mid_skip pct=%.2f band=(%.2f,%.2f) strategy=%s",
				rvPct, rr.LowMax, rr.HighMin, id)
		}
		return false, ""
	}
	switch {
	case rvPct <= rr.LowMax:
		// Low vol → prefer trend legs.
		if !rr.IsTrend(id) {
			return true, fmt.Sprintf("rv_low_prefer_trend pct=%.2f strategy=%s", rvPct, id)
		}
	case rvPct >= rr.HighMin:
		// High vol → prefer mean-reversion / invert fade legs.
		if !rr.IsReversion(id) {
			return true, fmt.Sprintf("rv_high_prefer_reversion pct=%.2f strategy=%s", rvPct, id)
		}
	default:
		if rr.MidSkipEnabled() {
			return true, fmt.Sprintf("rv_mid_skip pct=%.2f band=(%.2f,%.2f) strategy=%s",
				rvPct, rr.LowMax, rr.HighMin, id)
		}
	}
	return false, ""
}

func (a *App) metaLabelBlocks(b *book, sig strategy.Signal, rvPct float64, rvOK bool) (bool, string) {
	ml := a.cfg.Research.MetaLabel
	if !ml.MetaLabelEnabled() {
		return false, ""
	}
	// Fee-aware edge: strength (bps) must clear round-trip cost + cushion.
	rtCost := a.roundTripCostBPS()
	edge := signalStrengthBPS(a.buildScoreContext(b, sig, 0, 0))
	cushion := ml.MinEdgeOverCostBPS
	if b.cfg.MinEdgeOverCostBPS != nil {
		cushion = *b.cfg.MinEdgeOverCostBPS
	}
	need := rtCost + cushion
	if edge+1e-9 < need {
		return true, fmt.Sprintf("meta_label_edge edge=%.2fbps < need=%.2f (rt=%.2f+cushion=%.2f)",
			edge, need, rtCost, cushion)
	}
	if ml.RequireAlign() {
		ok, reg := a.regimeAllowsOpen(b.id, false, sig.Symbol)
		if !ok || !a.directionAligned(b, sig.Side, reg) {
			return true, fmt.Sprintf("meta_label_regime_misalign strategy=%s regime=%s symbol=%s", b.id, reg.String(), sig.Symbol)
		}
	}
	if rvOK {
		if ml.MaxRVPercentile > 0 && rvPct > ml.MaxRVPercentile {
			return true, fmt.Sprintf("meta_label_rv_high pct=%.2f max=%.2f", rvPct, ml.MaxRVPercentile)
		}
		if ml.MinRVPercentile > 0 && rvPct < ml.MinRVPercentile {
			return true, fmt.Sprintf("meta_label_rv_low pct=%.2f min=%.2f", rvPct, ml.MinRVPercentile)
		}
	}
	return false, ""
}

func (a *App) roundTripCostBPS() float64 {
	if a == nil {
		return 16
	}
	fee := a.cfg.Paper.TakerFeeRate
	if fee <= 0 {
		fee = 0.0004
	}
	slip := a.cfg.Paper.SlippageBPS
	if slip <= 0 {
		slip = 4
	}
	// Two-way fee (open+close) in bps + two-way slippage.
	return fee*2*10000 + slip*2
}

// volScaleNotionalMult returns a size multiplier for #1 vol-scaled notional on trend legs.
// 1.0 = unchanged; <1 shrinks max_notional. ok=false → leave notional alone.
func (a *App) volScaleNotionalMult(strategyID string, symbols ...exchange.Symbol) (mult float64, ok bool) {
	vs := a.cfg.Research.VolScale
	if !vs.VolScaleEnabled() || !vs.AppliesTo(strategyID) {
		return 1, false
	}
	rvPct, rvOK := a.rvPercentile(symbols...)
	if !rvOK {
		return 1, false
	}
	switch {
	case vs.ExtremePercentile > 0 && rvPct >= vs.ExtremePercentile:
		m := vs.SizeMultExtreme
		if m <= 0 {
			m = 0.35
		}
		return m, true
	case vs.HighPercentile > 0 && rvPct >= vs.HighPercentile:
		m := vs.SizeMultHigh
		if m <= 0 {
			m = 0.50
		}
		return m, true
	default:
		return 1, false
	}
}

// flipCutScoreModifier (#2 cut_score mode) demotes event score during flip/flicker cooldown.
type flipCutScoreModifier struct {
	app *App
}

func (m flipCutScoreModifier) Name() string { return "flip_cut" }

func (m flipCutScoreModifier) Modify(ctx ScoreContext, in ScoreResult) ScoreResult {
	if m.app == nil {
		return in
	}
	fc := m.app.cfg.Research.FlipCooldown
	if !fc.FlipCooldownEnabled() || fc.ModeOrDefault() != "cut_score" {
		return in
	}
	now := time.Now()
	if m.app.opts.Clock != nil {
		now = m.app.opts.Clock.Now()
	}
	active := false
	if r := m.app.regimeFor(ctx.Symbol); r != nil {
		if flipAt := r.LastFlipAt(); !flipAt.IsZero() && fc.AfterFlipMin > 0 {
			if now.Before(flipAt.Add(time.Duration(fc.AfterFlipMin) * time.Minute)) {
				active = true
			}
		}
		if !active {
			if flickAt := r.LastFlickerAt(); !flickAt.IsZero() && fc.AfterFlickerMin > 0 {
				if now.Before(flickAt.Add(time.Duration(fc.AfterFlickerMin) * time.Minute)) {
					active = true
				}
			}
		}
	}
	if !active {
		return in
	}
	mult := fc.CutScoreMult
	if mult <= 0 {
		mult = 0.5
	}
	in.Score *= mult
	if in.Parts == nil {
		in.Parts = map[string]float64{}
	}
	in.Parts["flip_cut"] = mult
	in.Formula = in.Formula + fmt.Sprintf("|flip_cut×%.2f→%.4f", mult, in.Score)
	return in
}

func researchScoreModifiers(a *App) []ScoreModifier {
	if a == nil {
		return nil
	}
	fc := a.cfg.Research.FlipCooldown
	if fc.FlipCooldownEnabled() && fc.ModeOrDefault() == "cut_score" {
		return []ScoreModifier{flipCutScoreModifier{app: a}}
	}
	return nil
}
