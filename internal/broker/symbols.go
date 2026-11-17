package broker

import (
	"fmt"
	"strings"

	"ai-trade/internal/exchange"
	"ai-trade/internal/exchange/gate"
)

// Venue asset-class split (2026-11-17):
//   - Binance USDT-M: crypto BTC/ETH only
//   - Gate: US index CFD only (SPY→US500, QQQ→NAS100, DIA→US30)
// Crypto must not route to Gate; US indices must not route to Binance.

var binanceCryptoOnly = map[string]struct{}{
	"BTCUSDT": {},
	"BTC":     {},
	"ETHUSDT": {},
	"ETH":     {},
}

// MapSymbolFor returns the venue-native contract id without needing live credentials.
// Used by multi-venue routing (paper + live) to decide symbol support.
func MapSymbolFor(venue string, canonical exchange.Symbol) (string, error) {
	s := strings.ToUpper(strings.TrimSpace(string(canonical)))
	if s == "" {
		return "", fmt.Errorf("%s: empty symbol", NormalizeName(venue))
	}
	switch NormalizeName(venue) {
	case NameBinance:
		if gate.IsCFDSymbol(exchange.Symbol(s)) || isUSIndexAlias(s) {
			return "", fmt.Errorf("binance: %s is US-index CFD — use Gate (US500/NAS100/US30)", s)
		}
		switch s {
		case "BTC":
			return "BTCUSDT", nil
		case "ETH":
			return "ETHUSDT", nil
		case "BTCUSDT", "ETHUSDT":
			return s, nil
		default:
			return "", fmt.Errorf("binance: %s not enabled (BTC/ETH only)", s)
		}
	case NameGate:
		if _, ok := binanceCryptoOnly[s]; ok || isGateCryptoNative(s) {
			return "", fmt.Errorf("gate: %s is crypto — use Binance USDT-M (Gate routing is US-index CFD only)", s)
		}
		if !gate.IsCFDSymbol(exchange.Symbol(s)) && !isUSIndexAlias(s) {
			return "", fmt.Errorf("gate: %s not a US-index CFD (SPY/QQQ/DIA → US500/NAS100/US30)", s)
		}
		return gate.MapSymbol(canonical)
	default:
		return "", fmt.Errorf("broker: unknown venue %q for MapSymbol", venue)
	}
}

func isUSIndexAlias(s string) bool {
	switch s {
	case "SPYUSDT", "SPY", "QQQUSDT", "QQQ", "DIAUSDT", "DIA",
		"US500", "US500USDT", "NAS100", "NAS100USDT", "US30", "US30USDT":
		return true
	default:
		return false
	}
}

func isGateCryptoNative(s string) bool {
	switch s {
	case "BTC_USDT", "ETH_USDT":
		return true
	default:
		return false
	}
}

// SupportsSymbol reports whether venue can trade the canonical symbol under the
// Binance=crypto / Gate=US-index-CFD split.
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
