// Package steering maps news sentiment + Polymarket odds into paper-strategy weights.
package steering

import (
	"fmt"
	"strings"
	"time"

	"ai-trade/internal/exchange"
	"ai-trade/internal/signals/news"
	"ai-trade/internal/signals/polymarket"
)

// ConflictsOpen reports whether an open side fights a clear directional bias.
// Neutral / empty bias never conflicts. Reduce-only / closes are the caller's concern.
func ConflictsOpen(bias Bias, side exchange.Side) bool {
	switch bias {
	case BiasLong:
		return side == exchange.SideSell
	case BiasShort:
		return side == exchange.SideBuy
	default:
		return false
	}
}

// Bias is the directional lean for paper books.
type Bias string

const (
	BiasLong    Bias = "long"
	BiasShort   Bias = "short"
	BiasNeutral Bias = "neutral"
)

// Config tunes how strongly signals reshape strategy weights.
type Config struct {
	PolyObserveOnly bool
	MinNewsAbsScore float64 // |news| below this → treat news as neutral
	PolyYesBullish  float64 // avg YES above → poly bullish lean
	PolyYesBearish  float64 // avg YES below → poly bearish lean
	SizeMultMin     float64
	SizeMultMax     float64
	AlignBoost      float64 // extra size when news+poly agree
	// ConflictDamp reduces size_multiplier when news and poly oppose (default 0.55).
	ConflictDamp float64
	// PerformancePriors scale base weights from recent by_strategy expectancy
	// (e.g. 2026-10-26: mean_reversion fee bleed → lower prior).
	PerformancePriors map[string]float64
}

// DefaultConfig returns conservative paper-trading defaults.
// Priors reflect 2026-10-26 paper review: mean_reversion dominated fills/fees with
// flat expectancy; directional books traded little — tilt away from MR overtrading.
func DefaultConfig() Config {
	return Config{
		MinNewsAbsScore: 0.15,
		PolyYesBullish:  0.58,
		PolyYesBearish:  0.42,
		SizeMultMin:     0.4,
		SizeMultMax:     1.35,
		AlignBoost:      0.2,
		ConflictDamp:    0.55,
		PerformancePriors: map[string]float64{
			// 2026-10-26: MR 32 fills / 6.43 fees / -0.52 PnL → cut hard
			"mean_reversion": 0.45,
			// sparse losers; keep modest until more sample
			"tick_momentum":       0.95,
			"range_breakout":      1.05,
			"ma_crossover":        1.15,
			"poly_news":           0.85,
			"rsi_reversion":       0.7, // MR-family; start conservative
			"bollinger_bounce":    0.75,
			"ema_cross":           1.1,
			"macd_cross":          1.05,
			"donchian_breakout":   1.05,
			"supertrend":          1.0,
			"us_session_track":    1.05, // US RTH lead; self-gated outside session
			"short_term_reversal": 1.0,  // US-open fade; time-gated, own book
			"overnight_fade":      1.0,  // prior-day large-move fade; own book
			"macro_event_scalp":   1.0,  // US macro window scalp; self-gated, own book
			"manual":              1.0,
		},
	}
}

