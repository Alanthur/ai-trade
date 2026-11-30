package gex

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Contract is one OCC-style equity option row after parse + filter.
type Contract struct {
	Root      string
	Expiry    time.Time // calendar date (UTC midnight of that date)
	IsCall    bool
	Strike    float64
	OI        float64
	Gamma     float64 // abs gamma used for GEX
	IV        float64
	RawSymbol string
}

// ParseOCC parses symbols like SPY261204C00730000 or QQQ261201P00650000.
func ParseOCC(raw string) (root string, expiry time.Time, isCall bool, strike float64, ok bool) {
	s := strings.ToUpper(strings.TrimSpace(raw))
	if s == "" {
		return "", time.Time{}, false, 0, false
	}
	// Find YYMMDD digit run after alphabetic root.
	i := 0
	for i < len(s) && unicode.IsLetter(rune(s[i])) {
		i++
	}
	if i == 0 || i+6 >= len(s) {
		return "", time.Time{}, false, 0, false
	}
	root = s[:i]
	datePart := s[i : i+6]
	rest := s[i+6:]
	if len(rest) < 9 {
		return "", time.Time{}, false, 0, false
	}
	cp := rest[0]
	strikePart := rest[1:]
	if cp != 'C' && cp != 'P' {
		return "", time.Time{}, false, 0, false
	}
	yy, err1 := strconv.Atoi(datePart[0:2])
	mm, err2 := strconv.Atoi(datePart[2:4])
	dd, err3 := strconv.Atoi(datePart[4:6])
	strikeRaw, err4 := strconv.ParseFloat(strikePart, 64)
	if err1 != nil || err2 != nil || err3 != nil || err4 != nil || mm < 1 || mm > 12 || dd < 1 || dd > 31 {
		return "", time.Time{}, false, 0, false
	}
	year := 2000 + yy
	expiry = time.Date(year, time.Month(mm), dd, 0, 0, 0, 0, time.UTC)
	return root, expiry, cp == 'C', strikeRaw / 1000.0, true
}

// DTE returns calendar days from asOf (UTC date) to expiry date (0 = expiry day).
func DTE(expiry, asOf time.Time) int {
	e := time.Date(expiry.Year(), expiry.Month(), expiry.Day(), 0, 0, 0, 0, time.UTC)
	a := time.Date(asOf.UTC().Year(), asOf.UTC().Month(), asOf.UTC().Day(), 0, 0, 0, 0, time.UTC)
	return int(e.Sub(a).Hours() / 24)
}

// FormatExpiry returns YYYY-MM-DD for logs.
func FormatExpiry(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format("2006-01-02")
}

// MustParseOCC is like ParseOCC but returns an error.
func MustParseOCC(raw string) (Contract, error) {
	root, exp, isCall, strike, ok := ParseOCC(raw)
	if !ok {
		return Contract{}, fmt.Errorf("gex: bad OCC symbol %q", raw)
	}
	return Contract{Root: root, Expiry: exp, IsCall: isCall, Strike: strike, RawSymbol: raw}, nil
}
