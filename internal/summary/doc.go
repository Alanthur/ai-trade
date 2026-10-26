// Package summary produces end-of-day aggregate metrics from paper fills and equity JSONL.
//
// Win rate is defined as profitable closed/reduce fills divided by all closed/reduce fills
// (realized_pnl > 0). This is not model accuracy and not a ≥90% claim.
package summary
