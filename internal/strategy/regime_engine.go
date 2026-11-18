package strategy

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"ai-trade/internal/exchange"
	"ai-trade/internal/strategy/steering"
)

// MarketRegime is the central paper-book regime used for strategy allowlists.
// Distinct from the dual-MA Regime (trend/chop) still used as a per-strategy soft gate.
type MarketRegime int

const (
	MarketUnknown MarketRegime = iota
	MarketTrendUp
	MarketTrendDown
	MarketRanging
)

func (r MarketRegime) String() string {
	switch r {
	case MarketTrendUp:
		return "trend_up"
	case MarketTrendDown:
		return "trend_down"
	case MarketRanging:
		return "ranging"
	default:
		return "unknown"
	}
}

// ParseMarketRegime maps YAML / log tokens to MarketRegime.
func ParseMarketRegime(s string) MarketRegime {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "trend_up", "trend-up", "up":
		return MarketTrendUp
	case "trend_down", "trend-down", "down":
		return MarketTrendDown
	case "ranging", "range", "chop", "mean_revert", "mean-reversion":
		return MarketRanging
	case "trend": // directional but unsigned → treat as unknown for allowlist keying
		return MarketUnknown
	default:
		return MarketUnknown
	}
}

// EngineConfig tunes the central regime classifier + allowlists.
type EngineConfig struct {
	Enabled bool
	// RefreshSec is the recompute interval (default 60). Raw classify runs every refresh;
	// allow/deny updates only when a candidate is committed (see ConfirmRefreshes).
	RefreshSec int
	// FlattenOnFlip: when true, mismatched open positions are reduce-only closed on flip.
	// Prefer false: block new opens; exits via existing stops/TP.
	FlattenOnFlip bool

	// Blend weights (documented in YAML). Price structure vs Polymarket/news foresight.
	PriceWeight    float64 // default 0.80
	PolyNewsWeight float64 // default 0.20

	// Dual-MA / ATR / BB structure on mark (or 5m close) samples.
	FastWindow  int
	SlowWindow  int
	TrendSepBPS float64
	ChopSepBPS  float64
	ATRWindow   int
	ATRTrendMin float64
	BBPeriod    int
	// BBWidthChop: bandwidth below this → favor ranging (default 0.008 = 0.8%).
	BBWidthChop float64

	// ConfirmRefreshes: candidate must match this many consecutive refreshes before commit
	// (default 3 ≈ 3 minutes at refresh_sec=60). 1 = legacy immediate commit.
	ConfirmRefreshes int
	// ScoreEnter / ScoreExit: Schmitt thresholds on blended score (B3).
	// Enter trend when |score| >= ScoreEnter; exit to ranging when |score| <= ScoreExit.
	ScoreEnter float64 // default 0.45
	ScoreExit  float64 // default 0.25

	// Allow maps regime string → strategy name allowlist.
	// Missing / empty list → deny all opens for that regime (safe default for unknown).
	Allow map[string][]string
}

// DefaultEngineConfig returns paper defaults (60s refresh, block-new-opens, documented weights).
func DefaultEngineConfig() EngineConfig {
	trendPack := []string{
		"ma_crossover", "ema_cross", "macd_cross", "donchian_breakout",
		"range_breakout", "tick_momentum", "us_session_track", "poly_news", "supertrend",
		"short_term_reversal", "overnight_fade",
	}
	rangePack := []string{
		"mean_reversion", "rsi_reversion", "bollinger_bounce",
		"short_term_reversal", // US-open fade is time-gated; allow in chop too
		"overnight_fade",      // next-day fade; time-gated; fits mean-reversion days
	}
	return EngineConfig{
		Enabled:          true,
		RefreshSec:       60,
		FlattenOnFlip:    false,
		PriceWeight:      0.80,
		PolyNewsWeight:   0.20,
		FastWindow:       20,
		SlowWindow:       60,
		TrendSepBPS:      14,
		ChopSepBPS:       3,
		ATRWindow:        20,
		ATRTrendMin:      0.0005,
		BBPeriod:         20,
		BBWidthChop:      0.008,
		ConfirmRefreshes: 3,
		ScoreEnter:       0.45,
		ScoreExit:        0.25,
		Allow: map[string][]string{
			"trend_up":   append([]string(nil), trendPack...),
			"trend_down": append([]string(nil), trendPack...),
			"ranging":    append([]string(nil), rangePack...),
			"unknown":    {}, // warm-up / ambiguous: block new opens
		},
	}
}

