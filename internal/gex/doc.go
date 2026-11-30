// Package gex fetches free delayed equity options (CBOE CDN) and aggregates
// dealer gamma exposure (GEX) for US-index regime gating.
//
// Convention (SpotGamma-style): call GEX positive, put GEX negative.
// Positive net GEX → ranging / mean-reversion; negative → trend / breakout.
// No API key; paper-safe snapshots under data/gex.
package gex
