package notify

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ai-trade/internal/config"
	"ai-trade/internal/exchange"
)

func isolateTelegram(t *testing.T) {
	t.Helper()
	for _, key := range []string{"AITRADE_TELEGRAM_BOT_TOKEN", "AITRADE_TELEGRAM_CHAT_ID", "AITRADE_TELEGRAM_DM_CHAT_ID", userIDEnvAlias} {
		t.Setenv(key, "")
	}
}

func TestResolveDisabledWhenEnabledFalse(t *testing.T) {
	isolateTelegram(t)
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
	isolateTelegram(t)
	on := true
	res := Resolve(config.TelegramConfig{Enabled: &on}, nil)
	if res.Enabled {
		t.Fatal("empty secrets must disable")
	}
}

func TestResolveDisabledWhenNoValidDestinations(t *testing.T) {
	isolateTelegram(t)
	on := true
	res := Resolve(config.TelegramConfig{
		Enabled:  &on,
		BotToken: "tok",
		ChatID:   " , , ",
		DMChatID: "",
	}, nil)
	if res.Enabled {
		t.Fatal("empty/whitespace destinations must disable")
	}
	if !strings.Contains(res.Reason, "no valid") {
		t.Fatalf("reason=%q", res.Reason)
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
	if !res.Enabled || res.BotToken != "env-token" || res.ChatCount() != 1 || res.ChatIDs[0] != "-100999" {
		t.Fatalf("got %+v", res)
	}
}

func TestResolveMultiGroupAndDM(t *testing.T) {
	isolateTelegram(t)
	on := true
	res := Resolve(config.TelegramConfig{
		Enabled:     &on,
		BotToken:    "tok",
		ChatID:      "-100111, -100222, ,-100111",
		DMChatID:    "12345, 67890, -100222",
		BotTokenEnv: "NO_TOKEN_ENV",
		ChatIDEnv:   "NO_CHAT_ENV",
		DMChatIDEnv: "NO_DM_ENV",
	}, func(string) (string, bool) { return "", false })
	if !res.Enabled {
		t.Fatalf("want enabled: %+v", res)
	}
	if len(res.GroupChatIDs) != 2 || res.GroupChatIDs[0] != "-100111" || res.GroupChatIDs[1] != "-100222" {
		t.Fatalf("groups=%v", res.GroupChatIDs)
	}
	if len(res.DMChatIDs) != 3 {
		t.Fatalf("dms=%v", res.DMChatIDs)
	}
	// Merge dedupes -100222 appearing in both lists.
	if res.ChatCount() != 4 {
		t.Fatalf("merged=%v count=%d", res.ChatIDs, res.ChatCount())
	}
}

func TestResolveDMOnlyViaUserIDAlias(t *testing.T) {
	on := true
	res := Resolve(config.TelegramConfig{
		Enabled:     &on,
		BotToken:    "tok",
		DMChatIDEnv: "AITRADE_TELEGRAM_DM_CHAT_ID",
	}, func(k string) (string, bool) {
		if k == userIDEnvAlias {
			return "55501, 55502", true
		}
		return "", false
	})
	if !res.Enabled || res.ChatCount() != 2 {
		t.Fatalf("got %+v", res)
	}
	if len(res.GroupChatIDs) != 0 || len(res.DMChatIDs) != 2 {
		t.Fatalf("groups=%v dms=%v", res.GroupChatIDs, res.DMChatIDs)
	}
}

func TestParseChatIDs(t *testing.T) {
	got := ParseChatIDs(" -1001, ,-1002,-1001 ")
	if len(got) != 2 || got[0] != "-1001" || got[1] != "-1002" {
		t.Fatalf("got=%v", got)
	}
	if ParseChatIDs("") != nil && len(ParseChatIDs("")) != 0 {
		t.Fatal("empty should be empty")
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
	isolateTelegram(t)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if !strings.Contains(r.URL.Path, "/botTESTTOKEN/sendMessage") {
			t.Error("unexpected bot API endpoint")
		}
		body, _ := io.ReadAll(r.Body)
		var req sendMessageReq
		if err := json.Unmarshal(body, &req); err != nil {
			t.Errorf("json: %v", err)
		}
		if req.ChatID != "-1001" || req.ParseMode != "HTML" {
			t.Error("unexpected destination or parse mode")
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

func TestBotFanOutMultiChatOneFailureContinues(t *testing.T) {
	isolateTelegram(t)
	var (
		mu    sync.Mutex
		chats []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req sendMessageReq
		_ = json.Unmarshal(body, &req)
		mu.Lock()
		chats = append(chats, req.ChatID)
		mu.Unlock()
		if req.ChatID == "bad" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"ok":false,"description":"chat not found"}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":{}}`))
	}))
	defer srv.Close()

	on := true
	n := New(config.TelegramConfig{
		Enabled:    &on,
		BotToken:   "TESTTOKEN",
		ChatID:     "-1001,bad",
		DMChatID:   "42",
		TimeoutSec: 2,
	}, slog.Default())
	bot := n.(*Bot)
	bot.apiBase = srv.URL
	bot.retries = 0

	bot.Notify(TradeEvent{
		Action: "close", Strategy: "ma", Symbol: "BTCUSDT", Side: exchange.SideSell,
		Qty: "0.001", Price: "1", PnL: "1", Mode: "PAPER", Time: time.Now(),
	})
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		nHits := len(chats)
		mu.Unlock()
		if nHits >= 3 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	bot.Close()

	mu.Lock()
	defer mu.Unlock()
	if len(chats) != 3 {
		t.Fatalf("want 3 sends, got %v", chats)
	}
	want := map[string]int{"-1001": 0, "bad": 0, "42": 0}
	for _, c := range chats {
		want[c]++
	}
	for id, n := range want {
		if n != 1 {
			t.Fatalf("chat %s hits=%d chats=%v", id, n, chats)
		}
	}
}

func TestNewNopWhenDisabled(t *testing.T) {
	isolateTelegram(t)
	n := New(config.TelegramConfig{}, slog.Default())
	if n.Enabled() {
		t.Fatal("default config must be nop")
	}
	n.Notify(TradeEvent{Action: "open"}) // must not panic
	n.Close()
}
