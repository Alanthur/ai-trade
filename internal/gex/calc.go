package gex

import (
	"math"
	"sort"
	"strings"
	"time"
)

// SpotGamma-style dealer GEX convention (documented in project docs):
//
//	call_gex = + |γ| · OI · 100 · S² · 0.01
//	put_gex  = − |γ| · OI · 100 · S² · 0.01
//	net_gex  = Σ call_gex + Σ put_gex
//
// Positive net → dealers long gamma → mean-reversion / range.
// Negative net → dealers short gamma → trend / directional.
// Units: USD notional per 1% underlying move (divide by 1e9 for "billions").

const contractMult = 100.0

// SymbolGEX is aggregated dealer gamma exposure for one underlying.
type SymbolGEX struct {
	Symbol       string
	Spot         float64
	CallGEX      float64
	PutGEX       float64
	NetGEX       float64
	NetGEXBn     float64 // net / 1e9
	Contracts    int
	Expiries     []string
	MaxDTE       int
	AsOf         time.Time
	SkippedNoOI  int
	SkippedDTE   int
	SkippedParse int
}

// Snapshot is a multi-symbol GEX refresh used for US regime gating.
type Snapshot struct {
	At          time.Time
	Provider    string
	Symbols     []SymbolGEX
	NetGEX      float64
	NetGEXBn    float64
	Sign        int // +1 positive, -1 negative, 0 flat/unknown
	RegimeHint  string // ranging | trend | unknown
	OK          bool
	Err         string
	SourceNotes []string
}

// AggregateSymbol computes SpotGamma-style GEX for contracts within [0, maxDTE] days.
func AggregateSymbol(symbol string, spot float64, contracts []Contract, maxDTE int, asOf time.Time) SymbolGEX {
	out := SymbolGEX{
		Symbol: symbol,
		Spot:   spot,
		MaxDTE: maxDTE,
		AsOf:   asOf,
	}
	if spot <= 0 || maxDTE < 0 {
		return out
	}
	expSet := map[string]struct{}{}
	scale := contractMult * spot * spot * 0.01
	for _, c := range contracts {
		if !strings.EqualFold(c.Root, symbol) {
			out.SkippedParse++
			continue
		}
		dte := DTE(c.Expiry, asOf)
		if dte < 0 || dte > maxDTE {
			out.SkippedDTE++
			continue
		}
		if c.OI <= 0 || c.Gamma == 0 || math.IsNaN(c.Gamma) {
			out.SkippedNoOI++
			continue
		}
		g := math.Abs(c.Gamma) * c.OI * scale
		if c.IsCall {
			out.CallGEX += g
		} else {
			out.PutGEX -= g
		}
		out.Contracts++
		expSet[FormatExpiry(c.Expiry)] = struct{}{}
	}
	out.NetGEX = out.CallGEX + out.PutGEX
	out.NetGEXBn = out.NetGEX / 1e9
	exps := make([]string, 0, len(expSet))
	for e := range expSet {
		exps = append(exps, e)
	}
	sort.Strings(exps)
	out.Expiries = exps
	return out
}

// BuildSnapshot merges per-symbol GEX and assigns regime hint from net sign.
func BuildSnapshot(provider string, parts []SymbolGEX, posThresh, negThresh float64, asOf time.Time) Snapshot {
	snap := Snapshot{
		At:       asOf,
		Provider: provider,
		Symbols:  parts,
		OK:       len(parts) > 0,
	}
	var net float64
	var used int
	for _, p := range parts {
		if p.Contracts <= 0 || p.Spot <= 0 {
			continue
		}
		net += p.NetGEX
		used++
	}
	snap.NetGEX = net
	snap.NetGEXBn = net / 1e9
	if used == 0 {
		snap.OK = false
		snap.Sign = 0
		snap.RegimeHint = "unknown"
		snap.Err = "no contracts aggregated"
		return snap
	}
	switch {
	case net > posThresh:
		snap.Sign = 1
		snap.RegimeHint = "ranging"
	case net < negThresh:
		snap.Sign = -1
		snap.RegimeHint = "trend"
	default:
		snap.Sign = 0
		snap.RegimeHint = "unknown"
	}
	return snap
}

