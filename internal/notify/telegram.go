// Package notify delivers optional async trade alerts (Telegram Bot API).
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"ai-trade/internal/config"
	"ai-trade/internal/exchange"

	"github.com/shopspring/decimal"
)

const (
	defaultQueueSize   = 64
	defaultHTTPTimeout = 5 * time.Second
	defaultMaxRetries  = 1
	defaultAPIBase     = "https://api.telegram.org"
	userIDEnvAlias     = "AITRADE_TELEGRAM_USER_ID"
)

// TradeEvent is one open/close (or reduce/increase) fill summary for Telegram.
type TradeEvent struct {
	Strategy string
	Symbol   exchange.Symbol
	Side     exchange.Side
	Action   string // open | increase | reduce | close
	Qty      string
	Price    string
	Fee      string
	PnL      string // signed realized USDT; "0" on open
	Leverage int
	Mode     string // PAPER | LIVE
	Reason   string
	Hold     time.Duration // 0 if unknown
	Time     time.Time
}

// FromAck builds a TradeEvent from an OrderAck (+ optional extras).
func FromAck(strategy string, ack exchange.OrderAck, mode string, leverage int, reason string, hold time.Duration, at time.Time) TradeEvent {
	if strategy == "" {
		strategy = ack.StrategyID
	}
	action := ack.Message
	if action == "" {
		action = "fill"
	}
	pnl := ack.RealizedPnL
	if pnl == "" {
		pnl = "0"
	}
	fee := ack.Fee
	if fee == "" {
		fee = "0"
	}
	if at.IsZero() {
		at = time.Now()
	}
	mode = strings.ToUpper(strings.TrimSpace(mode))
	if mode == "" {
		mode = "PAPER"
	}
	return TradeEvent{
		Strategy: strategy,
		Symbol:   ack.Symbol,
		Side:     ack.Side,
		Action:   action,
		Qty:      ack.FilledQty,
		Price:    ack.AvgPrice,
		Fee:      fee,
		PnL:      pnl,
		Leverage: leverage,
		Mode:     mode,
		Reason:   reason,
		Hold:     hold,
		Time:     at,
	}
}

// Resolved holds the effective Telegram credentials after env override.
type Resolved struct {
	Enabled      bool
	BotToken     string
	ChatIDs      []string // merged + deduped destinations (groups + DMs)
	GroupChatIDs []string // from chat_id only (before merge)
	DMChatIDs    []string // from dm_chat_id only (before merge)
	Timeout      time.Duration
	Reason       string // why disabled / how enabled (safe for logs; never includes token)
}

// ChatCount returns the number of unique send destinations.
func (r Resolved) ChatCount() int { return len(r.ChatIDs) }

