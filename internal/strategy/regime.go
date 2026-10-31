package strategy

import (
	"math"
	"sync"

	"ai-trade/internal/exchange"
)

// Regime classifies short-horizon market state for strategy gating.
// Dual-MA separation is a practical proxy for trend vs chop (ADX/ATR literature
// uses similar hysteresis; we avoid full Wilder ADX on mark samples).
type Regime int

const (
	RegimeUnknown Regime = iota
	RegimeTrend
	RegimeChop
)

func (r Regime) String() string {
	switch r {
	case RegimeTrend:
		return "trend"
	case RegimeChop:
		return "chop"
	default:
		return "unknown"
	}
}

// RegimeConfig tunes dual-MA regime detection on mark samples.
type RegimeConfig struct {
	FastWindow   int     // default 20
	SlowWindow   int     // default 60
	TrendSepBPS  float64 // |fast-slow|/mid above → trend (default 8)
	ChopSepBPS   float64 // |fast-slow|/mid below → chop (default 4); dead zone between
	ATRWindow    int     // return-std window; 0 disables ATR boost (default 20)
	ATRTrendMin  float64 // ATR% of price above this reinforces trend (default 0.0004 = 4 bps)
}

// DefaultRegimeConfig returns conservative paper defaults.
// 11-01 tighten: wider trend threshold + narrower chop band so MR skips mild trends
// and momentum/breakout skips mild chop (cut regime-mismatch fee bleed).
func DefaultRegimeConfig() RegimeConfig {
	return RegimeConfig{
		FastWindow:  20,
		SlowWindow:  60,
		TrendSepBPS: 12,
		ChopSepBPS:  3,
		ATRWindow:   20,
		ATRTrendMin: 0.0005,
	}
}

func (c RegimeConfig) withDefaults() RegimeConfig {
	d := DefaultRegimeConfig()
	if c.FastWindow <= 1 {
		c.FastWindow = d.FastWindow
	}
	if c.SlowWindow <= c.FastWindow {
		c.SlowWindow = c.FastWindow + 20
	}
	if c.TrendSepBPS <= 0 {
		c.TrendSepBPS = d.TrendSepBPS
	}
	if c.ChopSepBPS <= 0 {
		c.ChopSepBPS = d.ChopSepBPS
	}
	if c.ChopSepBPS >= c.TrendSepBPS {
		c.ChopSepBPS = c.TrendSepBPS * 0.5
	}
	if c.ATRWindow < 0 {
		c.ATRWindow = 0
	}
	if c.ATRTrendMin < 0 {
		c.ATRTrendMin = d.ATRTrendMin
	}
	return c
}

// RegimeTracker maintains per-symbol dual-MA regime with hysteresis.
type RegimeTracker struct {
	cfg RegimeConfig

	mu     sync.Mutex
	marks  map[exchange.Symbol][]float64
	last   map[exchange.Symbol]Regime
}

// NewRegimeTracker constructs a tracker.
func NewRegimeTracker(cfg RegimeConfig) *RegimeTracker {
	return &RegimeTracker{
		cfg:   cfg.withDefaults(),
		marks: make(map[exchange.Symbol][]float64),
		last:  make(map[exchange.Symbol]Regime),
	}
}

// ObserveMark updates history and returns the current regime.
func (t *RegimeTracker) ObserveMark(symbol exchange.Symbol, px float64) Regime {
	if t == nil || px <= 0 {
		return RegimeUnknown
	}
	t.mu.Lock()
	defer t.mu.Unlock()

	cfg := t.cfg
	hist := append(t.marks[symbol], px)
	capN := cfg.SlowWindow * 3
	if len(hist) > capN {
		hist = hist[len(hist)-capN:]
	}
	t.marks[symbol] = hist
	if len(hist) < cfg.SlowWindow {
		return RegimeUnknown
	}

	fast := sma(hist, cfg.FastWindow)
	slow := sma(hist, cfg.SlowWindow)
	mid := (fast + slow) / 2
	if mid <= 0 {
		return RegimeUnknown
	}
	sepBPS := math.Abs(fast-slow) / mid * 10000
	// Coinquant-style: price stretched vs slow MA also marks trend (ADX>25 proxy).
	pxVsSlowBPS := 0.0
	if slow > 0 {
		pxVsSlowBPS = math.Abs(px-slow) / slow * 10000
	}

	// Optional ATR% from recent log-returns stdev.
	atrBoost := false
	if cfg.ATRWindow >= 2 && len(hist) >= cfg.ATRWindow+1 {
		atr := atrFrac(hist, cfg.ATRWindow)
		if atr >= cfg.ATRTrendMin {
			atrBoost = true
		}
	}

	prev := t.last[symbol]
	reg := prev
	strongTrend := sepBPS >= cfg.TrendSepBPS || pxVsSlowBPS >= cfg.TrendSepBPS*1.5
	switch {
	case strongTrend || (sepBPS >= cfg.ChopSepBPS && atrBoost && prev == RegimeTrend):
		reg = RegimeTrend
	case sepBPS <= cfg.ChopSepBPS && pxVsSlowBPS <= cfg.ChopSepBPS*1.25:
		reg = RegimeChop
	case prev == RegimeUnknown:
		// First classification: prefer chop when ambiguous (cut fee bleed).
		if sepBPS >= (cfg.TrendSepBPS+cfg.ChopSepBPS)/2 || pxVsSlowBPS >= cfg.TrendSepBPS {
			reg = RegimeTrend
		} else {
			reg = RegimeChop
		}
	default:
		// Dead zone: keep previous (hysteresis).
		reg = prev
	}
	t.last[symbol] = reg
	return reg
}

// Current returns the last known regime without updating.
func (t *RegimeTracker) Current(symbol exchange.Symbol) Regime {
	if t == nil {
		return RegimeUnknown
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.last[symbol]
}

// SeedMarks injects mark history for tests.
func (t *RegimeTracker) SeedMarks(symbol exchange.Symbol, marks []float64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.marks[symbol] = append([]float64(nil), marks...)
	t.last[symbol] = RegimeUnknown
}

func atrFrac(hist []float64, n int) float64 {
	if n < 2 || len(hist) < n+1 {
		return 0
	}
	window := hist[len(hist)-n-1:]
	rets := make([]float64, 0, n)
	for i := 1; i < len(window); i++ {
		if window[i-1] <= 0 {
			continue
		}
		rets = append(rets, (window[i]-window[i-1])/window[i-1])
	}
	if len(rets) < 2 {
		return 0
	}
	mean := 0.0
	for _, r := range rets {
		mean += r
	}
	mean /= float64(len(rets))
	var sumSq float64
	for _, r := range rets {
		d := r - mean
		sumSq += d * d
	}
	return math.Sqrt(sumSq / float64(len(rets)))
}
