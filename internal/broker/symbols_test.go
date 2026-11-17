package broker

import (
	"testing"

	"ai-trade/internal/exchange"
)

func TestSupportsSymbolBinanceCryptoGateCFD(t *testing.T) {
	if !SupportsSymbol(NameBinance, "BTCUSDT") {
		t.Fatal("binance should support BTCUSDT")
	}
	if !SupportsSymbol(NameBinance, "ETHUSDT") {
		t.Fatal("binance should support ETHUSDT")
	}
	if SupportsSymbol(NameBinance, "SPYUSDT") {
		t.Fatal("binance must reject SPYUSDT (US-index → Gate CFD)")
	}
	if SupportsSymbol(NameBinance, "QQQUSDT") {
		t.Fatal("binance must reject QQQUSDT")
	}
	if SupportsSymbol(NameBinance, "DIAUSDT") {
		t.Fatal("binance must reject DIAUSDT")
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
	if SupportsSymbol(NameGate, "BTCUSDT") {
		t.Fatal("gate must reject BTCUSDT (crypto → Binance)")
	}
	if SupportsSymbol(NameGate, "ETHUSDT") {
		t.Fatal("gate must reject ETHUSDT")
	}
}

func TestResolveTargetsAssetSplit(t *testing.T) {
	got := ResolveTargets([]string{"binance", "gate"}, nil, "BTCUSDT")
	if len(got) != 1 || got[0] != "binance" {
		t.Fatalf("crypto got %v", got)
	}
	got = ResolveTargets([]string{"binance", "gate"}, []string{"binance"}, "BTCUSDT")
	if len(got) != 1 || got[0] != "binance" {
		t.Fatalf("allow got %v", got)
	}
	got = ResolveTargets([]string{"binance", "gate"}, nil, "SPYUSDT")
	if len(got) != 1 || got[0] != "gate" {
		t.Fatalf("us index gate-only got %v", got)
	}
	got = ResolveTargets([]string{"binance", "gate"}, []string{"binance", "gate"}, "QQQUSDT")
	if len(got) != 1 || got[0] != "gate" {
		t.Fatalf("qqq got %v", got)
	}
	got = ResolveTargets([]string{"binance", "gate"}, nil, "DIAUSDT")
	if len(got) != 1 || got[0] != "gate" {
		t.Fatalf("dow gate-only got %v", got)
	}
	got = ResolveTargets([]string{"binance", "gate"}, []string{"binance"}, "SPYUSDT")
	if len(got) != 0 {
		t.Fatalf("binance-only allow must not route SPY, got %v", got)
	}
}

func TestMapSymbolFor(t *testing.T) {
	got, err := MapSymbolFor(NameBinance, exchange.Symbol("ETHUSDT"))
	if err != nil || got != "ETHUSDT" {
		t.Fatalf("binance eth got %q err=%v", got, err)
	}
	if _, err := MapSymbolFor(NameGate, exchange.Symbol("ETHUSDT")); err == nil {
		t.Fatal("gate must reject ETHUSDT")
	}
	got, err = MapSymbolFor(NameGate, exchange.Symbol("SPYUSDT"))
	if err != nil || got != "US500" {
		t.Fatalf("cfd got %q err=%v", got, err)
	}
	got, err = MapSymbolFor(NameGate, exchange.Symbol("QQQUSDT"))
	if err != nil || got != "NAS100" {
		t.Fatalf("cfd nas got %q err=%v", got, err)
	}
	if _, err := MapSymbolFor(NameBinance, exchange.Symbol("SPYUSDT")); err == nil {
		t.Fatal("binance must reject SPYUSDT")
	}
}
