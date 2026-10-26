// Package news provides pluggable crypto news providers and lightweight sentiment tags.
package news

import (
	"context"
	"strings"
	"time"
)

// Sentiment is a coarse bullish/bearish/neutral tag.
type Sentiment string

const (
	Bullish Sentiment = "bullish"
	Bearish Sentiment = "bearish"
	Neutral Sentiment = "neutral"
)

// Item is one news headline with optional per-asset tags.
type Item struct {
	Headline    string               `json:"headline"`
	Source      string               `json:"source"`
	URL         string               `json:"url,omitempty"`
	Sentiment   Sentiment            `json:"sentiment"`
	Score       float64              `json:"score"` // roughly [-1, 1]
	Assets      map[string]Sentiment `json:"assets,omitempty"`
	PublishedAt time.Time            `json:"published_at"`
	Provider    string               `json:"provider"`
}

// Provider fetches recent crypto headlines.
type Provider interface {
	Name() string
	Fetch(ctx context.Context) ([]Item, error)
}

// AggregateScore averages item scores in [-1, 1]; empty → 0.
func AggregateScore(items []Item) float64 {
	if len(items) == 0 {
		return 0
	}
	sum := 0.0
	for _, it := range items {
		sum += it.Score
	}
	return sum / float64(len(items))
}

// TagFromScore maps a score to bullish/bearish/neutral.
func TagFromScore(score float64) Sentiment {
	switch {
	case score >= 0.15:
		return Bullish
	case score <= -0.15:
		return Bearish
	default:
		return Neutral
	}
}

// ScoreHeadline applies a tiny keyword lexicon (no LLM). Noisy by design.
func ScoreHeadline(headline string) (float64, Sentiment) {
	h := strings.ToLower(headline)
	bull := []string{
		"surge", "rally", "soar", "jump", "gain", "bull", "record high", "all-time high",
		"ath", "approve", "approval", "etf inflow", "inflows", "adoption", "breakout",
		"pump", "recover", "rebound", "upside", "positive",
	}
	bear := []string{
		"crash", "plunge", "dump", "slash", "bear", "hack", "exploit", "sec sue",
		"lawsuit", "ban", "crackdown", "liquidation", "sell-off", "selloff", "outflow",
		"fraud", "collapse", "downside", "fear", "warning", "investigation",
	}
	score := 0.0
	for _, w := range bull {
		if strings.Contains(h, w) {
			score += 0.25
		}
	}
	for _, w := range bear {
		if strings.Contains(h, w) {
			score -= 0.25
		}
	}
	if score > 1 {
		score = 1
	}
	if score < -1 {
		score = -1
	}
	return score, TagFromScore(score)
}

// AssetTags detects BTC/ETH mentions and applies the same sentiment.
func AssetTags(headline string, sent Sentiment) map[string]Sentiment {
	h := strings.ToLower(headline)
	out := map[string]Sentiment{}
	if strings.Contains(h, "btc") || strings.Contains(h, "bitcoin") {
		out["BTC"] = sent
	}
	if strings.Contains(h, "eth") || strings.Contains(h, "ethereum") {
		out["ETH"] = sent
	}
	return out
}
