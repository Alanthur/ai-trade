package gex

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"ai-trade/internal/strategy"
)

// USConfig tunes US-index GEX regime gating (isolated from crypto news blend).
type USConfig struct {
	Enabled bool
	// Provider: cboe (default, free delayed, no key). yahoo reserved / unused unless added later.
	Provider string
	Symbols  []string // ETF proxies e.g. SPY, QQQ
	MaxDTE   int      // nearest ~1 week (default 7)
	PollSec  int
	PersistDir string

	// SpotGamma thresholds on net GEX (USD per 1% move). Default 0 → any positive/negative.
	PositiveThreshold float64
	NegativeThreshold float64

	ConfirmRefreshes int

	// FlipBandPct is half-band width as % of spot around gamma flip (default 0.20).
	// Regime does not flip while spot is inside [flip−band, flip+band].
	FlipBandPct float64
	// FlipBandPoints absolute half-band; when > 0 overrides FlipBandPct.
	FlipBandPoints float64
	// PersistRegime restores last committed US regime across restarts (default true).
	PersistRegime bool

	// Fallback: price_structure (default) — US marks only, NO news/poly.
	// unknown = deny US opens when GEX missing.
	Fallback string

	Allow map[string][]string
}

// DefaultUSConfig returns paper defaults for GEX US gating.
func DefaultUSConfig() USConfig {
	trendPack := []string{
		"ma_crossover", "ema_cross", "macd_cross", "donchian_breakout",
		"range_breakout", "supertrend",
		"short_term_reversal", "overnight_fade", "macro_event_scalp",
	}
	rangePack := []string{
		"mean_reversion", "rsi_reversion", "bollinger_bounce",
		"short_term_reversal", "overnight_fade", "macro_event_scalp",
	}
	return USConfig{
		Enabled:             true,
		Provider:            "cboe",
		Symbols:             []string{"SPY", "QQQ"},
		MaxDTE:              7,
		PollSec:             300,
		PersistDir:          "data/gex",
		PositiveThreshold:   0,
		NegativeThreshold:   0,
		ConfirmRefreshes:    2,
		FlipBandPct:         0.20,
		FlipBandPoints:      0,
		PersistRegime:       true,
		Fallback:            "price_structure",
		Allow: map[string][]string{
			"trend_up":   append([]string(nil), trendPack...),
			"trend_down": append([]string(nil), trendPack...),
			"trend":      append([]string(nil), trendPack...),
			"ranging":    append([]string(nil), rangePack...),
			"unknown":    {},
		},
	}
}

func (c USConfig) withDefaults() USConfig {
	d := DefaultUSConfig()
	if c.Provider == "" {
		c.Provider = d.Provider
	}
	if len(c.Symbols) == 0 {
		c.Symbols = append([]string(nil), d.Symbols...)
	}
	if c.MaxDTE <= 0 {
		c.MaxDTE = d.MaxDTE
	}
	if c.PollSec <= 0 {
		c.PollSec = d.PollSec
	}
	if c.PersistDir == "" {
		c.PersistDir = d.PersistDir
	}
	if c.ConfirmRefreshes <= 0 {
		c.ConfirmRefreshes = d.ConfirmRefreshes
	}
	if c.FlipBandPct < 0 {
		c.FlipBandPct = d.FlipBandPct
	}
	// FlipBandPct == 0 with FlipBandPoints == 0 → use default pct (still allow intentional 0 via negative? no — 0 means default).
	if c.FlipBandPct == 0 && c.FlipBandPoints == 0 {
		c.FlipBandPct = d.FlipBandPct
	}
	if c.Fallback == "" {
		c.Fallback = d.Fallback
	}
	if c.Allow == nil {
		c.Allow = d.Allow
	} else {
		for k, v := range d.Allow {
			if _, ok := c.Allow[k]; !ok {
				c.Allow[k] = append([]string(nil), v...)
			}
		}
	}
	return c
}

// USGate drives US-index open allowlists from dealer GEX (news-free).
type USGate struct {
	cfg    USConfig
	client *CBOEClient

	mu            sync.Mutex
	lastSnap      Snapshot
	haveSnap      bool
	regime        strategy.MarketRegime // committed
	raw           strategy.MarketRegime
	pending       strategy.MarketRegime
	confirmCount  int
	have          bool
	lastFlipAt    time.Time
	lastErr       string
	priceFallback strategy.MarketRegime // set by daemon from US marks (no news)
	restored      bool
}

