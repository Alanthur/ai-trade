package config

import (
	"strings"
)

// Built-in symbol set names for YAML symbol_set / symbol_sets.
const (
	SymbolSetCrypto  = "crypto"
	SymbolSetUSIndex = "us_index"
	// SymbolSetAll is crypto ∪ us_index for indicator strategies that trade both.
	SymbolSetAll = "all"
)

// BuiltinSymbolSets returns the Phase-1 named tradeable sets.
//
// us_index canonical symbols (shared across venues):
//   - SPYUSDT  — S&P 500 proxy (Binance TradFi SPY; Gate CFD → US500)
//   - QQQUSDT  — Nasdaq-100 proxy (Binance TradFi QQQ; Gate CFD → NAS100)
//   - DIAUSDT  — Dow Jones 30 (Gate CFD → US30 only; Binance has no equity DIA TradFi)
//
// Marks: SPY/QQQ from Binance public WS; DIA from Gate public CFD ticker poll.
// Russell 2000 (IWM) stays out of scope.
//
// SymbolSetAll = crypto ∪ us_index — config path for indicator strategies that should
// trade both books' markets without cloning strategy names.
func BuiltinSymbolSets() map[string][]string {
	crypto := []string{"BTCUSDT", "ETHUSDT"}
	usIndex := []string{"SPYUSDT", "QQQUSDT", "DIAUSDT"}
	all := append(append([]string(nil), crypto...), usIndex...)
	return map[string][]string{
		SymbolSetCrypto:  crypto,
		SymbolSetUSIndex: usIndex,
		SymbolSetAll:     all,
	}
}

// USOrientedStrategy reports strategies that default to the us_index symbol set.
func USOrientedStrategy(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "overnight_fade", "short_term_reversal", "macro_event_scalp":
		return true
	default:
		return false
	}
}

// EnsureSymbolSets fills missing built-in sets without overwriting YAML overrides.
func EnsureSymbolSets(cfg *Root) {
	if cfg == nil {
		return
	}
	if cfg.SymbolSets == nil {
		cfg.SymbolSets = map[string][]string{}
	}
	for k, v := range BuiltinSymbolSets() {
		if len(cfg.SymbolSets[k]) == 0 {
			cfg.SymbolSets[k] = append([]string(nil), v...)
		} else {
			cfg.SymbolSets[k] = normalizeSymbolList(cfg.SymbolSets[k])
		}
	}
}

// ApplyStrategySymbolDefaults assigns symbol_set when neither symbols nor symbol_set is set.
func ApplyStrategySymbolDefaults(sc *StrategyConfig) {
	if sc == nil {
		return
	}
	if len(sc.Symbols) > 0 {
		sc.Symbols = normalizeSymbolList(sc.Symbols)
		return
	}
	if strings.TrimSpace(sc.SymbolSet) != "" {
		sc.SymbolSet = strings.ToLower(strings.TrimSpace(sc.SymbolSet))
		return
	}
	if USOrientedStrategy(sc.Name) {
		sc.SymbolSet = SymbolSetUSIndex
		return
	}
	sc.SymbolSet = SymbolSetCrypto
}

// ResolveStrategySymbols returns the tradeable symbols for one strategy book.
// Precedence: explicit symbols > symbol_set lookup > US/crypto name default.
func ResolveStrategySymbols(root Root, sc StrategyConfig) []string {
	if len(sc.Symbols) > 0 {
		return normalizeSymbolList(sc.Symbols)
	}
	setName := strings.ToLower(strings.TrimSpace(sc.SymbolSet))
	if setName == "" {
		if USOrientedStrategy(sc.Name) {
			setName = SymbolSetUSIndex
		} else {
			setName = SymbolSetCrypto
		}
	}
	if root.SymbolSets != nil {
		if got := root.SymbolSets[setName]; len(got) > 0 {
			return normalizeSymbolList(got)
		}
	}
	if builtin := BuiltinSymbolSets()[setName]; len(builtin) > 0 {
		return append([]string(nil), builtin...)
	}
	return append([]string(nil), BuiltinSymbolSets()[SymbolSetCrypto]...)
}

// ExpandMarketSymbols unions top-level symbols with every enabled strategy's tradeables.
// Order prefers crypto then us_index so regime primary stays BTCUSDT when present.
func ExpandMarketSymbols(root Root) []string {
	EnsureSymbolSets(&root)
	ordered := make([]string, 0, 8)
	seen := map[string]struct{}{}
	add := func(list []string) {
		for _, s := range normalizeSymbolList(list) {
			if _, ok := seen[s]; ok {
				continue
			}
			seen[s] = struct{}{}
			ordered = append(ordered, s)
		}
	}
	// Prefer built-in order first so BTC remains regime primary.
	add(root.SymbolSets[SymbolSetCrypto])
	add(root.SymbolSets[SymbolSetUSIndex])
	add(root.Symbols)
	for _, sc := range EnabledStrategies(root) {
		add(ResolveStrategySymbols(root, sc))
	}
	if len(ordered) == 0 {
		return append([]string(nil), BuiltinSymbolSets()[SymbolSetCrypto]...)
	}
	return ordered
}

func normalizeSymbolList(raw []string) []string {
	out := make([]string, 0, len(raw))
	seen := map[string]struct{}{}
	for _, s := range raw {
		s = strings.ToUpper(strings.TrimSpace(s))
		if s == "" {
			continue
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}
