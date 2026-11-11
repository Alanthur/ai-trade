package gate

import (
	"fmt"
	"strings"

	"ai-trade/internal/exchange"
)

// MapSymbol converts a canonical Binance-style symbol (BTCUSDT) to Gate
// futures contract id (BTC_USDT). Extend as more contracts are enabled.
func MapSymbol(canonical exchange.Symbol) (string, error) {
	s := strings.ToUpper(strings.TrimSpace(string(canonical)))
	if s == "" {
		return "", fmt.Errorf("gate: empty symbol")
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
