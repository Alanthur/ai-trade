package binance

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"ai-trade/internal/exchange"
)

func TestParseFunding(t *testing.T) {
	if ParseFundingAbs("0.0005") != 0.0005 {
		t.Fatal(ParseFundingAbs("0.0005"))
	}
	if ParseFundingSigned("-0.0008") != -0.0008 {
		t.Fatal(ParseFundingSigned("-0.0008"))
	}
}

func TestFetchPremiumIndexMock(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"symbol":"BTCUSDT","markPrice":"100","indexPrice":"100","lastFundingRate":"0.00010000","nextFundingTime":0,"time":0}`))
	}))
	defer srv.Close()
	cli := &FundingClient{BaseURL: srv.URL, HTTPClient: srv.Client()}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	idx, err := cli.FetchPremiumIndex(ctx, exchange.Symbol("BTCUSDT"))
	if err != nil {
		t.Fatal(err)
	}
	if idx.LastFundingRate != "0.00010000" {
		t.Fatalf("%+v", idx)
	}
}
