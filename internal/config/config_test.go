package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEnabledStrategiesMulti(t *testing.T) {
	cfg := Default()
	got := EnabledStrategies(cfg)
	if len(got) < 3 {
		t.Fatalf("want multi pack, got %d", len(got))
	}
}

func TestEnabledStrategiesSingleFallback(t *testing.T) {
	cfg := Default()
	cfg.Strategies = nil
	got := EnabledStrategies(cfg)
	if len(got) != 1 || got[0].Name != "ma_crossover" {
		t.Fatalf("got %+v", got)
	}
	cfg.Strategies = []StrategyConfig{}
	got = EnabledStrategies(cfg)
	if len(got) != 1 {
		t.Fatalf("empty strategies should fall back to single, got %d", len(got))
	}
}

func TestLoadStrategiesFromYAML(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cfg.yaml")
	body := `
strategies:
  - name: tick_momentum
    qty: "0.002"
    leverage: 3
    tick_window: 10
    momentum_bps: 5
`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	got := EnabledStrategies(cfg)
	if len(got) != 1 || got[0].Name != "tick_momentum" {
		t.Fatalf("got %+v", got)
	}
	if got[0].Qty != "0.002" || got[0].TickWindow != 10 {
		t.Fatalf("knobs %+v", got[0])
	}
}

func TestLoadUSSessionTightenKnobs(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cfg.yaml")
	body := `
strategies:
  - name: us_session_track
    qty: "0.001"
    leverage: 100
    max_notional_usdt: 1500
    max_daily_loss_usdt: 30
    one_symbol_open: true
us_equity:
  return_bps: 14
`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	got := EnabledStrategies(cfg)
	if len(got) != 1 || got[0].Name != "us_session_track" {
		t.Fatalf("got %+v", got)
	}
	s := got[0]
	if !s.OneSymbolOpenEnabled() {
		t.Fatal("want one_symbol_open enabled")
	}
	if s.MaxNotionalFloor(cfg.Paper) != 1500 {
		t.Fatalf("max_notional=%v", s.MaxNotionalFloor(cfg.Paper))
	}
	if s.MaxDailyLossFloor(cfg.Paper) != 30 {
		t.Fatalf("max_daily_loss=%v", s.MaxDailyLossFloor(cfg.Paper))
	}
	if cfg.USEquity.ReturnBPS != 14 {
		t.Fatalf("return_bps=%v", cfg.USEquity.ReturnBPS)
	}
}

func TestLoadEmaTickCapKnobs(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cfg.yaml")
	body := `
strategies:
  - name: ema_cross
    qty: "0.001"
    leverage: 100
    max_notional_usdt: 2000
    max_daily_loss_usdt: 35
  - name: tick_momentum
    qty: "0.001"
    leverage: 100
    max_notional_usdt: 2000
    max_daily_loss_usdt: 30
    one_symbol_open: true
  - name: us_session_track
    qty: "0.001"
    leverage: 100
    min_open_move_usdt: 3
    max_notional_usdt: 1500
    max_daily_loss_usdt: 30
    one_symbol_open: true
`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]StrategyConfig{}
	for _, s := range EnabledStrategies(cfg) {
		byName[s.Name] = s
	}
	ema, ok := byName["ema_cross"]
	if !ok {
		t.Fatal("missing ema_cross")
	}
	if ema.MaxNotionalFloor(cfg.Paper) != 2000 || ema.MaxDailyLossFloor(cfg.Paper) != 35 {
		t.Fatalf("ema notional=%v day_loss=%v", ema.MaxNotionalFloor(cfg.Paper), ema.MaxDailyLossFloor(cfg.Paper))
	}
	tick, ok := byName["tick_momentum"]
	if !ok {
		t.Fatal("missing tick_momentum")
	}
	if tick.MaxNotionalFloor(cfg.Paper) != 2000 || tick.MaxDailyLossFloor(cfg.Paper) != 30 {
		t.Fatalf("tick notional=%v day_loss=%v", tick.MaxNotionalFloor(cfg.Paper), tick.MaxDailyLossFloor(cfg.Paper))
	}
	if !tick.OneSymbolOpenEnabled() {
		t.Fatal("want tick one_symbol_open")
	}
	us, ok := byName["us_session_track"]
	if !ok {
		t.Fatal("missing us_session_track")
	}
	if us.OpenMoveFloor(cfg.Paper) != 3 {
		t.Fatalf("us min_open_move=%v want 3", us.OpenMoveFloor(cfg.Paper))
	}
	if us.MaxNotionalFloor(cfg.Paper) != 1500 {
		t.Fatalf("us notional=%v", us.MaxNotionalFloor(cfg.Paper))
	}
}

