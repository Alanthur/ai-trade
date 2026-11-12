package broker

import (
	"testing"

	"ai-trade/internal/exchange"
)

func TestSupportsSymbolBinanceTradFi(t *testing.T) {
	if !SupportsSymbol(NameBinance, "SPYUSDT") {
		t.Fatal("binance should support SPYUSDT")
	}
	if SupportsSymbol(NameGate, "SPYUSDT") {
		t.Fatal("gate must reject SPYUSDT")
	}
	if SupportsSymbol(NameGate, "QQQUSDT") {
		t.Fatal("gate must reject QQQUSDT")
	}
	if !SupportsSymbol(NameGate, "BTCUSDT") {
		t.Fatal("gate should support BTCUSDT")
	}
}

func TestResolveTargetsIntersect(t *testing.T) {
	got := ResolveTargets([]string{"binance", "gate"}, nil, "BTCUSDT")
	if len(got) != 2 || got[0] != "binance" || got[1] != "gate" {
		t.Fatalf("got %v", got)
	}
	got = ResolveTargets([]string{"binance", "gate"}, []string{"binance"}, "BTCUSDT")
	if len(got) != 1 || got[0] != "binance" {
		t.Fatalf("allow got %v", got)
	}
	got = ResolveTargets([]string{"binance", "gate"}, nil, "SPYUSDT")
	if len(got) != 1 || got[0] != "binance" {
		t.Fatalf("tradfi got %v", got)
	}
	got = ResolveTargets([]string{"binance", "gate"}, []string{"gate"}, "SPYUSDT")
	if len(got) != 0 {
		t.Fatalf("gate-only tradfi want empty, got %v", got)
	}
}

func TestMapSymbolFor(t *testing.T) {
	got, err := MapSymbolFor(NameGate, exchange.Symbol("ETHUSDT"))
	if err != nil || got != "ETH_USDT" {
		t.Fatalf("got %q err=%v", got, err)
	}
}
