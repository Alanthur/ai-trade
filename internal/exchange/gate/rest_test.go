package gate

import (
	"crypto/hmac"
	"crypto/sha512"
	"encoding/hex"
	"strings"
	"testing"

	"ai-trade/internal/exchange"

	"github.com/shopspring/decimal"
)

func TestSignRequestEmptyBody(t *testing.T) {
	// Empty payload SHA512 is the well-known Gate example digest.
	const emptyHash = "cf83e1357eefb8bdf1542850d66d8007d620e4050b5715dc83f4a921d36ce9ce47d0d13c5d85f2b0ff8318d2877eec2f63b931bd47417a81a538327af927da3e"
	sum := sha512.Sum512([]byte(""))
	if hex.EncodeToString(sum[:]) != emptyHash {
		t.Fatalf("empty sha512 changed")
	}
	secret := "secret"
	ts := "1541992193"
	got := signRequest(secret, "GET", "/api/v4/futures/usdt/accounts", "", "", ts)
	msg := "GET\n/api/v4/futures/usdt/accounts\n\n" + emptyHash + "\n" + ts
	mac := hmac.New(sha512.New, []byte(secret))
	_, _ = mac.Write([]byte(msg))
	want := hex.EncodeToString(mac.Sum(nil))
	if got != want {
		t.Fatalf("sign mismatch")
	}
}

func TestCoinQtyToSize(t *testing.T) {
	info := contractInfo{
		Quanto:   decimal.RequireFromString("0.0001"),
		OrderMin: 1,
	}
	size, err := coinQtyToSize("0.001", exchange.SideBuy, info)
	if err != nil {
		t.Fatal(err)
	}
	if size != 10 {
		t.Fatalf("buy size=%d", size)
	}
	size, err = coinQtyToSize("0.001", exchange.SideSell, info)
	if err != nil {
		t.Fatal(err)
	}
	if size != -10 {
		t.Fatalf("sell size=%d", size)
	}
	if _, err := coinQtyToSize("0.00005", exchange.SideBuy, info); err == nil {
		t.Fatal("expected zero-round error")
	}
}

func TestSanitizeTextID(t *testing.T) {
	got := sanitizeTextID("ema_cross-open!")
	if got != "t-ema_cross-open-" {
		t.Fatalf("got %q", got)
	}
	long := strings.Repeat("a", 40)
	got = sanitizeTextID(long)
	if !strings.HasPrefix(got, "t-") || len(got) != 2+16 {
		t.Fatalf("got %q len=%d", got, len(got))
	}
}

func TestCanonicalSymbol(t *testing.T) {
	if got := CanonicalSymbol("BTC_USDT"); got != "BTCUSDT" {
		t.Fatalf("got %s", got)
	}
	if got := CanonicalSymbol("eth_usdt"); got != "ETHUSDT" {
		t.Fatalf("got %s", got)
	}
}

func TestNewRESTDisabled(t *testing.T) {
	r, err := NewREST(RESTConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if r.Enabled() {
		t.Fatal("expected disabled")
	}
	_, err = r.PlaceMarket(t.Context(), exchange.OrderRequest{
		Symbol: "BTCUSDT",
		Side:   exchange.SideBuy,
		Qty:    "0.001",
	})
	if err != ErrDisabled {
		t.Fatalf("err=%v", err)
	}
}
