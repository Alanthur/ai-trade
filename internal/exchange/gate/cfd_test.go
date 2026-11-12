package gate

import (
	"testing"

	"ai-trade/internal/exchange"
)

func TestCFDSideHelpers(t *testing.T) {
	if cfdSide(exchange.SideBuy) != 2 || cfdSide(exchange.SideSell) != 1 {
		t.Fatal("side map")
	}
	if cfdSideToExchange(2) != exchange.SideBuy || cfdSideToExchange(1) != exchange.SideSell {
		t.Fatal("side reverse")
	}
	if cfdOrderState(4) != "filled" {
		t.Fatalf("state=%s", cfdOrderState(4))
	}
}

func TestMergeBalanceSnapshots(t *testing.T) {
	a := exchange.BalanceSnapshot{
		TotalWalletBalance: "100",
		AvailableBalance:   "80",
		TotalUnrealizedPnL: "1",
		TotalMarginBalance: "100",
	}
	b := exchange.BalanceSnapshot{
		TotalWalletBalance: "50",
		AvailableBalance:   "40",
		TotalUnrealizedPnL: "-2",
		TotalMarginBalance: "45",
	}
	got := mergeBalanceSnapshots(a, b)
	if got.TotalWalletBalance != "150" || got.AvailableBalance != "120" {
		t.Fatalf("got %+v", got)
	}
	if got.TotalUnrealizedPnL != "-1" {
		t.Fatalf("upnl=%s", got.TotalUnrealizedPnL)
	}
}

func TestParseTradfiCreateID(t *testing.T) {
	raw := []byte(`{"data":{"id":"117"},"timestamp":1}`)
	if got := parseTradfiCreateID(raw); got != "117" {
		t.Fatalf("got %q", got)
	}
}

func TestNewRESTCFDFlag(t *testing.T) {
	off := false
	r, err := NewREST(RESTConfig{CFDEnabled: &off})
	if err != nil {
		t.Fatal(err)
	}
	if r.cfdEnabled {
		t.Fatal("expected cfd off")
	}
	r2, err := NewREST(RESTConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if !r2.cfdEnabled {
		t.Fatal("default cfd on")
	}
}
