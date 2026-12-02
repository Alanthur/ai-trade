// Package gex fetches free delayed equity options (CBOE CDN) and aggregates
// dealer gamma exposure (GEX) for US-index regime gating.
//
// Convention (SpotGamma-style): call GEX positive, put GEX negative.
// Gamma flip = strike where cumulative by-strike net GEX crosses 0.
// Spot above flip (+ band) → ranging / mean-reversion; below → trend / breakout.
// Flip band + confirm_refreshes provide Schmitt-style hysteresis near the flip.
// No API key; paper-safe snapshots under data/gex (latest.json exposes Flip fields).
package gex