func (c EngineConfig) withDefaults() EngineConfig {
	d := DefaultEngineConfig()
	if c.RefreshSec <= 0 {
		c.RefreshSec = d.RefreshSec
	}
	if c.PriceWeight < 0 {
		c.PriceWeight = d.PriceWeight
	}
	if c.PolyNewsWeight < 0 {
		c.PolyNewsWeight = d.PolyNewsWeight
	}
	if c.PriceWeight == 0 && c.PolyNewsWeight == 0 {
		c.PriceWeight = d.PriceWeight
		c.PolyNewsWeight = d.PolyNewsWeight
	}
	// Normalize weights to sum ≈ 1 when both set.
	sum := c.PriceWeight + c.PolyNewsWeight
	if sum > 0 && (c.PriceWeight > 0 || c.PolyNewsWeight > 0) {
		c.PriceWeight /= sum
		c.PolyNewsWeight /= sum
	}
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
	if c.ATRWindow == 0 {
		c.ATRWindow = d.ATRWindow
	}
	if c.ATRTrendMin <= 0 {
		c.ATRTrendMin = d.ATRTrendMin
	}
	if c.BBPeriod <= 1 {
		c.BBPeriod = d.BBPeriod
	}
	if c.BBWidthChop <= 0 {
		c.BBWidthChop = d.BBWidthChop
	}
	if c.ConfirmRefreshes <= 0 {
		c.ConfirmRefreshes = d.ConfirmRefreshes
	}
	if c.ScoreEnter <= 0 {
		c.ScoreEnter = d.ScoreEnter
	}
	if c.ScoreExit <= 0 {
		c.ScoreExit = d.ScoreExit
	}
	if c.ScoreExit >= c.ScoreEnter {
		c.ScoreExit = c.ScoreEnter * 0.55
	}
	if c.Allow == nil {
		c.Allow = d.Allow
	} else {
		// Fill missing keys from defaults so partial YAML still works.
		for k, v := range d.Allow {
			if _, ok := c.Allow[k]; !ok {
				c.Allow[k] = append([]string(nil), v...)
			}
		}
	}
	return c
}

// BiasInput is the Polymarket/news foresight lean folded into regime blend.
type BiasInput struct {
	Bias       steering.Bias
	Aligned    bool
	Conflict   bool
	NewsScore  float64
	PolyYesAvg float64
}

// Snapshot is one refresh result (logged every cycle; Flipped = committed transition only).
type Snapshot struct {
	At           time.Time
	Regime       MarketRegime // committed (drives allowlist)
	RawRegime    MarketRegime // this refresh candidate after classify+blend
	PriceRegime  MarketRegime
	Score        float64
	Bias         steering.Bias
	Allowed      []string
	Reasons      []string
	Flipped      bool // true only when committed regime changes
	Prev         MarketRegime
	Pending      MarketRegime
	ConfirmCount int
	ConfirmNeed  int
	Primary      exchange.Symbol
}

// RegimeEngine is the central classifier: mark/5m structure + poly/news blend → allowlists.
type RegimeEngine struct {
	cfg EngineConfig

	mu           sync.Mutex
	marks        map[exchange.Symbol][]float64
	closes5m     map[exchange.Symbol][]float64
	bias         BiasInput
	primary      exchange.Symbol
	last         Snapshot
	have         bool
	pending      MarketRegime
	confirmCount int

	// Realized-vol tracking for research levers (#1/#2/#5/#6).
	rvHistory     []float64
	lastRV        float64
	rvHistoryCap  int
	lastFlipAt    time.Time
	lastFlickerAt time.Time
}

