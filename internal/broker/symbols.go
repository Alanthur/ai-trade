package broker

import (
	"fmt"
	"strings"

	"ai-trade/internal/exchange"
	"ai-trade/internal/exchange/gate"
)

// binanceOnlySymbols are contracts that exist on Binance USDT-M TradFi but not Gate.
var binanceOnlySymbols = map[string]struct{}{
	"SPYUSDT": {},
	"QQQUSDT": {},
}

// MapSymbolFor returns the venue-native contract id without needing live credentials.
// Used by multi-venue routing (paper + live) to decide symbol support.
func MapSymbolFor(venue string, canonical exchange.Symbol) (string, error) {
	switch NormalizeName(venue) {
	case NameBinance:
		s := strings.ToUpper(strings.TrimSpace(string(canonical)))
		if s == "" {
			return "", fmt.Errorf("binance: empty symbol")
		}
		return s, nil
	case NameGate:
		s := strings.ToUpper(strings.TrimSpace(string(canonical)))
		if _, only := binanceOnlySymbols[s]; only {
			return "", fmt.Errorf("gate: %s is Binance TradFi-only (not listed on Gate)", s)
		}
		return gate.MapSymbol(canonical)
	default:
		return "", fmt.Errorf("broker: unknown venue %q for MapSymbol", venue)
	}
}

// SupportsSymbol reports whether venue can trade the canonical symbol.
func SupportsSymbol(venue string, canonical exchange.Symbol) bool {
	_, err := MapSymbolFor(venue, canonical)
	return err == nil
}

// ResolveTargets intersects configured venues ∩ strategy allowlist ∩ symbol support.
// strategyAllow empty = no strategy filter (all configured venues that support the symbol).
func ResolveTargets(configured, strategyAllow []string, symbol exchange.Symbol) []string {
	base := normalizeVenueList(configured)
	if len(strategyAllow) > 0 {
		allow := map[string]struct{}{}
		for _, a := range normalizeVenueList(strategyAllow) {
			allow[a] = struct{}{}
		}
		filtered := make([]string, 0, len(base))
		for _, v := range base {
			if _, ok := allow[v]; ok {
				filtered = append(filtered, v)
			}
		}
		base = filtered
	}
	out := make([]string, 0, len(base))
	for _, v := range base {
		if SupportsSymbol(v, symbol) {
			out = append(out, v)
		}
	}
	return out
}

func normalizeVenueList(in []string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(in))
	for _, raw := range in {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		n := NormalizeName(raw)
		if !KnownName(n) {
			continue
		}
		if _, ok := seen[n]; ok {
			continue
		}
		seen[n] = struct{}{}
		out = append(out, n)
	}
	return out
}
