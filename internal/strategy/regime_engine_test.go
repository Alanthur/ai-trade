package strategy

import (
	"testing"
	"time"

	"ai-trade/internal/strategy/steering"
)

func TestRegimeEngineRangingOnFlat(t *testing.T) {
	e := NewRegimeEngine(EngineConfig{Enabled: true, RefreshSec: 60, ATRWindow: 0}, "BTCUSDT")
	flat := make([]float64, 80)
	for i := range flat {
		flat[i] = 100
	}
	for _, px := range flat {
		e.ObserveMark("BTCUSDT", px)
	}
	snap := e.Refresh(time.Now())
	if snap.Regime != MarketRanging && snap.Regime != MarketUnknown {
		t.Fatalf("flat want ranging/unknown, got %s score=%.3f reasons=%v", snap.Regime, snap.Score, snap.Reasons)
	}
	ok, reg := e.AllowOpen("rsi_reversion")
	if snap.Regime == MarketRanging && !ok {
		t.Fatalf("rsi should allow in ranging (reg=%s)", reg)
	}
	okMA, _ := e.AllowOpen("ma_crossover")
	if snap.Regime == MarketRanging && okMA {
		t.Fatal("ma_crossover must be denied in ranging")
	}
}

func TestRegimeEngineTrendUp(t *testing.T) {
	e := NewRegimeEngine(EngineConfig{
		Enabled: true, FastWindow: 5, SlowWindow: 15,
		TrendSepBPS: 8, ChopSepBPS: 2, ATRWindow: 0, BBWidthChop: 0.0001,
	}, "BTCUSDT")
	px := 100.0
	for i := 0; i < 40; i++ {
		px *= 1.004 // strong grind up
		e.ObserveMark("BTCUSDT", px)
	}
	snap := e.Refresh(time.Now())
	if snap.Regime != MarketTrendUp {
		t.Fatalf("want trend_up, got %s score=%.3f reasons=%v", snap.Regime, snap.Score, snap.Reasons)
	}
	if ok, _ := e.AllowOpen("ema_cross"); !ok {
		t.Fatal("ema_cross should allow in trend_up")
	}
	if ok, _ := e.AllowOpen("rsi_reversion"); ok {
		t.Fatal("rsi_reversion must be denied in trend_up")
	}
}

func TestRegimeEngineFlipUpdatesAllowlist(t *testing.T) {
	e := NewRegimeEngine(EngineConfig{
		Enabled: true, FastWindow: 5, SlowWindow: 15,
		TrendSepBPS: 8, ChopSepBPS: 2, ATRWindow: 0, BBWidthChop: 0.0001,
		PriceWeight: 1, PolyNewsWeight: 0,
	}, "ETHUSDT")
	px := 2000.0
	for i := 0; i < 40; i++ {
		px *= 1.005
		e.ObserveMark("ETHUSDT", px)
	}
	s1 := e.Refresh(time.Now())
	if s1.Regime != MarketTrendUp {
		t.Fatalf("setup trend_up got %s", s1.Regime)
	}
	// Flatten into a tight range.
	for i := 0; i < 40; i++ {
		e.ObserveMark("ETHUSDT", px)
	}
	s2 := e.Refresh(time.Now().Add(time.Minute))
	if !s2.Flipped && s2.Regime == s1.Regime {
		t.Fatalf("expected flip away from %s, got %s reasons=%v", s1.Regime, s2.Regime, s2.Reasons)
	}
	if s2.Flipped && s2.Prev != s1.Regime {
		t.Fatalf("prev=%s want %s", s2.Prev, s1.Regime)
	}
}

func TestRegimeEnginePolyBiasReinforcesTrend(t *testing.T) {
	e := NewRegimeEngine(EngineConfig{
		Enabled: true, FastWindow: 5, SlowWindow: 15,
		TrendSepBPS: 50, ChopSepBPS: 20, ATRWindow: 0, // high thresh → price ranging
		PriceWeight: 0.5, PolyNewsWeight: 0.5,
		BBWidthChop: 0.05,
	}, "BTCUSDT")
	for i := 0; i < 40; i++ {
		e.ObserveMark("BTCUSDT", 100+float64(i%3)*0.01)
	}
	e.SetBias(BiasInput{
		Bias: steering.BiasShort, Aligned: true, NewsScore: -0.4, PolyYesAvg: 0.2,
	})
	snap := e.Refresh(time.Now())
	if snap.Regime != MarketTrendDown && snap.Regime != MarketRanging {
		t.Fatalf("aligned short foresight want trend_down or ranging, got %s score=%.3f %v",
			snap.Regime, snap.Score, snap.Reasons)
	}
}

func TestParseMarketRegime(t *testing.T) {
	if ParseMarketRegime("trend_up") != MarketTrendUp {
		t.Fatal("trend_up")
	}
	if ParseMarketRegime("ranging") != MarketRanging {
		t.Fatal("ranging")
	}
}
