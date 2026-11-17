package gate

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"ai-trade/internal/exchange"
)

func TestPartitionMarketSymbols(t *testing.T) {
	bin, cfd := PartitionMarketSymbols([]exchange.Symbol{"BTCUSDT", "ETHUSDT", "SPYUSDT", "QQQUSDT", "DIAUSDT", "DIA"})
	if len(bin) != 2 || bin[0] != "BTCUSDT" || bin[1] != "ETHUSDT" {
		t.Fatalf("binance=%v want BTC+ETH only", bin)
	}
	if len(cfd) != 3 {
		t.Fatalf("cfd=%v want SPY+QQQ+DIA", cfd)
	}
	seen := map[exchange.Symbol]bool{}
	for _, s := range cfd {
		seen[s] = true
	}
	for _, want := range []exchange.Symbol{"SPYUSDT", "QQQUSDT", "DIAUSDT"} {
		if !seen[want] {
			t.Fatalf("missing CFD %s in %v", want, cfd)
		}
	}
}

func TestCFDFeedRunAll(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v4/tradfi/symbols/US30/tickers" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]string{"last_price": "52500.5"},
			"timestamp": 1,
		})
	}))
	defer srv.Close()

	feed := NewCFDFeed(CFDFeedConfig{BaseURL: srv.URL, Interval: 50 * time.Millisecond})
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()

	marks := make(chan exchange.MarkPrice, 8)
	ticks := make(chan exchange.Tick, 8)
	klines := make(chan exchange.Kline, 8)
	errCh := make(chan error, 1)
	go func() {
		errCh <- feed.RunAll(ctx, []exchange.Symbol{"DIAUSDT"}, marks, klines, ticks)
	}()

	select {
	case m := <-marks:
		if m.Symbol != "DIAUSDT" || m.Price != "52500.5" {
			t.Fatalf("mark=%+v", m)
		}
	case <-ctx.Done():
		t.Fatal("timeout waiting for mark")
	}
	select {
	case tk := <-ticks:
		if tk.Symbol != "DIAUSDT" || tk.Price != "52500.5" {
			t.Fatalf("tick=%+v", tk)
		}
	case <-ctx.Done():
		t.Fatal("timeout waiting for tick")
	}
	<-ctx.Done()
	if err := <-errCh; err != nil && err != context.DeadlineExceeded && err != context.Canceled {
		t.Fatalf("run err=%v", err)
	}
}
