package gate

import (
	"fmt"
	"strings"

	"ai-trade/internal/exchange"
)

// InstrumentClass is the Gate product line used for a canonical symbol.
type InstrumentClass string

const (
	// InstrumentFutures = USDT (or BTC) perpetual futures (普通合约).
	InstrumentFutures InstrumentClass = "futures"
	// InstrumentCFD = Gate TradFi / CFD (差价合约) via /tradfi/*.
	InstrumentCFD InstrumentClass = "cfd"
)

// Official Gate CFD index product codes (GET /tradfi/symbols, is_base=true).
const (
	CFDSymbolUS500  = "US500"  // S&P 500
	CFDSymbolNAS100 = "NAS100" // Nasdaq 100
	CFDSymbolUS30   = "US30"   // Dow Jones 30
)

// cfdIndexMap maps project canonical symbols → Gate CFD index codes.
// Prefer official index products (三大股指) over ETF CFD tickers (QQQ/DIA/SPYM).
var cfdIndexMap = map[string]string{
	// S&P 500
	"SPYUSDT":  CFDSymbolUS500,
	"SPY":      CFDSymbolUS500,
	"US500":    CFDSymbolUS500,
	"US500USDT": CFDSymbolUS500,
	// Nasdaq-100
	"QQQUSDT":   CFDSymbolNAS100,
	"QQQ":       CFDSymbolNAS100,
	"NAS100":    CFDSymbolNAS100,
	"NAS100USDT": CFDSymbolNAS100,
	// Dow Jones 30 (Gate-ready; Binance TradFi has no DIA equity perp)
	"DIAUSDT":  CFDSymbolUS30,
	"DIA":      CFDSymbolUS30,
	"US30":     CFDSymbolUS30,
	"US30USDT": CFDSymbolUS30,
}

// reverseCFD maps Gate CFD native → preferred canonical project symbol.
var reverseCFD = map[string]string{
	CFDSymbolUS500:  "SPYUSDT",
	CFDSymbolNAS100: "QQQUSDT",
	CFDSymbolUS30:   "DIAUSDT",
}

// ClassOf reports whether a canonical symbol routes to Gate futures or CFD.
func ClassOf(canonical exchange.Symbol) (InstrumentClass, error) {
	s := strings.ToUpper(strings.TrimSpace(string(canonical)))
	if s == "" {
		return "", fmt.Errorf("gate: empty symbol")
	}
	if _, ok := cfdIndexMap[s]; ok {
		return InstrumentCFD, nil
	}
	// Native CFD codes already
	switch s {
	case CFDSymbolUS500, CFDSymbolNAS100, CFDSymbolUS30:
		return InstrumentCFD, nil
	}
	if strings.Contains(s, "_") || strings.HasSuffix(s, "USDT") || strings.HasSuffix(s, "USD") {
		return InstrumentFutures, nil
	}
	return "", fmt.Errorf("gate: unsupported symbol mapping for %q", canonical)
}

// IsCFDSymbol reports whether the symbol is a Gate CFD (US index) instrument.
func IsCFDSymbol(canonical exchange.Symbol) bool {
	c, err := ClassOf(canonical)
	return err == nil && c == InstrumentCFD
}

// MapSymbol converts a canonical project symbol to a Gate native id.
//
//	BTCUSDT / ETHUSDT → BTC_USDT / ETH_USDT (USDT perpetual futures)
//	SPYUSDT → US500, QQQUSDT → NAS100, DIAUSDT → US30 (CFD indices)
func MapSymbol(canonical exchange.Symbol) (string, error) {
	s := strings.ToUpper(strings.TrimSpace(string(canonical)))
	if s == "" {
		return "", fmt.Errorf("gate: empty symbol")
	}
	if native, ok := cfdIndexMap[s]; ok {
		return native, nil
	}
	// Already Gate futures-style?
	if strings.Contains(s, "_") {
		return s, nil
	}
	switch {
	case strings.HasSuffix(s, "USDT"):
		base := strings.TrimSuffix(s, "USDT")
		if base == "" {
			return "", fmt.Errorf("gate: invalid symbol %q", canonical)
		}
		// Reject unknown *USDT that look like equity tickers without CFD map.
		if looksLikeEquityTicker(base) {
			return "", fmt.Errorf("gate: %s has no Gate CFD/futures mapping", s)
		}
		return base + "_USDT", nil
	case strings.HasSuffix(s, "USD"):
		base := strings.TrimSuffix(s, "USD")
		if base == "" {
			return "", fmt.Errorf("gate: invalid symbol %q", canonical)
		}
		return base + "_USD", nil
	default:
		return "", fmt.Errorf("gate: unsupported symbol mapping for %q (want crypto *USDT or US index CFD)", canonical)
	}
}

// CanonicalSymbol converts a Gate native id back to a project canonical symbol.
// Futures BTC_USDT → BTCUSDT; CFD US500 → SPYUSDT (preferred project id).
func CanonicalSymbol(native string) string {
	s := strings.ToUpper(strings.TrimSpace(native))
	if s == "" {
		return s
	}
	if canon, ok := reverseCFD[s]; ok {
		return canon
	}
	if i := strings.LastIndex(s, "_"); i > 0 && i < len(s)-1 {
		return s[:i] + s[i+1:]
	}
	return s
}

func looksLikeEquityTicker(base string) bool {
	switch base {
	case "SPY", "QQQ", "DIA", "IWM", "SPX", "NDX", "DJI", "TQQQ", "SQQQ":
		return true
	default:
		return false
	}
}
