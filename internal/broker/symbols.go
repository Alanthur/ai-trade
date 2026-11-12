package broker

import (
	"fmt"
	"strings"

	"ai-trade/internal/exchange"
	"ai-trade/internal/exchange/gate"
)

// binanceUnsupported are symbols Gate CFD can trade but Binance USDT-M TradFi cannot.
// Dow / DIA has no equity TradFi perpetual on Binance (DIAUSDT is the Dia crypto token).
var binanceUnsupported = map[string]struct{}{
	"DIAUSDT": {},
	"DIA":     {},
	"US30":    {},
	"US30USDT": {},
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
		if _, no := binanceUnsupported[s]; no {
			return "", fmt.Errorf("binance: %s has no USDT-M TradFi listing (use Gate CFD)", s)
		}
		return s, nil
	case NameGate:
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
