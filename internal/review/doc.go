// Package review loads a day's paper fills (and optional notes) and writes
// Markdown + JSON daily reports under data/reviews/.
//
// Full kline replay and automated parameter search are deferred; reports include
// placeholder sections for strategy-parameter and run-comparison notes.
//
// Day-end JSON also carries a readonly evidence fingerprint (config_hash, version,
// end-of-day GEX flip/band summary, strategy_scores path) for multi-day research
// comparability. Evidence never gates orders.
package review