// Resolve merges YAML + env. Never invents tokens.
// Push only when enabled=true AND bot_token non-empty AND ≥1 destination after parsing groups+DMs.
func Resolve(cfg config.TelegramConfig, lookup func(string) (string, bool)) Resolved {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	tokenEnv := strings.TrimSpace(cfg.BotTokenEnv)
	if tokenEnv == "" {
		tokenEnv = "AITRADE_TELEGRAM_BOT_TOKEN"
	}
	chatEnv := strings.TrimSpace(cfg.ChatIDEnv)
	if chatEnv == "" {
		chatEnv = "AITRADE_TELEGRAM_CHAT_ID"
	}
	dmEnv := strings.TrimSpace(cfg.DMChatIDEnv)
	if dmEnv == "" {
		dmEnv = "AITRADE_TELEGRAM_DM_CHAT_ID"
	}

	token := strings.TrimSpace(cfg.BotToken)
	if v, ok := lookup(tokenEnv); ok && strings.TrimSpace(v) != "" {
		token = strings.TrimSpace(v)
	}

	groupRaw := strings.TrimSpace(cfg.ChatID)
	if v, ok := lookup(chatEnv); ok && strings.TrimSpace(v) != "" {
		groupRaw = strings.TrimSpace(v)
	}
	dmRaw := strings.TrimSpace(cfg.DMChatID)
	if v, ok := lookup(dmEnv); ok && strings.TrimSpace(v) != "" {
		dmRaw = strings.TrimSpace(v)
	} else if v, ok := lookup(userIDEnvAlias); ok && strings.TrimSpace(v) != "" {
		// Convenience alias when dm_chat_id_env is unset / empty.
		dmRaw = strings.TrimSpace(v)
	}

	groups := ParseChatIDs(groupRaw)
	dms := ParseChatIDs(dmRaw)
	dests := MergeChatIDs(groups, dms)

	timeout := time.Duration(cfg.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = defaultHTTPTimeout
	}

	base := Resolved{
		GroupChatIDs: groups,
		DMChatIDs:    dms,
		ChatIDs:      dests,
		Timeout:      timeout,
	}

	if !cfg.TelegramEnabled() {
		base.Reason = "telegram.enabled=false"
		return base
	}
	if token == "" && len(dests) == 0 {
		base.Reason = "telegram disabled (bot_token and destinations empty)"
		return base
	}
	if token == "" {
		base.Reason = "telegram disabled (bot_token empty)"
		return base
	}
	if len(dests) == 0 {
		base.Reason = "telegram disabled (no valid chat_id/dm_chat_id)"
		return base
	}
	base.Enabled = true
	base.BotToken = token
	base.Reason = "telegram enabled (credentials from env/YAML; token not logged)"
	return base
}

