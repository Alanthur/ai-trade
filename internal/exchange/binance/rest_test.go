package binance

import "testing"

func TestFormatQty(t *testing.T) {
	got, err := formatQty("BTCUSDT", "0.001234")
	if err != nil {
		t.Fatal(err)
	}
	if got != "0.001" {
		t.Fatalf("got %s", got)
	}
	if _, err := formatQty("ETHUSDT", "0.0004"); err == nil {
		t.Fatal("expected zero-round error")
	}
	got, err = formatQty("SPYUSDT", "0.019")
	if err != nil {
		t.Fatal(err)
	}
	if got != "0.01" {
		t.Fatalf("SPY step got %s", got)
	}
	if _, err := formatQty("QQQUSDT", "0.009"); err == nil {
		t.Fatal("expected QQQ zero-round error")
	}
}

func TestSanitizeClientID(t *testing.T) {
	got := sanitizeClientID("ema_cross-open!")
	if got != "ema_cross-open-" {
		t.Fatalf("got %q", got)
	}
	long := stringsRepeat("a", 50)
	if len(sanitizeClientID(long)) != 36 {
		t.Fatalf("len=%d", len(sanitizeClientID(long)))
	}
}

func stringsRepeat(s string, n int) string {
	out := make([]byte, 0, n*len(s))
	for i := 0; i < n; i++ {
		out = append(out, s...)
	}
	return string(out)
}

func TestAvgFromCumQuote(t *testing.T) {
	got := avgFromCumQuote("20000", "0.2")
	if got != "100000" {
		t.Fatalf("got %s", got)
	}
}