// NewUSGate constructs a GEX-backed US regime gate.
func NewUSGate(cfg USConfig) *USGate {
	cfg = cfg.withDefaults()
	g := &USGate{
		cfg:    cfg,
		client: NewCBOEClient(),
		regime: strategy.MarketUnknown,
		raw:    strategy.MarketUnknown,
	}
	if cfg.PersistRegime && cfg.PersistDir != "" {
		if st, ok := LoadRegimeState(cfg.PersistDir); ok {
			reg := parsePersistedRegime(st.Regime)
			if reg != strategy.MarketUnknown {
				g.regime = reg
				g.pending = reg
				g.have = true
				g.restored = true
				if !st.At.IsZero() {
					g.lastFlipAt = st.At
				}
			}
		}
	}
	return g
}

// Enabled reports whether US GEX gating is active.
func (g *USGate) Enabled() bool {
	return g != nil && g.cfg.Enabled
}

// PollInterval returns the refresh cadence.
func (g *USGate) PollInterval() time.Duration {
	if g == nil {
		return 5 * time.Minute
	}
	sec := g.cfg.PollSec
	if sec <= 0 {
		sec = 300
	}
	return time.Duration(sec) * time.Second
}

// PersistDir returns snapshot directory.
func (g *USGate) PersistDir() string {
	if g == nil {
		return "data/gex"
	}
	return g.cfg.PersistDir
}

// FlipBandPct returns configured pct half-band (0 if points override).
func (g *USGate) FlipBandPct() float64 {
	if g == nil {
		return 0.20
	}
	return g.cfg.FlipBandPct
}

// FlipBandPoints returns absolute half-band override.
func (g *USGate) FlipBandPoints() float64 {
	if g == nil {
		return 0
	}
	return g.cfg.FlipBandPoints
}

// SetPriceFallback stores a news-free US price-structure regime for fail-closed fallback.
func (g *USGate) SetPriceFallback(reg strategy.MarketRegime) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.priceFallback = reg
}

