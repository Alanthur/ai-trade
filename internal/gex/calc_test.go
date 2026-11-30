package gex

import (
	"math"
	"testing"
	"time"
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