func TestPaperPnLGateDefaults(t *testing.T) {
	cfg := Default()
	if cfg.Paper.CloseAbsPnLFloor() != 10 || cfg.Paper.OpenMoveFloor() != 8 ||
		cfg.Paper.OpenTargetPnL() != 0 || cfg.Paper.EdgeBPS() != 18 {
		t.Fatalf("defaults close=%v move=%v target=%v edge=%v",
			cfg.Paper.CloseAbsPnLFloor(), cfg.Paper.OpenMoveFloor(),
			cfg.Paper.OpenTargetPnL(), cfg.Paper.EdgeBPS())
	}
	if cfg.Paper.MinHoldDuration().Seconds() != 120 {
		t.Fatalf("min_hold=%v want 120s", cfg.Paper.MinHoldDuration())
	}
	if cfg.Paper.StopLossBPSFloor() != 40 || cfg.Paper.TakeProfitBPSFloor() != 80 {
		t.Fatalf("stop_bps=%v tp_bps=%v", cfg.Paper.StopLossBPSFloor(), cfg.Paper.TakeProfitBPSFloor())
	}
	if cfg.Paper.MaxNotionalFloor() != 6000 || cfg.Paper.MaxDailyLossFloor() != 80 {
		t.Fatalf("max_notional=%v max_daily_loss=%v", cfg.Paper.MaxNotionalFloor(), cfg.Paper.MaxDailyLossFloor())
	}
	if cfg.Paper.StopLossFloor() != 0 || cfg.Paper.TakeProfitFloor() != 0 {
		t.Fatalf("abs stop/tp should default off, got stop=%v tp=%v",
			cfg.Paper.StopLossFloor(), cfg.Paper.TakeProfitFloor())
	}
	if cfg.Paper.FundingPauseAbs() != 0.0005 {
		t.Fatalf("funding pause=%v", cfg.Paper.FundingPauseAbs())
	}
}

func TestEnabledStrategiesSkipsDisabled(t *testing.T) {
	cfg := Default()
	foundRSI := false
	for _, s := range EnabledStrategies(cfg) {
		if s.Name == "rsi_reversion" {
			foundRSI = true
		}
	}
	if !foundRSI {
		t.Fatal("rsi_reversion should be enabled by default (ranging-gated)")
	}
	if !cfg.Regime.RegimeEnabled() {
		t.Fatal("regime gating should be enabled by default")
	}
	if cfg.Regime.RefreshSec != 60 {
		t.Fatalf("regime refresh_sec=%d want 60", cfg.Regime.RefreshSec)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "cfg.yaml")
	body := `
strategies:
  - name: ema_cross
    enabled: true
  - name: rsi_reversion
    enabled: false
  - name: tick_momentum
`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	got := EnabledStrategies(loaded)
	if len(got) != 2 {
		t.Fatalf("want 2 enabled, got %d %+v", len(got), got)
	}
}

func TestDefaultStrategyLeverageIs100(t *testing.T) {
	cfg := Default()
	if cfg.Paper.MaxLeverage != 100 {
		t.Fatalf("max_leverage=%d", cfg.Paper.MaxLeverage)
	}
	if cfg.Strategy.Leverage != 100 {
		t.Fatalf("single strategy leverage=%d want 100", cfg.Strategy.Leverage)
	}
	for _, s := range EnabledStrategies(cfg) {
		if s.Leverage != 100 {
			t.Fatalf("%s leverage=%d want 100 (do not silently use 5x)", s.Name, s.Leverage)
		}
	}
}

func TestPaperAutoResetDefaults(t *testing.T) {
	cfg := Default()
	if !cfg.Paper.AutoResetEnabled() {
		t.Fatal("auto_reset default true")
	}
	if cfg.Paper.AutoResetCooldown() != 300*time.Second {
		t.Fatalf("cooldown=%v", cfg.Paper.AutoResetCooldown())
	}
	if cfg.Paper.AutoResetRejectThreshold() != 5 {
		t.Fatalf("rejects=%d", cfg.Paper.AutoResetRejectThreshold())
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "cfg.yaml")
	body := `
paper:
  auto_reset_on_block: false
  auto_reset_cooldown_sec: 60
  auto_reset_consecutive_rejects: 3
`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Paper.AutoResetEnabled() {
		t.Fatal("want auto_reset false")
	}
	if loaded.Paper.AutoResetCooldown() != 60*time.Second || loaded.Paper.AutoResetRejectThreshold() != 3 {
		t.Fatalf("cooldown=%v rejects=%d", loaded.Paper.AutoResetCooldown(), loaded.Paper.AutoResetRejectThreshold())
	}
}

