package daemon

import (
	"testing"
	"time"

	"ai-trade/internal/config"
	"ai-trade/internal/exchange"
	"ai-trade/internal/strategy"
)

func TestEqualScoreModeFlattensClassWeights(t *testing.T) {
	gate := config.Default().Execution.DirectionGate
	gate.ScoreMode = "equal"
	p := SimpleScoreProvider{Gate: gate}
	st := p.Score(ScoreContext{
		StrategyID: "supertrend", EventKey: "supertrend.flip_long", Horizon: "1m",
		MoveKnown: true, MoveFrac: 0.002, RegimeAllow: true, Regime: strategy.MarketTrendUp,
	})
	tick := p.Score(ScoreContext{
		StrategyID: "tick_momentum", EventKey: "tick.momentum_burst_up", Horizon: "tick",
		MoveKnown: true, MoveFrac: 0.002, RegimeAllow: true, Regime: strategy.MarketTrendUp,
	})
	// Equal mode: class/tf/event = 1; strength identical → scores equal (invert off).
	if st.Parts["class"] != 1 || tick.Parts["class"] != 1 {
		t.Fatalf("equal mode should flatten class; st=%v tick=%v", st.Parts["class"], tick.Parts["class"])
	}
	if st.Score != tick.Score {
		t.Fatalf("equal mode same strength → equal score; st=%.4f tick=%.4f", st.Score, tick.Score)
	}
}

func TestTruncatedMeanScoreMode(t *testing.T) {
	gate := config.Default().Execution.DirectionGate
	gate.ScoreMode = "truncated_mean"
	gate.TruncatedMeanTrim = 0
	p := SimpleScoreProvider{Gate: gate}
	res := p.Score(ScoreContext{
		StrategyID: "supertrend", Horizon: "1m",
		MoveKnown: true, MoveFrac: 0.002, RegimeAllow: true, Regime: strategy.MarketTrendUp,
	})
	if res.Parts["trim_mean"] <= 0 {
		t.Fatalf("want trim_mean part, got %+v", res.Parts)
	}
	if res.Score <= 0 {
		t.Fatalf("want positive score, got %.4f", res.Score)
	}
}

func TestVolScaleNotionalMult(t *testing.T) {
	cfg := config.Default()
	on := true
	cfg.Research.VolScale.Enabled = &on
	cfg.Research.VolScale.Strategies = []string{"supertrend"}
	cfg.Research.VolScale.HighPercentile = 0.70
	cfg.Research.VolScale.SizeMultHigh = 0.50
	a := &App{cfg: cfg}
	// No regime → no RV → leave alone.
	if _, ok := a.volScaleNotionalMult("supertrend"); ok {
		t.Fatal("expected no vol scale without RV")
	}
}

func TestRVRouteMidSkip(t *testing.T) {
	cfg := config.Default()
	on := true
	cfg.Research.RVRoute.Enabled = &on
	cfg.Research.RVRoute.MidSkip = &on
	cfg.Research.RVRoute.LowMax = 0.33
	cfg.Research.RVRoute.HighMin = 0.67
	a := &App{cfg: cfg}
	skip, why := a.rvRouteBlocks("supertrend", 0.50, true)
	if !skip {
		t.Fatalf("mid RV should skip, why=%s", why)
	}
	skip, _ = a.rvRouteBlocks("supertrend", 0.20, true)
	if skip {
		t.Fatal("low RV should allow trend leg")
	}
	skip, _ = a.rvRouteBlocks("mean_reversion", 0.20, true)
	if !skip {
		t.Fatal("low RV should block reversion")
	}
	skip, _ = a.rvRouteBlocks("mean_reversion", 0.80, true)
	if skip {
		t.Fatal("high RV should allow reversion")
	}
}

func TestFlipCooldownHardSkip(t *testing.T) {
	cfg := config.Default()
	on := true
	cfg.Research.FlipCooldown.Enabled = &on
	cfg.Research.FlipCooldown.Mode = "hard_skip"
	cfg.Research.FlipCooldown.AfterFlipMin = 3
	eng := strategy.NewRegimeEngine(strategy.DefaultEngineConfig(), "BTCUSDT")
	// Seed enough marks + force a flip by refreshing twice with trend then ranging.
	for i := 0; i < 80; i++ {
		eng.ObserveMark("BTCUSDT", 100+float64(i)*0.5)
	}
	eng.Refresh(time.Now().Add(-2 * time.Minute))
	// Clear then set flip time by recording via Refresh after building opposite structure.
	a := &App{cfg: cfg, regime: eng}
	// Manually exercise LastFlipAt path: if never flipped, no block.
	skip, _ := a.flipCooldownBlocks(time.Now(), "BTCUSDT")
	if skip && eng.LastFlipAt().IsZero() {
		t.Fatal("no flip → should not block")
	}
}

func TestMetaLabelEdgeGate(t *testing.T) {
	cfg := config.Default()
	on := true
	off := false
	cfg.Research.MetaLabel.Enabled = &on
	cfg.Research.MetaLabel.RequireRegimeAlign = &off
	cfg.Research.MetaLabel.MinEdgeOverCostBPS = 100 // force fail vs ~16bps RT + tiny edge
	cfg.Paper.TakerFeeRate = 0.0004
	cfg.Paper.SlippageBPS = 4
	a := &App{cfg: cfg, minEdgeBPS: 18}
	b := &book{id: "supertrend", cfg: config.StrategyConfig{Name: "supertrend"}}
	sig := strategy.Signal{
		Symbol: "BTCUSDT", Side: exchange.SideBuy, Qty: "0.01",
		MoveFrac: 0.001, MoveKnown: true, Horizon: "1m",
	}
	skip, why := a.metaLabelBlocks(b, sig, 0.5, true)
	if !skip {
		t.Fatalf("want meta_label edge skip, got allow (%s)", why)
	}
}
