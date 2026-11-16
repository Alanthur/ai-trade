package daemon

import (
	"math"
	"testing"
	"time"

	"ai-trade/internal/config"
	"ai-trade/internal/exchange"
	"ai-trade/internal/strategy"
)

func TestSimpleScoreProviderTiersAndInvert(t *testing.T) {
	p := SimpleScoreProvider{Gate: config.Default().Execution.DirectionGate}

	trend := p.Score(ScoreContext{
		StrategyID: "supertrend", Horizon: "1m", MoveKnown: true, MoveFrac: 0.0020, // 20 bps
		Regime: strategy.MarketTrendUp, RegimeAllow: true,
	})
	tickInv := p.Score(ScoreContext{
		StrategyID: "tick_momentum", Horizon: "tick", Invert: true, MoveKnown: true, MoveFrac: 0.0020,
		Regime: strategy.MarketTrendUp, RegimeAllow: true,
	})
	if !(trend.Score > tickInv.Score) {
		t.Fatalf("supertrend score %.4f should beat invert tick %.4f", trend.Score, tickInv.Score)
	}
}

func TestEventScoreSameStrategyDifferentHorizon(t *testing.T) {
	// MACD 5m reverse vs 4h reverse — same strategy identity, different EVENT scores.
	// Catalog EventKey stays macd.golden_cross; Horizon drives TF weight (5m < 4h).
	p := SimpleScoreProvider{Gate: config.Default().Execution.DirectionGate}
	base := ScoreContext{
		StrategyID: "macd_cross", EventKey: "macd.golden_cross",
		MoveKnown: true, MoveFrac: 0.0015, // 15 bps
		Regime: strategy.MarketTrendUp, RegimeAllow: true,
	}
	low := base
	low.Horizon = "5m"
	high := base
	high.Horizon = "4h"

	s5 := p.Score(low)
	s4h := p.Score(high)
	if !(s4h.Score > s5.Score) {
		t.Fatalf("4h event score %.4f must exceed 5m %.4f (same MACD strategy)", s4h.Score, s5.Score)
	}
	// tf 5m=0.85, 4h=1.35 → ratio 1.35/0.85 (event_weight identical)
	ratio := s4h.Score / s5.Score
	want := 1.35 / 0.85
	if math.Abs(ratio-want) > 1e-6 {
		t.Fatalf("ratio=%.6f want %.6f; 5m=%s 4h=%s", ratio, want, s5.Formula, s4h.Formula)
	}
}

func TestCatalogEventWeightBoostsBreakoutOverMR(t *testing.T) {
	gate := config.Default().Execution.DirectionGate
	// Ensure catalog weights from Default are present.
	gate.EventWeights = map[string]float64{
		"supertrend.flip_long": 1.15,
		"mr.mark_stretch_long": 0.85,
	}
	p := SimpleScoreProvider{Gate: gate}
	st := p.Score(ScoreContext{
		StrategyID: "supertrend", EventKey: "supertrend.flip_long", Horizon: "1m",
		MoveKnown: true, MoveFrac: 0.002, RegimeAllow: true, Regime: strategy.MarketTrendUp,
	})
	mr := p.Score(ScoreContext{
		StrategyID: "mean_reversion", EventKey: "mr.mark_stretch_long", Horizon: "1m",
		Invert: true, MoveKnown: true, MoveFrac: 0.002, RegimeAllow: true, Regime: strategy.MarketRanging,
	})
	if !(st.Score > mr.Score) {
		t.Fatalf("catalog high breakout %.4f should beat invert MR %.4f", st.Score, mr.Score)
	}
}

func TestAggregateScoresMaxAndSum(t *testing.T) {
	legs := []openLeg{{Score: 10}, {Score: 25}, {Score: 12}}
	if got := aggregateScores(legs, "max"); got != 25 {
		t.Fatalf("max=%v", got)
	}
	if got := aggregateScores(legs, "sum"); got != 47 {
		t.Fatalf("sum=%v", got)
	}
}

func TestEvaluateDirectionGateSameAndOpposite(t *testing.T) {
	gate := config.Default().Execution.DirectionGate
	a := &App{
		cfg:        config.Root{Execution: config.ExecutionConfig{DirectionGate: gate}, Paper: config.Default().Paper},
		minEdgeBPS: 18,
		dirScore:   SimpleScoreProvider{Gate: gate},
		openScores: map[string]openScoreRecord{},
		books:      []*book{},
	}

	b := &book{id: "supertrend", invert: false, cfg: config.StrategyConfig{Name: "supertrend"}}
	dec := a.evaluateDirectionGate(b, strategy.Signal{
		Symbol: "BTCUSDT", Side: exchange.SideBuy, Qty: "0.01",
		MoveFrac: 0.002, MoveKnown: true, Horizon: "1m",
	})
	if !dec.Allow || dec.Reject {
		t.Fatalf("flat should allow: %+v", dec)
	}
	if dec.Outcome != OutcomeAllow || dec.ReasonCode != ReasonAllowSameDir {
		t.Fatalf("flat outcome=%s reason=%s", dec.Outcome, dec.ReasonCode)
	}
	if dec.EventKey == "" || dec.Horizon == "" || dec.NewParts == nil {
		t.Fatalf("expected event metadata on decision: %+v", dec)
	}
	p := buildGateDecisionPayload(b, strategy.Signal{
		Symbol: "BTCUSDT", Side: exchange.SideBuy,
	}, dec, time.Unix(0, 0).UTC())
	if p.ReasonCode != ReasonAllowSameDir || p.EventScore <= 0 {
		t.Fatalf("payload incomplete: %+v", p)
	}
	if _, ok := p.Factors["event_weight"]; !ok {
		t.Fatalf("factors missing event_weight: %+v", p.Factors)
	}
}

type boostMod struct{}

func (boostMod) Name() string { return "stretch_boost" }
func (boostMod) Modify(ctx ScoreContext, in ScoreResult) ScoreResult {
	if ctx.StretchBPS >= 40 {
		in.Score *= 1.5
		if in.Parts == nil {
			in.Parts = map[string]float64{}
		}
		in.Parts["stretch"] = 1.5
	}
	return in
}

func TestCompositeScoreProviderModifierHook(t *testing.T) {
	base := SimpleScoreProvider{Gate: config.Default().Execution.DirectionGate}
	comp := CompositeScoreProvider{Base: base, Modifiers: []ScoreModifier{boostMod{}}}
	ctx := ScoreContext{
		StrategyID: "mean_reversion", Horizon: "1m", MoveKnown: true, MoveFrac: 0.002,
		StretchBPS: 50, RegimeAllow: true, Regime: strategy.MarketRanging,
	}
	plain := base.Score(ctx)
	boosted := comp.Score(ctx)
	if !(boosted.Score > plain.Score*1.4) {
		t.Fatalf("stretch boost should lift score: plain=%.4f boosted=%.4f", plain.Score, boosted.Score)
	}
}