func TestPaperPnLGatesFromYAML(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cfg.yaml")
	body := `
paper:
  min_close_abs_pnl_usdt: 0
  min_hold_sec: 120
  min_open_move_usdt: 15
  min_open_target_pnl_usdt: 25
  min_edge_bps: 8
  stop_loss_bps: 40
  take_profit_bps: 80
  stop_loss_abs_pnl_usdt: 0
strategies:
  - name: mean_reversion
    qty: "0.001"
    min_open_move_usdt: 5
`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Paper.CloseAbsPnLFloor() != 0 {
		t.Fatalf("want close gate 0 (disabled), got %v", cfg.Paper.CloseAbsPnLFloor())
	}
	if cfg.Paper.MinHoldDuration() != 120*time.Second {
		t.Fatalf("min_hold=%v", cfg.Paper.MinHoldDuration())
	}
	if cfg.Paper.StopLossBPSFloor() != 40 || cfg.Paper.TakeProfitBPSFloor() != 80 {
		t.Fatalf("bps stop=%v tp=%v", cfg.Paper.StopLossBPSFloor(), cfg.Paper.TakeProfitBPSFloor())
	}
	if cfg.Paper.OpenMoveFloor() != 15 {
		t.Fatalf("open move=%v", cfg.Paper.OpenMoveFloor())
	}
	if cfg.Paper.OpenTargetPnL() != 25 {
		t.Fatalf("open target=%v", cfg.Paper.OpenTargetPnL())
	}
	if cfg.Paper.EdgeBPS() != 8 {
		t.Fatalf("edge=%v", cfg.Paper.EdgeBPS())
	}
	got := EnabledStrategies(cfg)
	if len(got) != 1 || got[0].OpenMoveFloor(cfg.Paper) != 5 {
		t.Fatalf("strategy override: %+v", got)
	}
}

func TestLoadExchangeDefaultsPaper(t *testing.T) {
	cfg := Default()
	if cfg.Exchange.Name != "binance" {
		t.Fatalf("name=%s", cfg.Exchange.Name)
	}
	venues := cfg.Exchange.EnabledVenues()
	if len(venues) < 1 || venues[0] != "binance" {
		t.Fatalf("venues=%v", venues)
	}
	if cfg.Exchange.Mode != "auto" {
		t.Fatalf("mode=%s", cfg.Exchange.Mode)
	}
	if cfg.Exchange.LiveTradingEnabled {
		t.Fatal("live_trading_enabled should default false")
	}
	if cfg.Exchange.Binance.APIKey != "" || cfg.Exchange.Binance.APISecret != "" {
		t.Fatal("keys must be empty by default")
	}
	if cfg.Exchange.Binance.APIKeyEnv != "BINANCE_API_KEY" {
		t.Fatalf("key env=%s", cfg.Exchange.Binance.APIKeyEnv)
	}
	if cfg.Exchange.Gate.APIKeyEnv != "GATE_API_KEY" {
		t.Fatalf("gate key env=%s", cfg.Exchange.Gate.APIKeyEnv)
	}
	if cfg.Exchange.Gate.Settle != "usdt" {
		t.Fatalf("gate settle=%s", cfg.Exchange.Gate.Settle)
	}
	// Also load repo default.yaml when present (cwd may be module root or package dir).
	for _, p := range []string{"configs/default.yaml", "../../configs/default.yaml"} {
		if _, err := os.Stat(p); err != nil {
			continue
		}
		loaded, err := Load(p)
		if err != nil {
			t.Fatal(err)
		}
		if loaded.Exchange.Name != "binance" {
			t.Fatalf("default.yaml name=%s", loaded.Exchange.Name)
		}
		got := loaded.Exchange.EnabledVenues()
		if len(got) < 1 || got[0] != "binance" {
			t.Fatalf("default.yaml venues=%v", got)
		}
		if loaded.Exchange.LiveTradingEnabled || loaded.Exchange.Binance.APIKey != "" || loaded.Exchange.Gate.APIKey != "" {
			t.Fatalf("default.yaml must stay paper-safe: %+v", loaded.Exchange)
		}
		if loaded.Execution.InvertSignal {
			t.Fatal("execution.invert_signal must default false")
		}
		break
	}
}

