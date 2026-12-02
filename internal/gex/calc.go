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
//
// Gamma Flip: strike where cumulative by-strike net GEX crosses 0 (low→high).
// SpotGamma convention: spot above flip → +GEX / ranging; below → −GEX / trend.

const contractMult = 100.0

// SymbolGEX is aggregated dealer gamma exposure for one underlying.
type SymbolGEX struct {
	Symbol       string
	Spot         float64
	CallGEX      float64
	PutGEX       float64
	NetGEX       float64
	NetGEXBn     float64 // net / 1e9
	// Flip is the estimated gamma-flip level (spot where cum net GEX crosses 0).
	Flip float64 `json:",omitempty"`
	// DistToFlipPct = (spot - flip) / spot * 100; positive = above flip.
	DistToFlipPct float64 `json:",omitempty"`
	FlipOK        bool    `json:",omitempty"`
	Contracts     int
	Expiries      []string
	MaxDTE        int
	AsOf          time.Time
	SkippedNoOI   int
	SkippedDTE    int
	SkippedParse  int
}

// Snapshot is a multi-symbol GEX refresh used for US regime gating.
type Snapshot struct {
	At       time.Time
	Provider string
	Symbols  []SymbolGEX
	NetGEX   float64
	NetGEXBn float64
	Sign     int    // +1 positive, -1 negative, 0 flat/unknown
	RegimeHint string // ranging | trend | unknown

	// Flip fields (primary = first symbol with FlipOK, typically SPY).
	PrimarySymbol string  `json:",omitempty"`
	Spot          float64 `json:",omitempty"`
	Flip          float64 `json:",omitempty"`
	FlipOK        bool    `json:",omitempty"`
	DistToFlipPct float64 `json:",omitempty"`
	// BandHalfWidth is the absolute price half-band around flip used for hysteresis.
	BandHalfWidth float64 `json:",omitempty"`
	// InFlipBand is true when spot is inside [flip-band, flip+band].
	InFlipBand bool `json:",omitempty"`
	// Hysteresis: raw candidate vs committed state for visibility.
	RawRegime       string `json:",omitempty"`
	CommittedRegime string `json:",omitempty"`
	PendingRegime   string `json:",omitempty"`
	ConfirmCount    int    `json:",omitempty"`
	ConfirmNeed     int    `json:",omitempty"`
	BandHold        bool   `json:",omitempty"` // true when band suppressed a flip candidate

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
	byStrike := map[float64]float64{}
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
			byStrike[c.Strike] += g
		} else {
			out.PutGEX -= g
			byStrike[c.Strike] -= g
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

	if flip, ok := FlipFromStrikeGEX(byStrike); ok {
		out.Flip = flip
		out.FlipOK = true
		out.DistToFlipPct = (spot - flip) / spot * 100
	}
	return out
}

// FlipFromStrikeGEX finds the strike where cumulative by-strike net GEX crosses 0
// when walking strikes ascending. Linearly interpolates between bracketing strikes.
func FlipFromStrikeGEX(byStrike map[float64]float64) (flip float64, ok bool) {
	if len(byStrike) < 2 {
		return 0, false
	}
	strikes := make([]float64, 0, len(byStrike))
	for k := range byStrike {
		strikes = append(strikes, k)
	}
	sort.Float64s(strikes)
	cum := 0.0
	prevStrike := strikes[0]
	prevCum := 0.0
	for i, k := range strikes {
		cum += byStrike[k]
		if i == 0 {
			prevStrike = k
			prevCum = cum
			continue
		}
		// Zero crossing (inclusive of landing exactly on 0).
		if (prevCum < 0 && cum >= 0) || (prevCum > 0 && cum <= 0) || cum == 0 {
			if cum == 0 {
				return k, true
			}
			den := cum - prevCum
			if den == 0 || math.IsNaN(den) {
				return k, true
			}
			// Interpolate strike at cum=0.
			t := -prevCum / den
			if t < 0 {
				t = 0
			}
			if t > 1 {
				t = 1
			}
			return prevStrike + t*(k-prevStrike), true
		}
		prevStrike = k
		prevCum = cum
	}
	return 0, false
}

// BandHalfWidthAbs returns the absolute half-band around flip from pct-of-spot and/or points.
// Points take precedence when > 0; otherwise pct of spot (default 0.20%).
func BandHalfWidthAbs(spot, bandPct, bandPoints float64) float64 {
	if spot <= 0 {
		return 0
	}
	if bandPoints > 0 {
		return bandPoints
	}
	if bandPct < 0 {
		bandPct = 0
	}
	return spot * bandPct / 100.0
}

// BuildSnapshot merges per-symbol GEX and assigns regime hint from net sign (+ flip fields).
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
		if !snap.FlipOK && p.FlipOK {
			snap.PrimarySymbol = p.Symbol
			snap.Spot = p.Spot
			snap.Flip = p.Flip
			snap.FlipOK = true
			snap.DistToFlipPct = p.DistToFlipPct
		}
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
