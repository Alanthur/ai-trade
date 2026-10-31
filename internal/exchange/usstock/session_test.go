package usstock

import (
	"testing"
	"time"

	"ai-trade/internal/exchange"
)

func TestIsRegularSessionDST(t *testing.T) {
	loc, err := NewYorkLocation()
	if err != nil {
		t.Fatalf("load NY: %v", err)
	}
	// 2026-11-02 is Monday; US still on EDT until first Sunday Nov (Nov 1 2026).
	// Use a known EDT Monday in summer and EST Monday in winter.
	summerOpen := time.Date(2026, 7, 6, 9, 30, 0, 0, loc) // Mon Jul 6 09:30 EDT
	if !IsRegularSession(summerOpen) {
		t.Fatalf("expected RTH open at %v", summerOpen)
	}
	summerPre := time.Date(2026, 7, 6, 9, 29, 0, 0, loc)
	if IsRegularSession(summerPre) {
		t.Fatalf("expected closed pre-open at %v", summerPre)
	}
	summerClose := time.Date(2026, 7, 6, 16, 0, 0, 0, loc)
	if IsRegularSession(summerClose) {
		t.Fatalf("expected closed at close %v", summerClose)
	}
	winterOpen := time.Date(2026, 1, 5, 9, 30, 0, 0, loc) // Mon Jan 5 EST
	if !IsRegularSession(winterOpen) {
		t.Fatalf("expected RTH open winter %v", winterOpen)
	}
	weekend := time.Date(2026, 7, 4, 12, 0, 0, 0, loc) // Sat
	if IsRegularSession(weekend) {
		t.Fatalf("weekend should be closed")
	}
}

func TestUSEquityRTHCalendar(t *testing.T) {
	cal := USEquityRTH{}
	loc, _ := NewYorkLocation()
	open := time.Date(2026, 7, 6, 10, 0, 0, 0, loc)
	if !cal.IsOpen(open, exchange.AssetClassUSEquity) {
		t.Fatal("want US equity open")
	}
	if cal.SessionLabel(open, exchange.AssetClassUSEquity) != "rth" {
		t.Fatalf("label=%s", cal.SessionLabel(open, exchange.AssetClassUSEquity))
	}
	if !cal.IsOpen(open, exchange.AssetClassCryptoPerp) {
		t.Fatal("crypto always open on this calendar")
	}
	closed := time.Date(2026, 7, 6, 20, 0, 0, 0, loc)
	if cal.IsOpen(closed, exchange.AssetClassUSEquity) {
		t.Fatal("want US equity closed after RTH")
	}
}

func TestReturnBPSOver(t *testing.T) {
	base := time.Date(2026, 7, 6, 14, 0, 0, 0, time.UTC)
	bars := []ChartBar{
		{Time: base, Close: 100},
		{Time: base.Add(5 * time.Minute), Close: 100.5},
		{Time: base.Add(15 * time.Minute), Close: 101},
	}
	bps, ok := returnBPSOver(bars, 15*time.Minute)
	if !ok {
		t.Fatal("expected ok")
	}
	// (101-100)/100 * 10000 = 100 bps
	if bps < 99 || bps > 101 {
		t.Fatalf("bps=%v want ~100", bps)
	}
}

func TestLeadPollerClosedSession(t *testing.T) {
	p := NewLeadPoller(DefaultLeadConfig())
	loc, _ := NewYorkLocation()
	p.Clock = func() time.Time {
		return time.Date(2026, 7, 4, 12, 0, 0, 0, loc) // Saturday
	}
	snap, err := p.Poll(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if snap.SessionOpen || snap.Bias != BiasFlat {
		t.Fatalf("want idle closed session, got %+v", snap)
	}
}
