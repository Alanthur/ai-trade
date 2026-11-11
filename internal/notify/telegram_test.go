package notify

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ai-trade/internal/config"
	"ai-trade/internal/exchange"
)

func TestResolveDisabledWhenEnabledFalse(t *testing.T) {
	off := false
	res := Resolve(config.TelegramConfig{
		Enabled:  &off,
		BotToken: "tok",
		ChatID:   "-1001",
	}, nil)
	if res.Enabled {
		t.Fatalf("want disabled, got %+v", res)
	}
	if !strings.Contains(res.Reason, "enabled=false") {
		t.Fatalf("reason=%q", res.Reason)
	}
}

func TestResolveDisabledWhenSecretsEmpty(t *testing.T) {
	on := true
	res := Resolve(config.TelegramConfig{Enabled: &on}, nil)
	if res.Enabled {
		t.Fatal("empty secrets must disable")
	}
}

func TestResolveEnvOverridesYAML(t *testing.T) {
	on := true
	res := Resolve(config.TelegramConfig{
		Enabled:     &on,
		BotToken:    "yaml-token",
		ChatID:      "yaml-chat",
		BotTokenEnv: "TEST_TG_TOKEN",
		ChatIDEnv:   "TEST_TG_CHAT",
	}, func(k string) (string, bool) {
		switch k {
		case "TEST_TG_TOKEN":
			return "env-token", true
		case "TEST_TG_CHAT":
			return "-100999", true
		default:
			return "", false
		}
	})
	if !res.Enabled || res.BotToken != "env-token" || res.ChatID != "-100999" {
		t.Fatalf("got %+v", res)
	}
}

func TestFormatHTMLOpenAndClose(t *testing.T) {
	open := FormatHTML(TradeEvent{
		Strategy: "ma_crossover",
		Symbol:   "BTCUSDT",
		Side:     exchange.SideBuy,
		Action:   "open",
		Qty:      "0.01",
		Price:    "100000",
		Fee:      "0.4",
		PnL:      "0",
		Leverage: 100,
		Mode:     "PAPER",
		Reason:   "ema cross up",
		Time:     time.Date(2026, 11, 11, 13, 0, 0, 0, time.Local),
	})
	if !strings.Contains(open, "<b>OPEN</b> PAPER") || !strings.Contains(open, "lev=100x") {
		t.Fatalf("open msg=%s", open)
	}
	closeMsg := FormatHTML(TradeEvent{
		Strategy: "tick_momentum",
		Symbol:   "ETHUSDT",
		Side:     exchange.SideSell,
		Action:   "close",
		Qty:      "0.1",
		Price:    "3000",
		Fee:      "0.12",
		PnL:      "12.5",
		Leverage: 50,
		Mode:     "PAPER",
		Reason:   "take_profit_bps unrealized_bps=90.00 >= 80.0",
		Hold:     3*time.Minute + 5*time.Second,
		Time:     time.Date(2026, 11, 11, 13, 5, 0, 0, time.Local),
	})
	if !strings.Contains(closeMsg, "<b>PROFIT</b>") || !strings.Contains(closeMsg, "reason=TP:") {
		t.Fatalf("close profit msg=%s", closeMsg)
	}
	lossMsg := FormatHTML(TradeEvent{
		Action: "close", PnL: "-3.25", Mode: "LIVE", Reason: "stop_loss_bps x", Hold: 90 * time.Second,
		Time: time.Now(),
	})
	if !strings.Contains(lossMsg, "<b>LOSS</b>") || !strings.Contains(lossMsg, "reason=SL:") {
		t.Fatalf("loss msg=%s", lossMsg)
	}
}

func TestBotSendsAsync(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if !strings.Contains(r.URL.Path, "/botTESTTOKEN/sendMessage") {
			t.Errorf("path=%s", r.URL.Path)
		}
		body, _ := io.ReadAll(r.Body)
		var req sendMessageReq
		if err := json.Unmarshal(body, &req); err != nil {
			t.Errorf("json: %v", err)
		}
		if req.ChatID != "-1001" || req.ParseMode != "HTML" {
			t.Errorf("req=%+v", req)
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":{}}`))
	}))
	defer srv.Close()

	on := true
	n := New(config.TelegramConfig{
		Enabled:    &on,
		BotToken:   "TESTTOKEN",
		ChatID:     "-1001",
		TimeoutSec: 2,
	}, slog.Default())
	bot, ok := n.(*Bot)
	if !ok {
		t.Fatalf("want *Bot, got %T", n)
	}
	bot.apiBase = srv.URL

	bot.Notify(TradeEvent{
		Action: "open", Strategy: "ma", Symbol: "BTCUSDT", Side: exchange.SideBuy,
		Qty: "0.001", Price: "1", Mode: "PAPER", Time: time.Now(),
	})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && hits.Load() == 0 {
		time.Sleep(20 * time.Millisecond)
	}
	bot.Close()
	if hits.Load() < 1 {
		t.Fatal("expected at least one telegram POST")
	}
}

func TestNewNopWhenDisabled(t *testing.T) {
	n := New(config.TelegramConfig{}, slog.Default())
	if n.Enabled() {
		t.Fatal("default config must be nop")
	}
	n.Notify(TradeEvent{Action: "open"}) // must not panic
	n.Close()
}
