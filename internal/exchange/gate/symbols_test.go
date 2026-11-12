package gate

import (
	"testing"

	"ai-trade/internal/exchange"
)

func TestMapSymbolFutures(t *testing.T) {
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
	if got := CanonicalSymbol("BTC_USDT"); got != "BTCUSDT" {
		t.Fatalf("canonical=%s", got)
	}
}

func TestMapSymbolCFDIndices(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"SPYUSDT", "US500"},
		{"QQQUSDT", "NAS100"},
		{"DIAUSDT", "US30"},
		{"US500", "US500"},
		{"NAS100", "NAS100"},
		{"US30", "US30"},
		{"SPY", "US500"},
		{"QQQ", "NAS100"},
	}
	for _, tc := range cases {
		got, err := MapSymbol(exchange.Symbol(tc.in))
		if err != nil || got != tc.want {
			t.Fatalf("%s: got %q err=%v want %s", tc.in, got, err, tc.want)
		}
		if !IsCFDSymbol(exchange.Symbol(tc.in)) {
			t.Fatalf("%s should be CFD", tc.in)
		}
	}
	if IsCFDSymbol(exchange.Symbol("BTCUSDT")) {
		t.Fatal("BTCUSDT must stay futures")
	}
	if got := CanonicalSymbol("US500"); got != "SPYUSDT" {
		t.Fatalf("US500 canonical=%s", got)
	}
	if got := CanonicalSymbol("NAS100"); got != "QQQUSDT" {
		t.Fatalf("NAS100 canonical=%s", got)
	}
	if got := CanonicalSymbol("US30"); got != "DIAUSDT" {
		t.Fatalf("US30 canonical=%s", got)
	}
}

func TestMapSymbolRejectNonsense(t *testing.T) {
	if _, err := MapSymbol(exchange.Symbol("IWMUSDT")); err == nil {
		t.Fatal("expected reject for IWMUSDT")
	}
	if _, err := MapSymbol(exchange.Symbol("NOTASYMBOL")); err == nil {
		t.Fatal("expected reject for nonsense")
	}
}

func TestClassOf(t *testing.T) {
	c, err := ClassOf("ETHUSDT")
	if err != nil || c != InstrumentFutures {
		t.Fatalf("eth class=%s err=%v", c, err)
	}
	c, err = ClassOf("SPYUSDT")
	if err != nil || c != InstrumentCFD {
		t.Fatalf("spy class=%s err=%v", c, err)
	}
}