// NewRegimeEngine constructs a central engine (nil-safe when disabled).
func NewRegimeEngine(cfg EngineConfig, primary exchange.Symbol) *RegimeEngine {
	cfg = cfg.withDefaults()
	if primary == "" {
		primary = "BTCUSDT"
	}
	return &RegimeEngine{
		cfg:          cfg,
		marks:        make(map[exchange.Symbol][]float64),
		closes5m:     make(map[exchange.Symbol][]float64),
		primary:      primary,
		bias:         BiasInput{Bias: steering.BiasNeutral},
		rvHistoryCap: 120,
		last: Snapshot{
			Regime:  MarketUnknown,
			Allowed: allowList(cfg, MarketUnknown),
			Primary: primary,
		},
	}
}

// SetRVHistoryCap sets how many ATR samples are kept for RV percentile (min 20).
func (e *RegimeEngine) SetRVHistoryCap(n int) {
	if e == nil {
		return
	}
	if n < 20 {
		n = 20
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.rvHistoryCap = n
}

// RVPercentile returns the percentile rank of the latest ATR among recent samples.
// ok=false when history is too short (<8 samples).
func (e *RegimeEngine) RVPercentile() (pct float64, ok bool) {
	if e == nil {
		return 0, false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.rvPercentileLocked()
}

func (e *RegimeEngine) rvPercentileLocked() (pct float64, ok bool) {
	if e.lastRV <= 0 || len(e.rvHistory) < 8 {
		return 0, false
	}
	below := 0
	for _, v := range e.rvHistory {
		if v <= e.lastRV {
			below++
		}
	}
	return float64(below) / float64(len(e.rvHistory)), true
}

// LastFlipAt returns when the committed regime last flipped (zero if never).
func (e *RegimeEngine) LastFlipAt() time.Time {
	if e == nil {
		return time.Time{}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.lastFlipAt
}

// LastFlickerAt returns when raw!=committed was last observed (zero if never).
func (e *RegimeEngine) LastFlickerAt() time.Time {
	if e == nil {
		return time.Time{}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.lastFlickerAt
}

// LastRV returns the most recent ATR fraction sample (0 if none).
func (e *RegimeEngine) LastRV() float64 {
	if e == nil {
		return 0
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.lastRV
}

// Enabled reports whether gating is active.
func (e *RegimeEngine) Enabled() bool {
	return e != nil && e.cfg.Enabled
}

// RefreshInterval returns the recompute cadence.
func (e *RegimeEngine) RefreshInterval() time.Duration {
	if e == nil {
		return time.Minute
	}
	sec := e.cfg.RefreshSec
	if sec <= 0 {
		sec = 60
	}
	return time.Duration(sec) * time.Second
}

// FlattenOnFlip reports whether mismatched positions should be flattened on regime change.
func (e *RegimeEngine) FlattenOnFlip() bool {
	return e != nil && e.cfg.FlattenOnFlip
}

// ConfirmRefreshes returns the consecutive-match window before commit.
func (e *RegimeEngine) ConfirmRefreshes() int {
	if e == nil {
		return 3
	}
	n := e.cfg.ConfirmRefreshes
	if n <= 0 {
		return 3
	}
	return n
}

// ScoreEnter returns the Schmitt enter threshold.
func (e *RegimeEngine) ScoreEnter() float64 {
	if e == nil {
		return 0.45
	}
	return e.cfg.ScoreEnter
}

// ScoreExit returns the Schmitt exit threshold.
func (e *RegimeEngine) ScoreExit() float64 {
	if e == nil {
		return 0.25
	}
	return e.cfg.ScoreExit
}

// PriceWeight / PolyNewsWeight expose blend weights for banners.
func (e *RegimeEngine) PriceWeight() float64 {
	if e == nil {
		return 0.80
	}
	return e.cfg.PriceWeight
}

func (e *RegimeEngine) PolyNewsWeight() float64 {
	if e == nil {
		return 0.20
	}
	return e.cfg.PolyNewsWeight
}

// ObserveMark appends a mark sample (called continuously; classification runs on Refresh).
func (e *RegimeEngine) ObserveMark(symbol exchange.Symbol, px float64) {
	if e == nil || !e.cfg.Enabled || px <= 0 || symbol == "" {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	hist := append(e.marks[symbol], px)
	capN := e.cfg.SlowWindow * 4
	if len(hist) > capN {
		hist = hist[len(hist)-capN:]
	}
	e.marks[symbol] = hist
}

// Observe5mClose appends a sealed 5m close for BB/EMA structure (optional foresight layer).
func (e *RegimeEngine) Observe5mClose(symbol exchange.Symbol, closePx float64) {
	if e == nil || !e.cfg.Enabled || closePx <= 0 || symbol == "" {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	hist := append(e.closes5m[symbol], closePx)
	capN := e.cfg.SlowWindow * 3
	if len(hist) > capN {
		hist = hist[len(hist)-capN:]
	}
	e.closes5m[symbol] = hist
}

// SetBias stores the latest Polymarket/news steering lean (applied on next Refresh).
func (e *RegimeEngine) SetBias(b BiasInput) {
	if e == nil || !e.cfg.Enabled {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if b.Bias == "" {
		b.Bias = steering.BiasNeutral
	}
	e.bias = b
}

// Latest returns the last Snapshot (ok=false before first Refresh).
func (e *RegimeEngine) Latest() (Snapshot, bool) {
	if e == nil {
		return Snapshot{}, false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.last, e.have
}

// CurrentRegime returns the last classified regime (Unknown if never refreshed).
func (e *RegimeEngine) CurrentRegime() MarketRegime {
	snap, ok := e.Latest()
	if !ok {
		return MarketUnknown
	}
	return snap.Regime
}

// AllowOpen reports whether strategy id may open in the current regime.
// When engine disabled → always allow. Unknown warm-up uses allow["unknown"].
func (e *RegimeEngine) AllowOpen(strategyID string) (ok bool, regime MarketRegime) {
	if e == nil || !e.cfg.Enabled {
		return true, MarketUnknown
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	reg := e.last.Regime
	if !e.have {
		reg = MarketUnknown
	}
	return allowedLocked(e.cfg, reg, strategyID), reg
}

// ActiveStrategies returns a stable sorted allowlist for the current regime.
func (e *RegimeEngine) ActiveStrategies() []string {
	if e == nil || !e.cfg.Enabled {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	out := append([]string(nil), e.last.Allowed...)
	sort.Strings(out)
	return out
}

// Refresh recomputes a raw candidate every cycle; allowlists update only on commit
// (candidate must match ConfirmRefreshes consecutive refreshes, except bootstrap).
func (e *RegimeEngine) Refresh(now time.Time) Snapshot {
	if e == nil {
		return Snapshot{}
	}
	if now.IsZero() {
		now = time.Now()
	}
	e.mu.Lock()
	defer e.mu.Unlock()

	cfg := e.cfg
	primary := e.primary
	hist := e.marks[primary]
	// Prefer 5m closes when BB-warm (chart lookback may be < SlowWindow, e.g. 48 < 60).
	use5m := false
	if closes := e.closes5m[primary]; len(closes) >= cfg.BBPeriod {
		if len(closes) >= cfg.SlowWindow || len(closes) >= len(hist) {
			hist = closes
			use5m = true
		}
	}

	prev := e.last.Regime
	priceReg, priceScore, priceReasons := classifyPrice(hist, cfg, prev)
	bias := e.bias
	biasScore, biasReasons := biasScoreOf(bias)
	score := cfg.PriceWeight*priceScore + cfg.PolyNewsWeight*biasScore

	raw := blendRegime(priceReg, score, cfg, bias, prev)
	reasons := append([]string{}, priceReasons...)
	reasons = append(reasons, biasReasons...)
	if use5m {
		reasons = append(reasons, "structure=5m")
	} else {
		reasons = append(reasons, "structure=marks")
	}
	reasons = append(reasons, fmt.Sprintf("weights price=%.2f poly_news=%.2f score=%.3f enter=%.2f exit=%.2f",
		cfg.PriceWeight, cfg.PolyNewsWeight, score, cfg.ScoreEnter, cfg.ScoreExit))

	committed, pending, confirmCount, flipped := e.commitCandidate(raw, prev)
	reasons = append(reasons, fmt.Sprintf("raw=%s pending=%s confirm=%d/%d",
		raw.String(), pending.String(), confirmCount, cfg.ConfirmRefreshes))
	if flipped {
		reasons = append(reasons, fmt.Sprintf("commit flip %s→%s", prev.String(), committed.String()))
	} else if raw != committed {
		reasons = append(reasons, "flicker ignored (await confirm)")
	}

	allowed := allowList(cfg, committed)
	snap := Snapshot{
		At:           now,
		Regime:       committed,
		RawRegime:    raw,
		PriceRegime:  priceReg,
		Score:        score,
		Bias:         bias.Bias,
		Allowed:      allowed,
		Reasons:      reasons,
		Flipped:      flipped,
		Prev:         prev,
		Pending:      pending,
		ConfirmCount: confirmCount,
		ConfirmNeed:  cfg.ConfirmRefreshes,
		Primary:      primary,
	}
	e.last = snap
	e.have = true
	e.pending = pending
	e.confirmCount = confirmCount

	// Track realized vol (ATR frac) + flip/flicker timestamps for research gates.
	atrN := cfg.ATRWindow
	if atrN <= 0 {
		atrN = 20
	}
	if atr := atrFrac(hist, atrN); atr > 0 {
		e.lastRV = atr
		e.rvHistory = append(e.rvHistory, atr)
		capN := e.rvHistoryCap
		if capN < 20 {
			capN = 120
		}
		if len(e.rvHistory) > capN {
			e.rvHistory = e.rvHistory[len(e.rvHistory)-capN:]
		}
		if pct, ok := e.rvPercentileLocked(); ok {
			reasons = append(reasons, fmt.Sprintf("rv_pct=%.2f atr=%.5f", pct, atr))
			snap.Reasons = reasons
			e.last = snap
		}
	}
	if flipped {
		e.lastFlipAt = now
	}
	if raw != committed {
		e.lastFlickerAt = now
	}
	return snap
}

// commitCandidate applies the confirmation window. Bootstrap (!have or committed unknown)
// commits the first non-stale candidate immediately so allowlists can leave warm-up.
func (e *RegimeEngine) commitCandidate(raw, prev MarketRegime) (committed, pending MarketRegime, confirmCount int, flipped bool) {
	need := e.cfg.ConfirmRefreshes
	if need <= 0 {
		need = 3
	}
	committed = prev
	pending = e.pending
	confirmCount = e.confirmCount

	bootstrap := !e.have || prev == MarketUnknown
	if bootstrap {
		committed = raw
		pending = raw
		confirmCount = 0
		flipped = e.have && prev != committed
		return committed, pending, confirmCount, flipped
	}
	if raw == committed {
		// Stable: clear pending streak.
		pending = raw
		confirmCount = 0
		return committed, pending, confirmCount, false
	}
	if raw == pending {
		confirmCount++
	} else {
		// Interrupt: new candidate resets counter.
		pending = raw
		confirmCount = 1
	}
	if confirmCount >= need {
		committed = raw
		flipped = committed != prev
		pending = raw
		confirmCount = 0
	}
	return committed, pending, confirmCount, flipped
}

func classifyPrice(hist []float64, cfg EngineConfig, prev MarketRegime) (MarketRegime, float64, []string) {
	reasons := []string{}
	fastN := cfg.FastWindow
	slowN := cfg.SlowWindow
	minNeed := cfg.BBPeriod
	if minNeed < fastN*2 {
		minNeed = fastN * 2
	}
	if len(hist) < minNeed {
		reasons = append(reasons, fmt.Sprintf("warmup samples=%d need=%d", len(hist), minNeed))
		return MarketUnknown, 0, reasons
	}
	// Degrade slow window when chart lookback < configured SlowWindow (still keep fast < slow).
	if len(hist) < slowN {
		slowN = len(hist)
		if fastN >= slowN {
			fastN = slowN / 3
			if fastN < 3 {
				fastN = 3
			}
		}
		reasons = append(reasons, fmt.Sprintf("degraded windows fast=%d slow=%d", fastN, slowN))
	}
	fast := sma(hist, fastN)
	slow := sma(hist, slowN)
	mid := (fast + slow) / 2
	if mid <= 0 {
		return MarketUnknown, 0, []string{"mid<=0"}
	}
	sepBPS := (fast - slow) / mid * 10000 // signed
	absSep := math.Abs(sepBPS)
	px := hist[len(hist)-1]
	pxVsSlowBPS := 0.0
	if slow > 0 {
		pxVsSlowBPS = (px - slow) / slow * 10000
	}

	atrBoost := false
	atrN := cfg.ATRWindow
	if atrN > len(hist)-1 {
		atrN = len(hist) - 1
	}
	if atrN >= 2 && len(hist) >= atrN+1 {
		atr := atrFrac(hist, atrN)
		if atr >= cfg.ATRTrendMin {
			atrBoost = true
		}
		reasons = append(reasons, fmt.Sprintf("atr=%.5f", atr))
	}

	bbWidth := 0.0
	bbN := cfg.BBPeriod
	if bbN > len(hist) {
		bbN = len(hist)
	}
	if bbN >= 2 {
		_, _, _, bw := bollingerLast(hist, bbN, 2)
		bbWidth = bw
		reasons = append(reasons, fmt.Sprintf("bb_width=%.4f", bbWidth))
	}

	reasons = append(reasons, fmt.Sprintf("ema_sep_bps=%+.1f px_vs_slow=%+.1f", sepBPS, pxVsSlowBPS))

	// Narrow BB → ranging bias even if mild sep.
	if bbWidth > 0 && bbWidth <= cfg.BBWidthChop && absSep < cfg.TrendSepBPS {
		reasons = append(reasons, "bb narrow → ranging")
		return MarketRanging, clampScore(sepBPS/cfg.TrendSepBPS*0.3), reasons
	}

	strongTrend := absSep >= cfg.TrendSepBPS || math.Abs(pxVsSlowBPS) >= cfg.TrendSepBPS*1.5
	if strongTrend || (absSep >= cfg.ChopSepBPS && atrBoost) {
		if sepBPS >= 0 && pxVsSlowBPS >= 0 {
			reasons = append(reasons, "price trend_up")
			return MarketTrendUp, clampScore(1.0 + absSep/cfg.TrendSepBPS*0.25), reasons
		}
		if sepBPS <= 0 && pxVsSlowBPS <= 0 {
			reasons = append(reasons, "price trend_down")
			return MarketTrendDown, clampScore(-1.0 - absSep/cfg.TrendSepBPS*0.25), reasons
		}
		// Mixed sign: direction from larger signal.
		if sepBPS+pxVsSlowBPS >= 0 {
			reasons = append(reasons, "price trend_up (mixed)")
			return MarketTrendUp, clampScore(0.8), reasons
		}
		reasons = append(reasons, "price trend_down (mixed)")
		return MarketTrendDown, clampScore(-0.8), reasons
	}
	if absSep <= cfg.ChopSepBPS && math.Abs(pxVsSlowBPS) <= cfg.ChopSepBPS*1.25 {
		reasons = append(reasons, "price ranging")
		return MarketRanging, clampScore(sepBPS / math.Max(cfg.TrendSepBPS, 1) * 0.2), reasons
	}
	// Dead zone: keep previous (port soft RegimeTracker hysteresis). First/unknown → ranging.
	score := clampScore(sepBPS / math.Max(cfg.TrendSepBPS, 1) * 0.4)
	switch prev {
	case MarketTrendUp, MarketTrendDown, MarketRanging:
		reasons = append(reasons, fmt.Sprintf("price dead-zone → keep %s", prev.String()))
		return prev, score, reasons
	default:
		reasons = append(reasons, "price dead-zone → ranging (no prev)")
		return MarketRanging, score, reasons
	}
}

func biasScoreOf(b BiasInput) (float64, []string) {
	reasons := []string{}
	if b.Conflict {
		reasons = append(reasons, "poly/news conflict → ranging pull")
		return 0, reasons
	}
	switch b.Bias {
	case steering.BiasLong:
		s := 0.7
		if b.Aligned {
			s = 1.0
			reasons = append(reasons, "poly/news aligned long")
		} else {
			reasons = append(reasons, "poly/news lean long")
		}
		if b.NewsScore != 0 {
			s += math.Min(math.Abs(b.NewsScore), 1) * 0.15
		}
		if b.PolyYesAvg > 0.5 {
			s += (b.PolyYesAvg - 0.5) * 0.4
		}
		return clampScore(s), reasons
	case steering.BiasShort:
		s := -0.7
		if b.Aligned {
			s = -1.0
			reasons = append(reasons, "poly/news aligned short")
		} else {
			reasons = append(reasons, "poly/news lean short")
		}
		if b.NewsScore != 0 {
			s -= math.Min(math.Abs(b.NewsScore), 1) * 0.15
		}
		if b.PolyYesAvg > 0 && b.PolyYesAvg < 0.5 {
			s -= (0.5 - b.PolyYesAvg) * 0.4
		}
		return clampScore(s), reasons
	default:
		reasons = append(reasons, "poly/news neutral → ranging pull")
		return 0, reasons
	}
}

func blendRegime(priceReg MarketRegime, score float64, cfg EngineConfig, bias BiasInput, committed MarketRegime) MarketRegime {
	enter := cfg.ScoreEnter
	exit := cfg.ScoreExit
	if enter <= 0 {
		enter = 0.45
	}
	if exit <= 0 {
		exit = 0.25
	}
	if priceReg == MarketUnknown {
		// Not warm: only promote to trend if poly/news strongly aligned; else stay unknown.
		if bias.Aligned && !bias.Conflict {
			if bias.Bias == steering.BiasLong && score >= enter {
				return MarketTrendUp
			}
			if bias.Bias == steering.BiasShort && score <= -enter {
				return MarketTrendDown
			}
		}
		return MarketUnknown
	}

	abs := math.Abs(score)
	inTrend := committed == MarketTrendUp || committed == MarketTrendDown

	// Schmitt on blended score (B3): enter |s|>=H, exit to ranging |s|<=L; mid band keeps committed.
	schmitt := func() MarketRegime {
		switch {
		case score >= enter:
			return MarketTrendUp
		case score <= -enter:
			return MarketTrendDown
		case inTrend && abs > exit:
			return committed // hysteresis band
		case inTrend && abs <= exit:
			return MarketRanging
		case priceReg == MarketTrendUp || priceReg == MarketTrendDown:
			// Price directional but score below enter: only keep if already committed that way.
			if priceReg == committed {
				return committed
			}
			return MarketRanging
		default:
			return MarketRanging
		}
	}

	// Conflict / flat external: still apply Schmitt, but pull toward ranging when weak.
	if bias.Conflict || bias.Bias == steering.BiasNeutral || bias.Bias == "" {
		if priceReg == MarketRanging && (!inTrend || abs <= exit) {
			return MarketRanging
		}
		return schmitt()
	}
	return schmitt()
}

func allowList(cfg EngineConfig, reg MarketRegime) []string {
	key := reg.String()
	raw := cfg.Allow[key]
	out := make([]string, 0, len(raw))
	seen := map[string]bool{}
	for _, n := range raw {
		n = strings.ToLower(strings.TrimSpace(n))
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func allowedLocked(cfg EngineConfig, reg MarketRegime, strategyID string) bool {
	id := strings.ToLower(strings.TrimSpace(strategyID))
	for _, n := range allowList(cfg, reg) {
		if n == id {
			return true
		}
	}
	return false
}

func clampScore(x float64) float64 {
	if x > 1.5 {
		return 1.5
	}
	if x < -1.5 {
		return -1.5
	}
	return x
}

// FormatAllowed joins allowlist for logs.
func FormatAllowed(ids []string) string {
	if len(ids) == 0 {
		return "(none)"
	}
	return strings.Join(ids, ",")
}
