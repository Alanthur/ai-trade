// Package risk enforces drawdown and leverage hard limits on the open path.
// When peak-relative drawdown reaches the configured max (default 20%), new opens are blocked.
package risk