func TestEnabledVenuesLegacyName(t *testing.T) {
	ex := ExchangeConfig{Name: "gate"}
	got := ex.EnabledVenues()
	if len(got) != 1 || got[0] != "gate" {
		t.Fatalf("got %v", got)
	}
}

func TestEnabledVenuesPerVenueFlag(t *testing.T) {
	off := false
	ex := ExchangeConfig{
		Venues: []string{"binance", "gate"},
		Gate:   GateKeysConfig{Enabled: &off},
	}
	got := ex.EnabledVenues()
	if len(got) != 1 || got[0] != "binance" {
		t.Fatalf("got %v", got)
	}
}

func TestStrategyVenueAllowlist(t *testing.T) {
	s := StrategyConfig{Venues: []string{"binance", "gate"}}
	got := s.VenueAllowlist()
	if len(got) != 2 {
		t.Fatalf("got %v", got)
	}
	s = StrategyConfig{Exchange: "binance"}
	got = s.VenueAllowlist()
	if len(got) != 1 || got[0] != "binance" {
		t.Fatalf("alias got %v", got)
	}
}

func TestMirrorExitThresholds(t *testing.T) {
	sl, tp := MirrorExitThresholds(40, 80)
	if sl != 80 || tp != 40 {
		t.Fatalf("mirror got sl=%v tp=%v", sl, tp)
	}
	sl, tp = MirrorExitThresholds(0, 0)
	if sl != 0 || tp != 0 {
		t.Fatalf("zero mirror got sl=%v tp=%v", sl, tp)
	}
}

func TestStrategyExitBPSFloorAndMirror(t *testing.T) {
	paper := PaperConfig{
		StopLossBPS:   float64Ptr(40),
		TakeProfitBPS: float64Ptr(80),
	}
	mean := StrategyConfig{TakeProfitBPS: float64Ptr(60)}
	if mean.StopLossBPSFloor(paper) != 40 || mean.TakeProfitBPSFloor(paper) != 60 {
		t.Fatalf("mean floors sl=%v tp=%v", mean.StopLossBPSFloor(paper), mean.TakeProfitBPSFloor(paper))
	}
	sl, tp := MirrorExitThresholds(mean.StopLossBPSFloor(paper), mean.TakeProfitBPSFloor(paper))
	if sl != 60 || tp != 40 {
		t.Fatalf("mean invert mirror got sl=%v tp=%v want 60/40", sl, tp)
	}
	macd := StrategyConfig{}
	if macd.StopLossBPSFloor(paper) != 40 || macd.TakeProfitBPSFloor(paper) != 80 {
		t.Fatalf("macd inherit sl=%v tp=%v", macd.StopLossBPSFloor(paper), macd.TakeProfitBPSFloor(paper))
	}
}

func TestInvertSignalsConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cfg.yaml")
	body := `
execution:
  invert_signal: false
strategies:
  - name: tick_momentum
    invert_signals: true
  - name: rsi_reversion
    invert_signals: false
  - name: us_session_track
  - name: range_breakout
    enabled: true
`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]StrategyConfig{}
	for _, s := range EnabledStrategies(cfg) {
		byName[s.Name] = s
	}
	tick := byName["tick_momentum"]
	if !tick.InvertSignalsEnabled(cfg.Execution) {
		t.Fatal("tick should invert")
	}
	rsi := byName["rsi_reversion"]
	if rsi.InvertSignalsEnabled(cfg.Execution) {
		t.Fatal("rsi should stay normal")
	}
	us := byName["us_session_track"]
	if us.InvertSignalsEnabled(cfg.Execution) {
		t.Fatal("us should stay normal (nil invert)")
	}
	if _, ok := byName["range_breakout"]; !ok {
		t.Fatal("range_breakout should be enabled")
	}
	// Global override flips everyone.
	cfg.Execution.InvertSignal = true
	if !us.InvertSignalsEnabled(cfg.Execution) {
		t.Fatal("global invert_signal should force us")
	}
}

