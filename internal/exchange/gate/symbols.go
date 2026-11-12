package gate

import (
	"fmt"
	"strings"

	"ai-trade/internal/exchange"
)

// binanceTradFiOnly are Binance USDT-M TradFi perps not listed on Gate.
var binanceTradFiOnly = map[string]struct{}{
	"SPYUSDT": {},
	"QQQUSDT": {},
}

// MapSymbol converts a canonical Binance-style symbol (BTCUSDT) to Gate
// futures contract id (BTC_USDT). Extend as more contracts are enabled.
// Rejects Binance TradFi-only symbols (SPYUSDT/QQQUSDT) so multi-venue
// routing excludes Gate for those contracts.
func MapSymbol(canonical exchange.Symbol) (string, error) {
	s := strings.ToUpper(strings.TrimSpace(string(canonical)))
	if s == "" {
		return "", fmt.Errorf("gate: empty symbol")
	}
	if _, only := binanceTradFiOnly[s]; only {
		return "", fmt.Errorf("gate: %s is Binance TradFi-only (not listed on Gate)", s)
	}
	// Already Gate-style?
	if strings.Contains(s, "_") {
		return s, nil
	}
	switch {
	case strings.HasSuffix(s, "USDT"):
		base := strings.TrimSuffix(s, "USDT")
		if base == "" {
			return "", fmt.Errorf("gate: invalid symbol %q", canonical)
		}
		return base + "_USDT", nil
	case strings.HasSuffix(s, "USD"):
		base := strings.TrimSuffix(s, "USD")
		if base == "" {
			return "", fmt.Errorf("gate: invalid symbol %q", canonical)
		}
		return base + "_USD", nil
	default:
		return "", fmt.Errorf("gate: unsupported symbol mapping for %q (want *USDT)", canonical)
	}
}

// CanonicalSymbol converts a Gate native contract id (BTC_USDT) back to
// Binance-style canonical (BTCUSDT). Unknown shapes are uppercased as-is.
func CanonicalSymbol(native string) string {
	s := strings.ToUpper(strings.TrimSpace(native))
	if s == "" {
		return s
	}
	if i := strings.LastIndex(s, "_"); i > 0 && i < len(s)-1 {
		return s[:i] + s[i+1:]
	}
	return s
}
