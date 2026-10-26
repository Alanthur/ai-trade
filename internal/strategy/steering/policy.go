// Package steering maps news sentiment + Polymarket odds into paper-strategy weights.
package steering

import (
	"fmt"
	"strings"
	"time"

	"ai-trade/internal/signals/news"
	"ai-trade/internal/signals/polymarket"
)

// Bias is the directional lean for paper books.
type Bias string

const (
	BiasLong    Bias = "long"
	BiasShort   Bias = "short"
	BiasNeutral Bias = "neutral"
)

// Config tunes how strongly signals reshape strategy weights.
type Config struct {
	MinNewsAbsScore float64 // |news| below this → treat news as neutral
	PolyYesBullish  float64 // avg YES above → poly bullish lean
	PolyYesBearish  float64 // avg YES below → poly bearish lean
	SizeMultMin     float64
	SizeMultMax     float64
	AlignBoost      float64 // extra size when news+poly agree
}

// DefaultConfig returns conservative paper-trading defaults.
func DefaultConfig() Config {
	return Config{
		MinNewsAbsScore: 0.12,
		PolyYesBullish:  0.55,
		PolyYesBearish:  0.45,
		SizeMultMin:     0.5,
		SizeMultMax:     1.5,
		AlignBoost:      0.25,
	}
}

// Decision is applied by the daemon to enable/weight strategies and size paper orders.
type Decision struct {
	At             time.Time          `json:"at"`
	Bias           Bias               `json:"bias"`
	SizeMultiplier float64            `json:"size_multiplier"`
	NewsScore      float64            `json:"news_score"`
	NewsTag        news.Sentiment     `json:"news_tag"`
	PolyYesAvg     float64            `json:"poly_yes_avg"`
	PolyTag        news.Sentiment     `json:"poly_tag"`
	Aligned        bool               `json:"aligned"`
	Enabled        map[string]bool    `json:"enabled"`
	Weights        map[string]float64 `json:"weights"`
	Reasons        []string           `json:"reasons"`
	TopNews        []string           `json:"top_news,omitempty"`
	TopMarkets     []string           `json:"top_markets,omitempty"`
}

// Policy computes Decisions from the latest signal batches.
type Policy struct {
	Cfg Config
}

// Evaluate combines news + Polymarket into a steering Decision.
func (p Policy) Evaluate(items []news.Item, markets []polymarket.Market) Decision {
	cfg := p.Cfg
	if cfg.SizeMultMin <= 0 {
		cfg = DefaultConfig()
	}
	now := time.Now().UTC()
	newsScore := news.AggregateScore(items)
	newsTag := news.TagFromScore(newsScore)
	if abs(newsScore) < cfg.MinNewsAbsScore {
		newsTag = news.Neutral
		newsScore = 0
	}

	polyAvg, polyTag, polyN := polyImplied(markets, cfg)
	aligned := false
	bias := BiasNeutral
	reasons := []string{}

	switch {
	case newsTag == news.Bullish && polyTag == news.Bullish:
		bias = BiasLong
		aligned = true
		reasons = append(reasons, "news+polymarket both bullish")
	case newsTag == news.Bearish && polyTag == news.Bearish:
		bias = BiasShort
		aligned = true
		reasons = append(reasons, "news+polymarket both bearish")
	case newsTag == news.Bullish && polyTag != news.Bearish:
		bias = BiasLong
		reasons = append(reasons, "news bullish (poly not opposing)")
	case newsTag == news.Bearish && polyTag != news.Bullish:
		bias = BiasShort
		reasons = append(reasons, "news bearish (poly not opposing)")
	case polyTag == news.Bullish && newsTag == news.Neutral:
		bias = BiasLong
		reasons = append(reasons, "polymarket yes-avg bullish; news neutral")
	case polyTag == news.Bearish && newsTag == news.Neutral:
		bias = BiasShort
		reasons = append(reasons, "polymarket yes-avg bearish; news neutral")
	default:
		reasons = append(reasons, "signals mixed/neutral → keep default weights")
	}

	size := 1.0
	switch bias {
	case BiasLong, BiasShort:
		size = 1.0 + abs(newsScore)*0.4
		if polyTag != news.Neutral && polyN > 0 {
			size += abs(polyAvg-0.5) * 0.6
		}
		if aligned {
			size += cfg.AlignBoost
		}
	}
	if size < cfg.SizeMultMin {
		size = cfg.SizeMultMin
	}
	if size > cfg.SizeMultMax {
		size = cfg.SizeMultMax
	}

	enabled, weights := strategyMap(bias, aligned)
	return Decision{
		At:             now,
		Bias:           bias,
		SizeMultiplier: size,
		NewsScore:      newsScore,
		NewsTag:        newsTag,
		PolyYesAvg:     polyAvg,
		PolyTag:        polyTag,
		Aligned:        aligned,
		Enabled:        enabled,
		Weights:        weights,
		Reasons:        reasons,
		TopNews:        topNews(items, 5),
		TopMarkets:     topMarkets(markets, 5),
	}
}