// LatestSnapshot returns the last GEX aggregation.
func (g *USGate) LatestSnapshot() (Snapshot, bool) {
	if g == nil {
		return Snapshot{}, false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.lastSnap, g.haveSnap
}

// CurrentRegime returns the committed US regime.
func (g *USGate) CurrentRegime() strategy.MarketRegime {
	if g == nil || !g.cfg.Enabled {
		return strategy.MarketUnknown
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.have {
		return strategy.MarketUnknown
	}
	return g.regime
}

// LastFlipAt returns last committed US regime flip time.
func (g *USGate) LastFlipAt() time.Time {
	if g == nil {
		return time.Time{}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.lastFlipAt
}

// AllowOpen reports whether strategy may open under the US GEX/price regime.
func (g *USGate) AllowOpen(strategyID string) (bool, strategy.MarketRegime) {
	if g == nil || !g.cfg.Enabled {
		return true, strategy.MarketUnknown
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	reg := g.regime
	if !g.have {
		reg = strategy.MarketUnknown
	}
	return allowed(g.cfg.Allow, reg, strategyID), reg
}

// Refresh fetches CBOE chains, aggregates ~1w GEX, commits regime with flip-band + confirm hysteresis.
func (g *USGate) Refresh(ctx context.Context, now time.Time) Snapshot {
	if g == nil || !g.cfg.Enabled {
		return Snapshot{}
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	provider := strings.ToLower(strings.TrimSpace(g.cfg.Provider))
	if provider == "" {
		provider = "cboe"
	}

	parts := make([]SymbolGEX, 0, len(g.cfg.Symbols))
	notes := []string{}
	var fetchErr string
	for _, sym := range g.cfg.Symbols {
		chain, err := g.client.FetchChain(ctx, sym)
		if err != nil {
			fetchErr = err.Error()
			notes = append(notes, fmt.Sprintf("%s fetch_err=%v", sym, err))
			continue
		}
		asOf := chain.AsOf
		if asOf.IsZero() {
			asOf = now
		}
		part := AggregateSymbol(sym, chain.Spot, chain.Contracts, g.cfg.MaxDTE, asOf)
		parts = append(parts, part)
		flipNote := "flip=n/a"
		if part.FlipOK {
			flipNote = fmt.Sprintf("flip=%.2f dist_pct=%+.3f", part.Flip, part.DistToFlipPct)
		}
		notes = append(notes, fmt.Sprintf("%s spot=%.2f contracts=%d net_bn=%+.3f %s exps=%s",
			sym, part.Spot, part.Contracts, part.NetGEXBn, flipNote, strings.Join(part.Expiries, ",")))
	}

	snap := BuildSnapshot(provider, parts, g.cfg.PositiveThreshold, g.cfg.NegativeThreshold, now)
	snap.SourceNotes = notes
	if fetchErr != "" && !snap.OK {
		snap.Err = fetchErr
	}

	netRaw := hintToRegime(snap.RegimeHint)
	g.mu.Lock()
	committedPrev := g.regime
	havePrev := g.have
	fb := g.priceFallback
	fallbackMode := g.cfg.Fallback
	g.mu.Unlock()

	bandHalf := BandHalfWidthAbs(snap.Spot, g.cfg.FlipBandPct, g.cfg.FlipBandPoints)
	snap.BandHalfWidth = bandHalf

	raw, inBand, bandHold := regimeFromFlip(snap.Spot, snap.Flip, bandHalf, snap.FlipOK, committedPrev, netRaw)
	snap.InFlipBand = inBand
	snap.BandHold = bandHold

	if !snap.OK || raw == strategy.MarketUnknown {
		// Fail closed to prior US price structure — NEVER news/poly.
		if strings.EqualFold(fallbackMode, "price_structure") && fb != strategy.MarketUnknown {
			raw = fb
			snap.RegimeHint = fb.String()
			snap.SourceNotes = append(snap.SourceNotes, "fallback=price_structure (no news)")
			snap.OK = true
			snap.Err = ""
		} else {
			raw = strategy.MarketUnknown
			snap.SourceNotes = append(snap.SourceNotes, "fallback=unknown (fail closed)")
		}
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	prev := g.regime
	committed, pending, confirm, flipped := commitCandidate(raw, prev, g.pending, g.confirmCount, g.confirmNeed(), g.have)
	g.regime = committed
	g.raw = raw
	g.pending = pending
	g.confirmCount = confirm
	g.have = true
	snap.RawRegime = raw.String()
	snap.CommittedRegime = committed.String()
	snap.PendingRegime = pending.String()
	snap.ConfirmCount = confirm
	snap.ConfirmNeed = g.confirmNeed()
	g.lastSnap = snap
	g.haveSnap = true
	g.lastErr = snap.Err
	if flipped {
		g.lastFlipAt = now
	}
	flipStr := "n/a"
	if snap.FlipOK {
		flipStr = fmt.Sprintf("%.2f", snap.Flip)
	}
	snap.SourceNotes = append(snap.SourceNotes, fmt.Sprintf(
		"us_regime raw=%s committed=%s pending=%s confirm=%d/%d flipped=%v restored=%v net_bn=%+.3f sign=%d flip=%s spot=%.2f dist_pct=%+.3f band=%.2f in_band=%v band_hold=%v",
		raw.String(), committed.String(), pending.String(), confirm, g.confirmNeed(), flipped, g.restored && !havePrev,
		snap.NetGEXBn, snap.Sign, flipStr, snap.Spot, snap.DistToFlipPct, bandHalf, inBand, bandHold))
	g.lastSnap = snap
	g.restored = false // only annotate first refresh after restore

	if g.cfg.PersistRegime && g.cfg.PersistDir != "" && committed != strategy.MarketUnknown {
		_ = PersistRegimeState(g.cfg.PersistDir, RegimeState{
			Regime:          committed.String(),
			At:              now,
			Flip:            snap.Flip,
			FlipOK:          snap.FlipOK,
			Spot:            snap.Spot,
			DistToFlipPct:   snap.DistToFlipPct,
			BandHalfWidth:   bandHalf,
			PrimarySymbol:   snap.PrimarySymbol,
			NetGEXBn:        snap.NetGEXBn,
		})
	}
	return snap
}

func (g *USGate) confirmNeed() int {
	n := g.cfg.ConfirmRefreshes
	if n <= 0 {
		return 2
	}
	return n
}

// regimeFromFlip: SpotGamma — spot above flip → ranging; below → trend.
// Dead-zone band keeps committed regime while spot oscillates near flip (like score_enter/exit).
func regimeFromFlip(spot, flip, bandHalf float64, flipOK bool, committed, netHint strategy.MarketRegime) (raw strategy.MarketRegime, inBand, bandHold bool) {
	if !flipOK || flip <= 0 || spot <= 0 {
		return netHint, false, false
	}
	lo := flip - bandHalf
	hi := flip + bandHalf
	inBand = spot >= lo && spot <= hi

	switch {
	case spot > hi:
		return strategy.MarketRanging, inBand, false
	case spot < lo:
		// GEX gives vol regime not direction; trend_up allowlist key (same pack as trend_down).
		return strategy.MarketTrendUp, inBand, false
	default:
		if committed == strategy.MarketRanging || committed == strategy.MarketTrendUp || committed == strategy.MarketTrendDown {
			return committed, inBand, true
		}
		if spot >= flip {
			return strategy.MarketRanging, inBand, false
		}
		return strategy.MarketTrendUp, inBand, false
	}
}

func hintToRegime(hint string) strategy.MarketRegime {
	switch strings.ToLower(strings.TrimSpace(hint)) {
	case "ranging", "range", "mean_reversion":
		return strategy.MarketRanging
	case "trend", "trend_up", "trend_down", "directional":
		// GEX gives vol regime not direction; use trend_up allowlist key (same pack as trend_down).
		return strategy.MarketTrendUp
	default:
		return strategy.MarketUnknown
	}
}

func parsePersistedRegime(s string) strategy.MarketRegime {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "ranging", "range", "mean_reversion":
		return strategy.MarketRanging
	case "trend", "trend_up", "directional":
		return strategy.MarketTrendUp
	case "trend_down":
		return strategy.MarketTrendDown
	default:
		return strategy.MarketUnknown
	}
}

func allowed(allow map[string][]string, reg strategy.MarketRegime, strategyID string) bool {
	id := strings.ToLower(strings.TrimSpace(strategyID))
	if id == "" || allow == nil {
		return false
	}
	keys := []string{reg.String()}
	if reg == strategy.MarketTrendUp || reg == strategy.MarketTrendDown {
		keys = append(keys, "trend")
	}
	for _, k := range keys {
		for _, name := range allow[k] {
			if strings.EqualFold(name, id) {
				return true
			}
		}
	}
	return false
}

func commitCandidate(raw, prev, pending strategy.MarketRegime, confirmCount, need int, have bool) (committed, newPending strategy.MarketRegime, newConfirm int, flipped bool) {
	if need <= 0 {
		need = 2
	}
	committed = prev
	newPending = pending
	newConfirm = confirmCount
	bootstrap := !have || prev == strategy.MarketUnknown
	if bootstrap {
		committed = raw
		newPending = raw
		newConfirm = 0
		flipped = have && prev != committed
		return committed, newPending, newConfirm, flipped
	}
	if raw == committed {
		newPending = raw
		newConfirm = 0
		return committed, newPending, newConfirm, false
	}
	if raw == pending {
		newConfirm++
	} else {
		newPending = raw
		newConfirm = 1
	}
	if newConfirm >= need {
		committed = raw
		flipped = committed != prev
		newPending = raw
		newConfirm = 0
	}
	return committed, newPending, newConfirm, flipped
}

// FormatAllowed returns a stable CSV of allowed strategy ids for logging.
func FormatAllowed(allow map[string][]string, reg strategy.MarketRegime) string {
	set := map[string]struct{}{}
	keys := []string{reg.String()}
	if reg == strategy.MarketTrendUp || reg == strategy.MarketTrendDown {
		keys = append(keys, "trend")
	}
	for _, k := range keys {
		for _, n := range allow[k] {
			set[strings.ToLower(strings.TrimSpace(n))] = struct{}{}
		}
	}
	out := make([]string, 0, len(set))
	for n := range set {
		if n != "" {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return strings.Join(out, ",")
}
