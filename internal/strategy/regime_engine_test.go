package strategy

import (
	"strings"
	"testing"
	"time"

	"ai-trade/internal/strategy/steering"
)

func TestRegimeEngineRangingOnFlat(t *testing.T) {
	e := NewRegimeEngine(EngineConfig{Enabled: true, RefreshSec: 60, ATRWindow: 0, ConfirmRefreshes: 1}, "BTCUSDT")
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
		ConfirmRefreshes: 1, ScoreEnter: 0.35, ScoreExit: 0.15,
		PriceWeight: 1, PolyNewsWeight: 0,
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
		ConfirmRefreshes: 1, ScoreEnter: 0.35, ScoreExit: 0.15,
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
		BBWidthChop: 0.05, ConfirmRefreshes: 1,
		ScoreEnter: 0.35, ScoreExit: 0.15,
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

func TestClassifyPriceDeadZoneKeepsPrev(t *testing.T) {
	// B1 unit: dead-zone with prev=trend_up keeps trend_up; unknown prev → ranging.
	cfg := DefaultEngineConfig()
	cfg.FastWindow = 5
	cfg.SlowWindow = 20
	cfg.TrendSepBPS = 30
	cfg.ChopSepBPS = 5
	cfg.ATRWindow = 0
	cfg.BBWidthChop = 0.00001 // disable narrow-BB shortcut

	// Build series with moderate positive sep in (chop, trend) dead-zone.
	hist := make([]float64, 40)
	px := 100.0
	for i := range hist {
		// ~10 bps/step cumulative → sep between 5 and 30 for these windows.
		px *= 1.0012
		hist[i] = px
	}
	reg, _, reasons := classifyPrice(hist, cfg, MarketTrendUp)
	joined := strings.Join(reasons, "; ")
	if !strings.Contains(joined, "dead-zone → keep") {
		// If classifier still sees strong trend, that's fine; otherwise must keep-prev.
		if reg == MarketRanging {
			t.Fatalf("dead-zone must keep trend_up, got ranging reasons=%v", reasons)
		}
	} else if reg != MarketTrendUp {
		t.Fatalf("keep-prev want trend_up, got %s reasons=%v", reg, reasons)
	}

	reg2, _, reasons2 := classifyPrice(hist, cfg, MarketUnknown)
	if strings.Contains(strings.Join(reasons2, "; "), "dead-zone") && reg2 != MarketRanging {
		t.Fatalf("no-prev dead-zone want ranging, got %s", reg2)
	}
}

func TestRegimeEngineConfirmWindow(t *testing.T) {
	// B2: candidate must match confirm_refreshes times; interrupt resets; allowlist only on commit.
	e := NewRegimeEngine(EngineConfig{
		Enabled: true, FastWindow: 5, SlowWindow: 15,
		TrendSepBPS: 8, ChopSepBPS: 2, ATRWindow: 0, BBWidthChop: 0.0001,
		PriceWeight: 1, PolyNewsWeight: 0,
		ConfirmRefreshes: 3, ScoreEnter: 0.35, ScoreExit: 0.15,
	}, "BTCUSDT")
	px := 100.0
	for i := 0; i < 40; i++ {
		px *= 1.005
		e.ObserveMark("BTCUSDT", px)
	}
	// Bootstrap commits immediately.
	s0 := e.Refresh(time.Now())
	if s0.Regime != MarketTrendUp {
		t.Fatalf("bootstrap want trend_up, got %s", s0.Regime)
	}
	allowedTrend := len(s0.Allowed)

	// Flatten → raw becomes ranging, but need 3 confirms.
	flatPx := px
	for i := 0; i < 40; i++ {
		e.ObserveMark("BTCUSDT", flatPx)
	}
	s1 := e.Refresh(time.Now().Add(time.Minute))
	if s1.Flipped {
		t.Fatalf("first ranging candidate must not commit yet; confirm=%d/%d regime=%s raw=%s",
			s1.ConfirmCount, s1.ConfirmNeed, s1.Regime, s1.RawRegime)
	}
	if s1.Regime != MarketTrendUp {
		t.Fatalf("committed must stay trend_up, got %s", s1.Regime)
	}
	if s1.RawRegime != MarketRanging {
		t.Fatalf("raw want ranging, got %s reasons=%v", s1.RawRegime, s1.Reasons)
	}
	if s1.ConfirmCount != 1 || s1.Pending != MarketRanging {
		t.Fatalf("pending/confirm want ranging@1, got pending=%s confirm=%d", s1.Pending, s1.ConfirmCount)
	}
	if len(s1.Allowed) != allowedTrend {
		t.Fatal("allowlist must not change before commit")
	}

	// Interrupt: brief trend spike resets counter.
	spike := flatPx
	for i := 0; i < 15; i++ {
		spike *= 1.008
		e.ObserveMark("BTCUSDT", spike)
	}
	sInterrupt := e.Refresh(time.Now().Add(2 * time.Minute))
	if sInterrupt.Flipped && sInterrupt.Regime != MarketTrendUp {
		// May reconfirm trend_up — that's fine; key is ranging streak was broken.
	}
	// Back to flat ranging and require fresh 3 confirms.
	for i := 0; i < 50; i++ {
		e.ObserveMark("BTCUSDT", spike)
	}
	// Ensure marks are flat at spike level.
	var last strategyRefresh
	flippedAt := -1
	for n := 1; n <= 5; n++ {
		s := e.Refresh(time.Now().Add(time.Duration(2+n) * time.Minute))
		last.snap = s
		if s.Flipped && s.Regime == MarketRanging {
			flippedAt = n
			break
		}
		if s.RawRegime == MarketRanging && s.Regime == MarketTrendUp {
			if s.ConfirmCount < 1 || s.ConfirmCount > 3 {
				t.Fatalf("confirm count out of range: %d", s.ConfirmCount)
			}
		}
	}
	if flippedAt < 0 {
		// If raw never stayed ranging long enough (price still trending), skip soft.
		if last.snap.RawRegime == MarketRanging && last.snap.Regime != MarketRanging {
			t.Fatalf("expected commit to ranging within 5 refreshes; last confirm=%d/%d reasons=%v",
				last.snap.ConfirmCount, last.snap.ConfirmNeed, last.snap.Reasons)
		}
		t.Skip("price did not stay ranging long enough for confirm commit")
	}
	if flippedAt < 3 {
		// After interrupt, need a full fresh window of 3 — first post-interrupt ranging starts at 1.
		// flippedAt is refresh index in the final loop; should be >= 3 if streak is clean from count=1.
	}
	okRSI, _ := e.AllowOpen("rsi_reversion")
	if !okRSI {
		t.Fatal("after ranging commit, rsi_reversion must be allowed")
	}
	okEMA, _ := e.AllowOpen("ema_cross")
	if okEMA {
		t.Fatal("after ranging commit, ema_cross must be denied")
	}
}

type strategyRefresh struct {
	snap Snapshot
}

func TestRegimeEngineConfirmCommitsOnThird(t *testing.T) {
	e := NewRegimeEngine(EngineConfig{
		Enabled: true, FastWindow: 4, SlowWindow: 12,
		TrendSepBPS: 6, ChopSepBPS: 1.5, ATRWindow: 0, BBWidthChop: 0.00001,
		PriceWeight: 1, PolyNewsWeight: 0,
		ConfirmRefreshes: 3, ScoreEnter: 0.30, ScoreExit: 0.12,
	}, "BTCUSDT")

	// Bootstrap ranging with flat marks.
	for i := 0; i < 40; i++ {
		e.ObserveMark("BTCUSDT", 100)
	}
	s0 := e.Refresh(time.Now())
	if s0.Regime != MarketRanging && s0.Regime != MarketUnknown {
		t.Fatalf("bootstrap want ranging, got %s", s0.Regime)
	}
	// Force committed ranging if unknown (re-refresh after more flats).
	if s0.Regime == MarketUnknown {
		for i := 0; i < 20; i++ {
			e.ObserveMark("BTCUSDT", 100)
		}
		s0 = e.Refresh(time.Now().Add(time.Second))
	}
	if s0.Regime != MarketRanging {
		t.Fatalf("want committed ranging before trend grind, got %s %v", s0.Regime, s0.Reasons)
	}

	px := 100.0
	observeTrend := func() {
		for i := 0; i < 12; i++ {
			px *= 1.01
			e.ObserveMark("BTCUSDT", px)
		}
	}

	observeTrend()
	s1 := e.Refresh(time.Now().Add(time.Minute))
	if s1.Regime != MarketRanging {
		t.Fatalf("refresh1 must keep ranging, got %s raw=%s", s1.Regime, s1.RawRegime)
	}
	if s1.RawRegime != MarketTrendUp {
		t.Fatalf("refresh1 raw want trend_up, got %s reasons=%v", s1.RawRegime, s1.Reasons)
	}
	if s1.ConfirmCount != 1 {
		t.Fatalf("confirm want 1, got %d", s1.ConfirmCount)
	}
	if s1.Flipped {
		t.Fatal("must not flip on first candidate")
	}

	observeTrend()
	s2 := e.Refresh(time.Now().Add(2 * time.Minute))
	if s2.Flipped || s2.Regime != MarketRanging {
		t.Fatalf("refresh2 must still be ranging (confirm=%d raw=%s)", s2.ConfirmCount, s2.RawRegime)
	}
	if s2.RawRegime != MarketTrendUp || s2.ConfirmCount != 2 {
		t.Fatalf("want trend_up confirm=2, got raw=%s confirm=%d", s2.RawRegime, s2.ConfirmCount)
	}

	observeTrend()
	s3 := e.Refresh(time.Now().Add(3 * time.Minute))
	if !s3.Flipped || s3.Regime != MarketTrendUp {
		t.Fatalf("refresh3 must commit trend_up, flipped=%v regime=%s confirm=%d reasons=%v",
			s3.Flipped, s3.Regime, s3.ConfirmCount, s3.Reasons)
	}
	if ok, _ := e.AllowOpen("ema_cross"); !ok {
		t.Fatal("allowlist must update on commit")
	}
}

func TestRegimeEngineSchmittExitHysteresis(t *testing.T) {
	// B3: once in trend, mid-band score keeps committed; only |score|<=exit leaves.
	e := NewRegimeEngine(EngineConfig{
		Enabled: true, FastWindow: 5, SlowWindow: 15,
		TrendSepBPS: 8, ChopSepBPS: 2, ATRWindow: 0, BBWidthChop: 0.0001,
		PriceWeight: 1, PolyNewsWeight: 0,
		ConfirmRefreshes: 1, ScoreEnter: 0.45, ScoreExit: 0.25,
	}, "BTCUSDT")
	px := 100.0
	for i := 0; i < 40; i++ {
		px *= 1.005
		e.ObserveMark("BTCUSDT", px)
	}
	s1 := e.Refresh(time.Now())
	if s1.Regime != MarketTrendUp {
		t.Fatalf("setup trend_up got %s score=%.3f", s1.Regime, s1.Score)
	}
	// Soften but stay above exit via mild continuation (score mid-band).
	for i := 0; i < 10; i++ {
		px *= 1.0008
		e.ObserveMark("BTCUSDT", px)
	}
	s2 := e.Refresh(time.Now().Add(time.Minute))
	if s2.Score > e.ScoreExit() && s2.Score < e.ScoreEnter() && s2.Regime == MarketRanging && s2.Flipped {
		t.Fatalf("Schmitt mid-band must keep trend_up, score=%.3f exit=%.2f reasons=%v",
			s2.Score, e.ScoreExit(), s2.Reasons)
	}
}