func TestDefaultYAMLInvertLosersPack(t *testing.T) {
	var loaded Root
	var err error
	found := false
	for _, p := range []string{"configs/default.yaml", "../../configs/default.yaml"} {
		if _, err = os.Stat(p); err != nil {
			continue
		}
		loaded, err = Load(p)
		if err != nil {
			t.Fatal(err)
		}
		found = true
		break
	}
	if !found {
		t.Skip("default.yaml not found from test cwd")
	}
	if loaded.Exchange.LiveTradingEnabled {
		t.Fatal("must stay PAPER")
	}
	wantInvert := map[string]bool{
		"tick_momentum":  true,
		"macd_cross":      true,
		"mean_reversion":  true,
		"rsi_reversion":   false,
		"us_session_track": false,
	}
	byName := map[string]StrategyConfig{}
	for _, s := range EnabledStrategies(loaded) {
		byName[s.Name] = s
	}
	for name, want := range wantInvert {
		s, ok := byName[name]
		if !ok {
			t.Fatalf("missing strategy %s", name)
		}
		got := s.InvertSignalsEnabled(loaded.Execution)
		if got != want {
			t.Fatalf("%s invert=%v want %v", name, got, want)
		}
	}
	for _, name := range []string{"range_breakout", "bollinger_bounce", "supertrend", "short_term_reversal", "overnight_fade"} {
		if _, ok := byName[name]; !ok {
			t.Fatalf("%s should be enabled", name)
		}
	}
	str := byName["short_term_reversal"]
	if str.InvertSignalsEnabled(loaded.Execution) {
		t.Fatal("short_term_reversal should stay normal (no invert)")
	}
	if str.OpenWindowMin != 15 || str.FadeUntilMin != 30 || str.ImpulseBPS != 18 {
		t.Fatalf("short_term_reversal defaults unexpected: %+v", str)
	}
	of := byName["overnight_fade"]
	if of.InvertSignalsEnabled(loaded.Execution) {
		t.Fatal("overnight_fade should stay normal (no invert)")
	}
	if of.LargeMoveBPS != 200 || of.LeadMoveBPS != 200 || of.EntryEndMin != 90 {
		t.Fatalf("overnight_fade defaults unexpected: %+v", of)
	}
	if of.LeadCalmBPS != 50 || of.LeadCalmTriggerBPS != 100 || of.LeadLookbackDays != 3 {
		t.Fatalf("overnight_fade ndx adaptive unexpected: %+v", of)
	}
	if of.SundayExitHourET != 20 || of.MaxOpensPerDay != 1 {
		t.Fatalf("overnight_fade sunday/max_opens unexpected: %+v", of)
	}
	if of.CloseWindowMin != 15 || (of.CloseEntry != nil && !*of.CloseEntry) {
		t.Fatalf("overnight_fade close_entry unexpected: %+v", of)
	}
	if of.Enabled != nil && !*of.Enabled {
		t.Fatal("overnight_fade should default enabled")
	}
}

func TestLoadExchangeLiveLatchFromYAML(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cfg.yaml")
	body := `
exchange:
  mode: auto
  live_trading_enabled: true
  binance:
    api_key_env: BINANCE_API_KEY
`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Exchange.LiveTradingEnabled {
		t.Fatal("expected live_trading_enabled true")
	}
	if cfg.Exchange.Mode != "auto" {
		t.Fatalf("mode=%s", cfg.Exchange.Mode)
	}
}

func TestDefaultTelegramDisabled(t *testing.T) {
	cfg := Default()
	if cfg.Telegram.TelegramEnabled() {
		t.Fatal("telegram should default off")
	}
	if cfg.Telegram.BotTokenEnv != "AITRADE_TELEGRAM_BOT_TOKEN" {
		t.Fatalf("token env=%s", cfg.Telegram.BotTokenEnv)
	}
	if cfg.Telegram.ChatIDEnv != "AITRADE_TELEGRAM_CHAT_ID" {
		t.Fatalf("chat env=%s", cfg.Telegram.ChatIDEnv)
	}
	if cfg.Telegram.DMChatIDEnv != "AITRADE_TELEGRAM_DM_CHAT_ID" {
		t.Fatalf("dm env=%s", cfg.Telegram.DMChatIDEnv)
	}
}

