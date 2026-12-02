package gex

import (
	"math"
	"testing"
	"time"

	"ai-trade/internal/strategy"
)

func TestParseOCC(t *testing.T) {
	root, exp, isCall, strike, ok := ParseOCC("SPY261204C00730000")
	if !ok || root != "SPY" || !isCall || math.Abs(strike-730) > 1e-9 {
		t.Fatalf("call parse got root=%s call=%v strike=%v ok=%v", root, isCall, strike, ok)
	}
	if FormatExpiry(exp) != "2026-12-04" {
		t.Fatalf("expiry %s", FormatExpiry(exp))
	}
	root, _, isCall, strike, ok = ParseOCC("QQQ261201P00655000")
	if !ok || root != "QQQ" || isCall || math.Abs(strike-655) > 1e-9 {
		t.Fatalf("put parse got root=%s call=%v strike=%v ok=%v", root, isCall, strike, ok)
	}
	if _, _, _, _, ok = ParseOCC("B1SPY261204C00695000"); ok {
		// root becomes B — reject via caller symbol filter; parse may still succeed with root=B
		// Ensure strike path doesn't panic; symbol filter drops non-SPY roots.
	}
}

func TestAggregateSymbolSpotGammaSign(t *testing.T) {
	asOf := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	exp := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	contracts := []Contract{
		{Root: "SPY", Expiry: exp, IsCall: true, Strike: 730, OI: 1000, Gamma: 0.05},
		{Root: "SPY", Expiry: exp, IsCall: false, Strike: 730, OI: 100, Gamma: 0.05},
	}
	got := AggregateSymbol("SPY", 730, contracts, 7, asOf)
	if got.Contracts != 2 {
		t.Fatalf("contracts=%d", got.Contracts)
	}
	if got.CallGEX <= 0 || got.PutGEX >= 0 {
		t.Fatalf("expected +call -put got call=%v put=%v", got.CallGEX, got.PutGEX)
	}
	if got.NetGEX <= 0 {
		t.Fatalf("call-heavy should be positive net GEX, got %v", got.NetGEX)
	}
	snap := BuildSnapshot("cboe", []SymbolGEX{got}, 0, 0, asOf)
	if snap.Sign != 1 || snap.RegimeHint != "ranging" {
		t.Fatalf("snap sign=%d hint=%s", snap.Sign, snap.RegimeHint)
	}

	// Put-heavy → negative net → trend
	contracts = []Contract{
		{Root: "SPY", Expiry: exp, IsCall: true, Strike: 730, OI: 100, Gamma: 0.05},
		{Root: "SPY", Expiry: exp, IsCall: false, Strike: 730, OI: 1000, Gamma: 0.05},
	}
	got = AggregateSymbol("SPY", 730, contracts, 7, asOf)
	snap = BuildSnapshot("cboe", []SymbolGEX{got}, 0, 0, asOf)
	if snap.Sign != -1 || snap.RegimeHint != "trend" {
		t.Fatalf("put-heavy snap sign=%d hint=%s net=%v", snap.Sign, snap.RegimeHint, snap.NetGEX)
	}
}

func TestDTE(t *testing.T) {
	exp := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	asOf := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	if d := DTE(exp, asOf); d != 3 {
		t.Fatalf("dte=%d", d)
	}
}

func TestFlipFromStrikeGEX(t *testing.T) {
	// Negative below 100, positive above → flip near 100.
	by := map[float64]float64{
		90:  -50,
		95:  -30,
		100: 10,
		105: 40,
		110: 60,
	}
	flip, ok := FlipFromStrikeGEX(by)
	if !ok {
		t.Fatal("expected flip")
	}
	// Cum: -50, -80, -70, -30, 30 → cross between 105 and 110? 
	// Wait: -50 + -30 = -80; +10 = -70; +40 = -30; +60 = 30. Cross 105→110.
	if flip < 105 || flip > 110 {
		t.Fatalf("flip=%v want in (105,110)", flip)
	}
}

func TestFlipFromStrikeGEXExactZero(t *testing.T) {
	by := map[float64]float64{
		90:  -40,
		100: 40,
		110: 20,
	}
	flip, ok := FlipFromStrikeGEX(by)
	if !ok {
		t.Fatal("expected flip")
	}
	// Cum: -40, 0 at 100 → flip=100
	if math.Abs(flip-100) > 1e-9 {
		t.Fatalf("flip=%v want 100", flip)
	}
}

func TestBandHalfWidthAbs(t *testing.T) {
	if w := BandHalfWidthAbs(500, 0.20, 0); math.Abs(w-1.0) > 1e-9 {
		t.Fatalf("pct band=%v want 1.0", w)
	}
	if w := BandHalfWidthAbs(500, 0.20, 2.5); math.Abs(w-2.5) > 1e-9 {
		t.Fatalf("points override=%v want 2.5", w)
	}
}

func TestRegimeFromFlipHysteresis(t *testing.T) {
	// flip=100, band=1 → [99,101]
	raw, inBand, hold := regimeFromFlip(100.5, 100, 1, true, strategy.MarketRanging, strategy.MarketTrendUp)
	if !inBand || !hold || raw != strategy.MarketRanging {
		t.Fatalf("inside band hold ranging: raw=%s in=%v hold=%v", raw, inBand, hold)
	}
	raw, inBand, hold = regimeFromFlip(98.5, 100, 1, true, strategy.MarketRanging, strategy.MarketRanging)
	if inBand || hold || raw != strategy.MarketTrendUp {
		t.Fatalf("below band → trend: raw=%s in=%v hold=%v", raw, inBand, hold)
	}
	raw, _, hold = regimeFromFlip(102, 100, 1, true, strategy.MarketTrendUp, strategy.MarketTrendUp)
	if hold || raw != strategy.MarketRanging {
		t.Fatalf("above band → ranging: raw=%s hold=%v", raw, hold)
	}
}

func TestAggregateSymbolComputesFlip(t *testing.T) {
	asOf := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	exp := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	// Put-heavy low strikes, call-heavy high → flip somewhere in between.
	contracts := []Contract{
		{Root: "SPY", Expiry: exp, IsCall: false, Strike: 700, OI: 5000, Gamma: 0.05},
		{Root: "SPY", Expiry: exp, IsCall: false, Strike: 710, OI: 4000, Gamma: 0.05},
		{Root: "SPY", Expiry: exp, IsCall: true, Strike: 740, OI: 4000, Gamma: 0.05},
		{Root: "SPY", Expiry: exp, IsCall: true, Strike: 750, OI: 5000, Gamma: 0.05},
	}
	got := AggregateSymbol("SPY", 730, contracts, 7, asOf)
	if !got.FlipOK || got.Flip <= 0 {
		t.Fatalf("expected flip, got ok=%v flip=%v", got.FlipOK, got.Flip)
	}
	snap := BuildSnapshot("cboe", []SymbolGEX{got}, 0, 0, asOf)
	if !snap.FlipOK || snap.Flip != got.Flip {
		t.Fatalf("snapshot flip ok=%v flip=%v", snap.FlipOK, snap.Flip)
	}
}