// ParseChatIDs splits a comma-separated chat id list, trims spaces, drops empties, dedupes (order preserved).
func ParseChatIDs(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for _, p := range parts {
		id := strings.TrimSpace(p)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

// MergeChatIDs concatenates id lists and dedupes (first occurrence wins).
func MergeChatIDs(lists ...[]string) []string {
	var n int
	for _, l := range lists {
		n += len(l)
	}
	out := make([]string, 0, n)
	seen := make(map[string]struct{}, n)
	for _, l := range lists {
		for _, id := range l {
			id = strings.TrimSpace(id)
			if id == "" {
				continue
			}
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			out = append(out, id)
		}
	}
	return out
}

// Notifier is a no-op or async Telegram sender.
type Notifier interface {
	Enabled() bool
	Notify(ev TradeEvent)
	Close()
}

// Nop is a silent no-op notifier (daemon keeps running).
type Nop struct{}

func (Nop) Enabled() bool     { return false }
func (Nop) Notify(TradeEvent) {}
func (Nop) Close()            {}

// Bot posts HTML trade summaries via Bot API sendMessage (non-blocking queue).
type Bot struct {
	token   string
	chatIDs []string
	apiBase string // default https://api.telegram.org (overridable in tests)
	client  *http.Client
	log     *slog.Logger
	queue   chan TradeEvent
	retries int

	wg     sync.WaitGroup
	closed chan struct{}
	once   sync.Once
}

// New builds a Notifier from config. Always returns a usable Notifier (Nop when disabled).
func New(cfg config.TelegramConfig, log *slog.Logger) Notifier {
	if log == nil {
		log = slog.Default()
	}
	res := Resolve(cfg, nil)
	if !res.Enabled {
		log.Info("telegram notify disabled", "reason", res.Reason)
		return Nop{}
	}
	b := &Bot{
		token:   res.BotToken,
		chatIDs: append([]string(nil), res.ChatIDs...),
		apiBase: defaultAPIBase,
		client:  &http.Client{Timeout: res.Timeout},
		log:     log,
		queue:   make(chan TradeEvent, defaultQueueSize),
		retries: defaultMaxRetries,
		closed:  make(chan struct{}),
	}
	b.wg.Add(1)
	go b.loop()
	log.Info("telegram notify enabled",
		"chats", len(res.ChatIDs),
		"groups", len(res.GroupChatIDs),
		"dms", len(res.DMChatIDs),
		"timeout", res.Timeout.String(),
		"queue", defaultQueueSize,
	)
	return b
}

// Enabled reports whether Telegram push is active.
func (b *Bot) Enabled() bool { return b != nil }

// Notify enqueues a trade event; drops with a warn log if the queue is full (never blocks trading).
func (b *Bot) Notify(ev TradeEvent) {
	if b == nil {
		return
	}
	select {
	case <-b.closed:
		return
	case b.queue <- ev:
	default:
		b.log.Warn("telegram queue full; drop trade notify",
			"strategy", ev.Strategy,
			"action", ev.Action,
			"symbol", ev.Symbol,
		)
	}
}

// Close stops the worker (best-effort drain briefly).
func (b *Bot) Close() {
	if b == nil {
		return
	}
	b.once.Do(func() {
		close(b.closed)
		close(b.queue)
	})
	done := make(chan struct{})
	go func() {
		b.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
}

func (b *Bot) loop() {
	defer b.wg.Done()
	for ev := range b.queue {
		b.sendWithRetry(ev)
	}
}

func (b *Bot) sendWithRetry(ev TradeEvent) {
	text := FormatHTML(ev)
	for _, chatID := range b.chatIDs {
		b.sendOneWithRetry(ev, chatID, text)
	}
}

func (b *Bot) sendOneWithRetry(ev TradeEvent, chatID, text string) {
	var lastErr error
	attempts := 1 + b.retries
	if attempts < 1 {
		attempts = 1
	}
	for i := 0; i < attempts; i++ {
		if err := b.send(chatID, text); err != nil {
			lastErr = err
			if i+1 < attempts {
				time.Sleep(time.Duration(200*(i+1)) * time.Millisecond)
				continue
			}
		} else {
			return
		}
	}
	b.log.Warn("telegram send failed",
		"err", lastErr,
		"chat_id", chatID,
		"strategy", ev.Strategy,
		"action", ev.Action,
		"symbol", ev.Symbol,
	)
}

type sendMessageReq struct {
	ChatID                string `json:"chat_id"`
	Text                  string `json:"text"`
	ParseMode             string `json:"parse_mode,omitempty"`
	DisableWebPagePreview bool   `json:"disable_web_page_preview"`
}

func (b *Bot) send(chatID, text string) error {
	body, err := json.Marshal(sendMessageReq{
		ChatID:                chatID,
		Text:                  text,
		ParseMode:             "HTML",
		DisableWebPagePreview: true,
	})
	if err != nil {
		return err
	}
	base := strings.TrimRight(b.apiBase, "/")
	if base == "" {
		base = defaultAPIBase
	}
	url := fmt.Sprintf("%s/bot%s/sendMessage", base, b.token)
	ctx, cancel := context.WithTimeout(context.Background(), b.client.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := b.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// Strip any accidental token echo from Telegram error bodies before logging upstream.
		msg := strings.ReplaceAll(strings.TrimSpace(string(raw)), b.token, "***")
		return fmt.Errorf("telegram HTTP %d: %s", resp.StatusCode, msg)
	}
	var api struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
	}
	if err := json.Unmarshal(raw, &api); err != nil {
		return fmt.Errorf("telegram decode: %w", err)
	}
	if !api.OK {
		desc := api.Description
		if desc == "" {
			desc = strings.TrimSpace(string(raw))
		}
		desc = strings.ReplaceAll(desc, b.token, "***")
		return fmt.Errorf("telegram api: %s", desc)
	}
	return nil
}

// FormatHTML builds a Telegram HTML trade summary (escape user/market fields).
func FormatHTML(ev TradeEvent) string {
	action := strings.ToUpper(strings.TrimSpace(ev.Action))
	if action == "" {
		action = "FILL"
	}
	strat := escapeHTML(ev.Strategy)
	if strat == "" {
		strat = "-"
	}
	sym := escapeHTML(string(ev.Symbol))
	side := escapeHTML(string(ev.Side))
	qty := escapeHTML(ev.Qty)
	price := escapeHTML(ev.Price)
	fee := escapeHTML(ev.Fee)
	mode := escapeHTML(ev.Mode)
	ts := ev.Time.Local().Format("2006-01-02 15:04:05")

	var b strings.Builder
	fmt.Fprintf(&b, "<b>%s</b> %s\n", escapeHTML(action), mode)
	fmt.Fprintf(&b, "strategy=%s\n", strat)
	fmt.Fprintf(&b, "symbol=%s side=%s\n", sym, side)
	fmt.Fprintf(&b, "qty=%s price=%s", qty, price)
	if ev.Leverage > 0 {
		fmt.Fprintf(&b, " lev=%dx", ev.Leverage)
	}
	b.WriteByte('\n')
	notional := notionalHint(ev.Qty, ev.Price)
	if notional != "" {
		fmt.Fprintf(&b, "notional≈%s USDT\n", escapeHTML(notional))
	}

	switch strings.ToLower(ev.Action) {
	case "close", "reduce":
		pnlLabel, pnlVal := pnlHTML(ev.PnL)
		fmt.Fprintf(&b, "%s %s USDT\n", pnlLabel, pnlVal)
		if fee != "" && fee != "0" {
			fmt.Fprintf(&b, "fee=%s\n", fee)
		}
		if reason := strings.TrimSpace(ev.Reason); reason != "" {
			fmt.Fprintf(&b, "reason=%s\n", escapeHTML(compactReason(reason)))
		}
		if ev.Hold > 0 {
			fmt.Fprintf(&b, "hold=%s\n", escapeHTML(formatHold(ev.Hold)))
		}
	default:
		if fee != "" && fee != "0" {
			fmt.Fprintf(&b, "fee=%s\n", fee)
		}
		if reason := strings.TrimSpace(ev.Reason); reason != "" {
			fmt.Fprintf(&b, "reason=%s\n", escapeHTML(compactReason(reason)))
		}
	}
	fmt.Fprintf(&b, "time=%s", escapeHTML(ts))
	return b.String()
}

func pnlHTML(raw string) (label, value string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "PnL", "0"
	}
	d, err := decimal.NewFromString(s)
	if err != nil {
		return "PnL", escapeHTML(s)
	}
	val := d.StringFixed(4)
	if d.IsPositive() {
		return "<b>PROFIT</b>", "+" + escapeHTML(val)
	}
	if d.IsNegative() {
		return "<b>LOSS</b>", escapeHTML(val)
	}
	return "PnL", escapeHTML(val)
}

func notionalHint(qty, price string) string {
	q, err1 := decimal.NewFromString(strings.TrimSpace(qty))
	p, err2 := decimal.NewFromString(strings.TrimSpace(price))
	if err1 != nil || err2 != nil || q.IsZero() || p.IsZero() {
		return ""
	}
	return q.Mul(p).StringFixed(2)
}

func compactReason(r string) string {
	r = strings.TrimSpace(r)
	lower := strings.ToLower(r)
	switch {
	case strings.HasPrefix(lower, "stop_loss"):
		return "SL: " + r
	case strings.HasPrefix(lower, "take_profit"):
		return "TP: " + r
	default:
		if len(r) > 120 {
			return r[:117] + "..."
		}
		return r
	}
}

func formatHold(d time.Duration) string {
	if d < time.Second {
		return d.String()
	}
	sec := int(d.Round(time.Second).Seconds())
	if sec < 60 {
		return fmt.Sprintf("%ds", sec)
	}
	m := sec / 60
	s := sec % 60
	if m < 60 {
		return fmt.Sprintf("%dm%ds", m, s)
	}
	h := m / 60
	m = m % 60
	return fmt.Sprintf("%dh%dm%ds", h, m, s)
}

func escapeHTML(s string) string {
	replacer := strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
		`"`, "&quot;",
	)
	return replacer.Replace(s)
}