func polyImplied(markets []polymarket.Market, cfg Config) (avg float64, tag news.Sentiment, n int) {
	sum := 0.0
	wsum := 0.0
	for _, m := range markets {
		if m.Closed || m.YesPrice <= 0 {
			continue
		}
		w := 1.0 + m.Volume/1e6
		if isDirectionalUp(m.Title) {
			w *= 1.5
		}
		sum += m.YesPrice * w
		wsum += w
		n++
	}
	if n == 0 || wsum == 0 {
		return 0.5, news.Neutral, 0
	}
	avg = sum / wsum
	switch {
	case avg >= cfg.PolyYesBullish:
		tag = news.Bullish
	case avg <= cfg.PolyYesBearish:
		tag = news.Bearish
	default:
		tag = news.Neutral
	}
	return avg, tag, n
}

func isDirectionalUp(title string) bool {
	h := strings.ToLower(title)
	keys := []string{"above", "reach", "hit", "rally", "up", "higher", "ath", "all-time"}
	for _, k := range keys {
		if strings.Contains(h, k) {
			return true
		}
	}
	return false
}

func strategyMap(bias Bias, aligned bool) (map[string]bool, map[string]float64) {
	enabled := map[string]bool{
		"ma_crossover":   true,
		"tick_momentum":  true,
		"mean_reversion": true,
		"range_breakout": true,
		"poly_news":      true,
		"manual":         true,
	}
	weights := map[string]float64{
		"ma_crossover":   1.0,
		"tick_momentum":  1.0,
		"mean_reversion": 1.0,
		"range_breakout": 1.0,
		"poly_news":      0.0,
		"manual":         1.0,
	}
	switch bias {
	case BiasLong, BiasShort:
		weights["tick_momentum"] = 1.35
		weights["range_breakout"] = 1.2
		weights["mean_reversion"] = 0.7
		weights["ma_crossover"] = 1.0
		if aligned {
			weights["poly_news"] = 1.0
			enabled["poly_news"] = true
		} else {
			weights["poly_news"] = 0.0
			enabled["poly_news"] = false
		}
	default:
		weights["mean_reversion"] = 1.15
		weights["tick_momentum"] = 0.85
		enabled["poly_news"] = false
		weights["poly_news"] = 0
	}
	return enabled, weights
}

func topNews(items []news.Item, n int) []string {
	out := make([]string, 0, n)
	for _, it := range items {
		if len(out) >= n {
			break
		}
		out = append(out, it.Headline+" ["+string(it.Sentiment)+"]")
	}
	return out
}

func topMarkets(markets []polymarket.Market, n int) []string {
	out := make([]string, 0, n)
	for _, m := range markets {
		if len(out) >= n {
			break
		}
		out = append(out, fmt.Sprintf("%s yes=%.3f", m.Title, m.YesPrice))
	}
	return out
}

func abs(x float64) float64 {
	if x < 0 {
		return -x
	}
	return x
}
