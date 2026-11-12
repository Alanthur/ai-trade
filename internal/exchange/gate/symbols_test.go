package gate

import (
	"testing"

	"ai-trade/internal/exchange"
)

func TestMapSymbol(t *testing.T) {
	got, err := MapSymbol(exchange.Symbol("BTCUSDT"))
	if err != nil || got != "BTC_USDT" {
		t.Fatalf("got %q err=%v", got, err)
	}
	got, err = MapSymbol(exchange.Symbol("ETH_USDT"))
	if err != nil || got != "ETH_USDT" {
		t.Fatalf("passthrough got %q err=%v", got, err)
	}
	if _, err := MapSymbol(exchange.Symbol("")); err == nil {
		t.Fatal("expected empty error")
	}
	if _, err := MapSymbol(exchange.Symbol("SPYUSDT")); err == nil {
		t.Fatal("expected TradFi reject for SPYUSDT")
	}
	if _, err := MapSymbol(exchange.Symbol("QQQUSDT")); err == nil {
		t.Fatal("expected TradFi reject for QQQUSDT")
	}
	if got := CanonicalSymbol("BTC_USDT"); got != "BTCUSDT" {
		t.Fatalf("canonical=%s", got)
	}
}
