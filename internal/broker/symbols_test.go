package broker

import (
	"testing"

	"ai-trade/internal/exchange"
)

func TestSupportsSymbolBinanceTradFiAndGateCFD(t *testing.T) {
	if !SupportsSymbol(NameBinance, "SPYUSDT") {
		t.Fatal("binance should support SPYUSDT")
	}
	if !SupportsSymbol(NameGate, "SPYUSDT") {
		t.Fatal("gate CFD should support SPYUSDT→US500")
	}
	if !SupportsSymbol(NameGate, "QQQUSDT") {
		t.Fatal("gate CFD should support QQQUSDT→NAS100")
	}
	if !SupportsSymbol(NameGate, "DIAUSDT") {
		t.Fatal("gate CFD should support DIAUSDT→US30")
	}
	if SupportsSymbol(NameBinance, "DIAUSDT") {
		t.Fatal("binance must reject DIAUSDT (no TradFi Dow)")
	}
	if !SupportsSymbol(NameGate, "BTCUSDT") {
		t.Fatal("gate should support BTCUSDT futures")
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
	if len(got) != 2 || got[0] != "binance" || got[1] != "gate" {
		t.Fatalf("us index both venues got %v", got)
	}
	got = ResolveTargets([]string{"binance", "gate"}, []string{"binance", "gate"}, "SPYUSDT")
	if len(got) != 2 {
		t.Fatalf("allow both got %v", got)
	}
	got = ResolveTargets([]string{"binance", "gate"}, nil, "DIAUSDT")
	if len(got) != 1 || got[0] != "gate" {
		t.Fatalf("dow gate-only got %v", got)
	}
}

func TestMapSymbolFor(t *testing.T) {
	got, err := MapSymbolFor(NameGate, exchange.Symbol("ETHUSDT"))
	if err != nil || got != "ETH_USDT" {
		t.Fatalf("got %q err=%v", got, err)
	}
	got, err = MapSymbolFor(NameGate, exchange.Symbol("SPYUSDT"))
	if err != nil || got != "US500" {
		t.Fatalf("cfd got %q err=%v", got, err)
	}
	got, err = MapSymbolFor(NameGate, exchange.Symbol("QQQUSDT"))
	if err != nil || got != "NAS100" {
		t.Fatalf("cfd nas got %q err=%v", got, err)
	}
}