func TestLoadTelegramFromYAML(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cfg.yaml")
	body := `
telegram:
  enabled: true
  bot_token: ""
  chat_id: "-100123,-100456"
  dm_chat_id: "12345"
  timeout_sec: 8
`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Telegram.TelegramEnabled() {
		t.Fatal("want telegram.enabled true")
	}
	if cfg.Telegram.ChatID != "-100123,-100456" {
		t.Fatalf("chat_id=%s", cfg.Telegram.ChatID)
	}
	if cfg.Telegram.DMChatID != "12345" {
		t.Fatalf("dm_chat_id=%s", cfg.Telegram.DMChatID)
	}
	if cfg.Telegram.TimeoutSec != 8 {
		t.Fatalf("timeout=%d", cfg.Telegram.TimeoutSec)
	}
	if cfg.Telegram.BotToken != "" {
		t.Fatal("token must stay empty placeholder")
	}
}

func TestUSIndexSymbolSets(t *testing.T) {
	cfg := Default()
	if got := cfg.SymbolSets[SymbolSetUSIndex]; len(got) != 3 || got[0] != "SPYUSDT" || got[1] != "QQQUSDT" || got[2] != "DIAUSDT" {
		t.Fatalf("us_index set=%v", got)
	}
	if got := cfg.SymbolSets[SymbolSetAll]; len(got) != 5 || got[4] != "DIAUSDT" {
		t.Fatalf("all set=%v", got)
	}
	wantMarket := []string{"BTCUSDT", "ETHUSDT", "SPYUSDT", "QQQUSDT", "DIAUSDT"}
	if len(cfg.Symbols) < len(wantMarket) {
		t.Fatalf("market symbols=%v", cfg.Symbols)
	}
	for i, s := range wantMarket {
		if cfg.Symbols[i] != s {
			t.Fatalf("symbols[%d]=%s want %s (full=%v)", i, cfg.Symbols[i], s, cfg.Symbols)
		}
	}
	for _, s := range cfg.Symbols {
		if s == "IWMUSDT" {
			t.Fatal("IWMUSDT must not be in market symbols")
		}
	}
	for _, name := range []string{"overnight_fade", "short_term_reversal", "macro_event_scalp"} {
		var sc StrategyConfig
		for _, s := range EnabledStrategies(cfg) {
			if s.Name == name {
				sc = s
				break
			}
		}
		if sc.Name == "" {
			t.Fatalf("missing strategy %s", name)
		}
		got := ResolveStrategySymbols(cfg, sc)
		if len(got) != 3 || got[0] != "SPYUSDT" || got[1] != "QQQUSDT" || got[2] != "DIAUSDT" {
			t.Fatalf("%s symbols=%v", name, got)
		}
		if sc.Qty != "0.01" {
			t.Fatalf("%s qty=%s want 0.01", name, sc.Qty)
		}
	}
	ma := ResolveStrategySymbols(cfg, StrategyConfig{Name: "ma_crossover", SymbolSet: SymbolSetAll})
	if len(ma) != 5 || ma[0] != "BTCUSDT" || ma[4] != "DIAUSDT" {
		t.Fatalf("all indicators=%v", ma)
	}
	cryptoOnly := ResolveStrategySymbols(cfg, StrategyConfig{Name: "poly_news", SymbolSet: SymbolSetCrypto})
	if len(cryptoOnly) != 2 || cryptoOnly[0] != "BTCUSDT" {
		t.Fatalf("crypto-only=%v", cryptoOnly)
	}
}

func TestLoadSymbolSetFromYAML(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cfg.yaml")
	body := `
symbol_sets:
  us_index: [SPYUSDT, QQQUSDT]
strategies:
  - name: overnight_fade
    symbol_set: us_index
    qty: "0.01"
  - name: ma_crossover
    symbols: [BTCUSDT]
    qty: "0.001"
`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	strats := EnabledStrategies(cfg)
	if len(strats) != 2 {
		t.Fatalf("strats=%d", len(strats))
	}
	fade := ResolveStrategySymbols(cfg, strats[0])
	if len(fade) != 2 || fade[0] != "SPYUSDT" {
		t.Fatalf("fade=%v", fade)
	}
	ma := ResolveStrategySymbols(cfg, strats[1])
	if len(ma) != 1 || ma[0] != "BTCUSDT" {
		t.Fatalf("ma=%v", ma)
	}
	// Market union must include both crypto seed and strategy symbols.
	joined := strings.Join(cfg.Symbols, ",")
	for _, need := range []string{"BTCUSDT", "SPYUSDT", "QQQUSDT"} {
		if !strings.Contains(joined, need) {
			t.Fatalf("market symbols missing %s: %v", need, cfg.Symbols)
		}
	}
}
