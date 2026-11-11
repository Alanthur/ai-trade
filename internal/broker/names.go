package broker

import "strings"

// Supported exchange.name values (live adapters).
const (
	NameBinance = "binance"
	NameGate    = "gate"
)

// NormalizeName lowercases and defaults empty → binance.
func NormalizeName(name string) string {
	n := strings.ToLower(strings.TrimSpace(name))
	if n == "" {
		return NameBinance
	}
	return n
}

// KnownName reports whether name is a registered venue id.
func KnownName(name string) bool {
	switch NormalizeName(name) {
	case NameBinance, NameGate:
		return true
	default:
		return false
	}
}