// Decision is applied by the daemon to enable/weight strategies and size paper orders.
type Decision struct {
	At              time.Time          `json:"at"`
	Bias            Bias               `json:"bias"`
	SizeMultiplier  float64            `json:"size_multiplier"`
	NewsScore       float64            `json:"news_score"`
	NewsTag         news.Sentiment     `json:"news_tag"`
	PolyYesAvg      float64            `json:"poly_yes_avg"`
	PolyObservedTag news.Sentiment     `json:"poly_observed_tag,omitempty"`
	PolyTag         news.Sentiment     `json:"poly_tag"`
	Aligned         bool               `json:"aligned"`
	Conflict        bool               `json:"conflict"`
	Enabled         map[string]bool    `json:"enabled"`
	Weights         map[string]float64 `json:"weights"`
	Reasons         []string           `json:"reasons"`
	TopNews         []string           `json:"top_news,omitempty"`
	TopMarkets      []string           `json:"top_markets,omitempty"`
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
	if cfg.ConflictDamp <= 0 || cfg.ConflictDamp > 1 {
		cfg.ConflictDamp = 0.55
	}
	now := time.Now().UTC()
	newsScore := news.AggregateScore(items)
	newsTag := news.TagFromScore(newsScore)
	if abs(newsScore) < cfg.MinNewsAbsScore {
		newsTag = news.Neutral
		newsScore = 0
	}

	polyAvg, polyTag, polyN := polyImplied(markets, cfg)
	observed := polyTag
	if cfg.PolyObserveOnly {
		// Keep the diagnostic average but exclude it from bias, alignment and sizing.
		polyTag = news.Neutral
	}
	aligned := false
	conflict := false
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
	case newsTag == news.Bullish && polyTag == news.Bearish:
		conflict = true
		bias = BiasNeutral
		reasons = append(reasons, "news bullish vs polymarket bearish → dampen size, stay neutral")
	case newsTag == news.Bearish && polyTag == news.Bullish:
		conflict = true
		bias = BiasNeutral
		reasons = append(reasons, "news bearish vs polymarket bullish → dampen size, stay neutral")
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

	if cfg.PolyObserveOnly {
		reasons = append(reasons, "prediction markets observed only")
	}
	size := 1.0
	switch bias {
	case BiasLong, BiasShort:
		size = 1.0 + abs(newsScore)*0.35
		if polyTag != news.Neutral && polyN > 0 {
			size += abs(polyAvg-0.5) * 0.5
		}
		if aligned {
			size += cfg.AlignBoost
		}
	}
	if conflict {
		size *= cfg.ConflictDamp
		reasons = append(reasons, fmt.Sprintf("conflict damp x%.2f", cfg.ConflictDamp))
	}
	if size < cfg.SizeMultMin {
		size = cfg.SizeMultMin
	}
	if size > cfg.SizeMultMax {
		size = cfg.SizeMultMax
	}

	enabled, weights := strategyMap(bias, aligned, conflict, cfg.PerformancePriors)
	return Decision{
		At:              now,
		Bias:            bias,
		SizeMultiplier:  size,
		NewsScore:       newsScore,
		NewsTag:         newsTag,
		PolyYesAvg:      polyAvg,
		PolyTag:         polyTag,
		PolyObservedTag: observed,
		Aligned:         aligned,
		Conflict:        conflict,
		Enabled:         enabled,
		Weights:         weights,
		Reasons:         reasons,
		TopNews:         topNews(items, 5),
		TopMarkets:      topMarkets(markets, 5),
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

func strategyMap(bias Bias, aligned, conflict bool, priors map[string]float64) (map[string]bool, map[string]float64) {
	enabled := map[string]bool{
		"ma_crossover":        true,
		"tick_momentum":       true,
		"mean_reversion":      true,
		"range_breakout":      true,
		"poly_news":           true,
		"rsi_reversion":       true,
		"bollinger_bounce":    true,
		"ema_cross":           true,
		"macd_cross":          true,
		"donchian_breakout":   true,
		"supertrend":          true,
		"us_session_track":    true,
		"short_term_reversal": true,
		"overnight_fade":      true,
		"macro_event_scalp":   true,
		"manual":              true,
	}
	weights := map[string]float64{
		"ma_crossover":        1.0,
		"tick_momentum":       1.0,
		"mean_reversion":      1.0,
		"range_breakout":      1.0,
		"poly_news":           0.0,
		"rsi_reversion":       1.0,
		"bollinger_bounce":    1.0,
		"ema_cross":           1.0,
		"macd_cross":          1.0,
		"donchian_breakout":   1.0,
		"supertrend":          1.0,
		"us_session_track":    1.0,
		"short_term_reversal": 1.0,
		"overnight_fade":      1.0,
		"macro_event_scalp":   1.0,
		"manual":              1.0,
	}
	switch bias {
	case BiasLong, BiasShort:
		// Directional regime: favour momentum/breakout/MA; cut MR (trend fades fail).
		// short_term_reversal / overnight_fade stay modest — they fade, not chase.
		weights["tick_momentum"] = 1.45
		weights["range_breakout"] = 1.3
		weights["donchian_breakout"] = 1.3
		weights["ema_cross"] = 1.25
		weights["macd_cross"] = 1.2
		weights["supertrend"] = 1.2
		weights["us_session_track"] = 1.15
		weights["short_term_reversal"] = 0.85
		weights["overnight_fade"] = 0.8
		weights["macro_event_scalp"] = 1.05 // event windows lean directional
		weights["mean_reversion"] = 0.35
		weights["rsi_reversion"] = 0.4
		weights["bollinger_bounce"] = 0.4
		weights["ma_crossover"] = 1.2
		if aligned {
			weights["poly_news"] = 1.1
			enabled["poly_news"] = true
		} else {
			weights["poly_news"] = 0.0
			enabled["poly_news"] = false
		}
	default:
		// Chop / neutral: favour mean reversion modestly but keep prior damp from fee bleed day.
		weights["mean_reversion"] = 0.95
		weights["rsi_reversion"] = 1.05
		weights["bollinger_bounce"] = 1.0
		weights["short_term_reversal"] = 1.1 // open fade fits chop/exhaustion days
		weights["overnight_fade"] = 1.15     // next-day fade fits mean-reversion days
		weights["macro_event_scalp"] = 0.95  // still allow; self-gated by calendar
		weights["tick_momentum"] = 0.65
		weights["range_breakout"] = 0.75
		weights["donchian_breakout"] = 0.7
		weights["ema_cross"] = 0.85
		weights["macd_cross"] = 0.85
		weights["supertrend"] = 0.8
		weights["us_session_track"] = 0.9
		weights["ma_crossover"] = 1.0
		enabled["poly_news"] = false
		weights["poly_news"] = 0
	}
	if conflict {
		// Conflicting external signals: shrink poly and cut aggressive books.
		enabled["poly_news"] = false
		weights["poly_news"] = 0
		weights["tick_momentum"] *= 0.7
		weights["short_term_reversal"] *= 0.75
		weights["overnight_fade"] *= 0.75
		weights["range_breakout"] *= 0.7
		weights["donchian_breakout"] *= 0.7
		weights["mean_reversion"] *= 0.7
		weights["rsi_reversion"] *= 0.7
		weights["bollinger_bounce"] *= 0.7
	}
	for k, p := range priors {
		if p <= 0 {
			continue
		}
		if _, ok := weights[k]; ok {
			weights[k] *= p
		}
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
