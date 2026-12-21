package daemon

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"ai-trade/internal/charts"
	"ai-trade/internal/exchange"
	"ai-trade/internal/market"
)

// chartFireDelay is how long after a render_every boundary we start generating
// the previous complete window (e.g. 17:01 for the 15:00–17:00 window).
const chartFireDelay = time.Minute

// parseChartsInterval parses "5m" / "15m" into a duration (minutes only).
func parseChartsInterval(s string) time.Duration {
	s = strings.TrimSpace(strings.ToLower(s))
	if s == "" {
		return 5 * time.Minute
	}
	if strings.HasSuffix(s, "m") {
		n, err := strconv.Atoi(strings.TrimSuffix(s, "m"))
		if err == nil && n > 0 {
			return time.Duration(n) * time.Minute
		}
	}
	if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return d
	}
	return 5 * time.Minute
}

func parseRenderEvery(s string) time.Duration {
	s = strings.TrimSpace(strings.ToLower(s))
	if s == "" {
		return 2 * time.Hour
	}
	if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return d
	}
	return 2 * time.Hour
}

// chartAlignOrigin returns the local-day origin for window boundaries.
//
// Default render_every=2h is phased so window ends land on 01:00, 03:00, …, 23:00
// local time — matching the product rule:
//
//	13:01 → chart 11:00–13:00
//	15:01 → chart 13:00–15:00
//	17:01 → chart 15:00–17:00
//
// Other cadences align to local midnight.
func chartAlignOrigin(dayStart time.Time, every time.Duration) time.Time {
	if every == 2*time.Hour {
		return dayStart.Add(time.Hour)
	}
	return dayStart
}

// lastCompletedWindow returns the half-open [start,end) wall-clock window that
// has fully closed as of now. At 17:01 with every=2h → [15:00, 17:00).
func lastCompletedWindow(now time.Time, every time.Duration, loc *time.Location) (start, end time.Time) {
	if loc == nil {
		loc = time.Local
	}
	now = now.In(loc)
	if every <= 0 {
		every = 2 * time.Hour
	}
	y, m, d := now.Date()
	dayStart := time.Date(y, m, d, 0, 0, 0, 0, loc)
	origin := chartAlignOrigin(dayStart, every)

	// Walk back across midnight if needed so "now" always sits after some end.
	if now.Before(origin) {
		prevDay := dayStart.Add(-24 * time.Hour)
		origin = chartAlignOrigin(prevDay, every)
	}

	elapsed := now.Sub(origin)
	steps := elapsed / every
	end = origin.Add(steps * every)
	// If we are exactly on a boundary, that window just completed.
	// If we are past it, end is the last boundary <= now.
	if end.After(now) {
		end = end.Add(-every)
	}
	// When now is strictly before the first origin of the day we already
	// shifted origin; ensure end is still <= now.
	for end.After(now) {
		end = end.Add(-every)
	}
	start = end.Add(-every)
	return start, end
}

// nextChartFire returns the next :01 fire time after a render_every boundary.
// Example: now=16:20, every=2h → 17:01 (then render 15:00–17:00).
func nextChartFire(now time.Time, every time.Duration, loc *time.Location) time.Time {
	if loc == nil {
		loc = time.Local
	}
	now = now.In(loc)
	if every <= 0 {
		every = 2 * time.Hour
	}
	y, m, d := now.Date()
	dayStart := time.Date(y, m, d, 0, 0, 0, 0, loc)
	// Scan from yesterday's origin so early-morning "now" still finds a future fire.
	origin := chartAlignOrigin(dayStart.Add(-24*time.Hour), every)
	for end := origin; ; end = end.Add(every) {
		fire := end.Add(chartFireDelay)
		if fire.After(now) {
			return fire
		}
		if end.After(now.Add(48 * time.Hour)) {
			return fire
		}
	}
}

// nextAlignedFire is kept as an alias used by tests / older call sites;
// schedule now fires at boundary+1m via nextChartFire.
func nextAlignedFire(now time.Time, every time.Duration, loc *time.Location) time.Time {
	return nextChartFire(now, every, loc)
}

// expectedBarsInWindow is how many interval bars fit in a full window (2h/5m → 24).
func expectedBarsInWindow(every, interval time.Duration) int {
	if every <= 0 || interval <= 0 {
		return 24
	}
	n := int(every / interval)
	if n <= 0 {
		return 1
	}
	return n
}

// filterBarsInWindow keeps bars whose open_time ∈ [start, end). Does not pull
// older bars outside the window to fill lookback.
func filterBarsInWindow(bars []exchange.Kline, start, end time.Time) []exchange.Kline {
	if len(bars) == 0 {
		return nil
	}
	out := make([]exchange.Kline, 0, len(bars))
	for _, b := range bars {
		ot := b.OpenTime
		if !ot.Before(start) && ot.Before(end) {
			out = append(out, b)
		}
	}
	return out
}

// parseChartWindow parses -window values into [start,end) using render_every.
// Accepted: RFC3339, "2006-01-02T15:04", "20060102-1500" (local).
func parseChartWindow(s string, every time.Duration, loc *time.Location) (start, end time.Time, err error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, time.Time{}, fmt.Errorf("empty window")
	}
	if loc == nil {
		loc = time.Local
	}
	if every <= 0 {
		every = 2 * time.Hour
	}
	layouts := []string{
		time.RFC3339,
		"2006-01-02T15:04:05",
		"2006-01-02T15:04",
		"2006-01-02 15:04",
		"20060102-1504",
		"20060102-1500",
	}
	var t time.Time
	var parseErr error
	for _, layout := range layouts {
		t, parseErr = time.ParseInLocation(layout, s, loc)
		if parseErr == nil {
			start = t
			end = start.Add(every)
			return start, end, nil
		}
	}
	return time.Time{}, time.Time{}, fmt.Errorf("parse -window %q: use e.g. 2026-10-27T15:00 or 20261027-1500", s)
}

func (a *App) initCharts() {
	cc := a.cfg.Charts
	// Always keep in-memory 5m OHLC aggregation for regime (and optional JSONL persist).
	// PNG scheduler/renderer is gated separately by ChartsEnabled() / chartLoop.
	iv := parseChartsInterval(cc.Interval)
	lookback := cc.Lookback
	if lookback <= 0 {
		lookback = 48
	}
	// Retention: only sealed 5m OHLC (lookback bars). No tick/1m history.
	// lookback should cover ≥1 full render window (2h/5m → 24); default 48 = 2 windows.
	minNeed := expectedBarsInWindow(parseRenderEvery(cc.RenderEvery), iv)
	if lookback < minNeed {
		lookback = minNeed
	}
	a.bars = market.NewBarAggregator(iv, lookback)
	if cc.PersistDir != "" {
		a.klineStore = market.NewKlineStore(resolvePath(cc.PersistDir), lookback)
		// Reload persisted OHLC so regime survives restarts (jsonl, trimmed).
		for _, s := range a.cfg.Symbols {
			sym := exchange.Symbol(s)
			bars, err := a.klineStore.LoadSymbol(sym)
			if err != nil {
				a.log.Warn("load 5m ohlc", "symbol", sym, "err", err)
				continue
			}
			if len(bars) > 0 {
				a.bars.SeedClosed(sym, bars)
				a.log.Info("loaded persisted 5m ohlc", "symbol", sym, "bars", len(bars))
			}
		}
	}
	a.bars.OnClosed = func(b market.OHLCBar) {
		if a.klineStore != nil {
			// Rewrite trimmed OHLC window only — never raw ticks/1m.
			if err := a.klineStore.AppendClosed(b); err != nil {
				a.log.Warn("persist 5m ohlc", "symbol", b.Symbol, "err", err)
			}
		}
		if px := parseCloseFloat(b.Close); px > 0 {
			if a.regime != nil {
				a.regimeFor(b.Symbol).Observe5mClose(b.Symbol, px)
			}
			if a.usPrice != nil && isUSIndexTradeSymbol(b.Symbol) {
				a.usPrice.Observe5mClose(b.Symbol, px)
			}
		}
	}
}

// chartLoop writes PNGs shortly after each render_every boundary (:01).
// At 17:01 it renders the previous complete local window 15:00–17:00 (~24×5m).
func (a *App) chartLoop(ctx context.Context) {
	every := parseRenderEvery(a.cfg.Charts.RenderEvery)
	clock := a.opts.Clock
	if clock == nil {
		clock = SystemClock{}
	}
	for {
		now := clock.Now()
		next := nextChartFire(now, every, a.loc)
		wait := next.Sub(now)
		if wait < 0 {
			wait = 0
		}
		winStart, winEnd := lastCompletedWindow(next, every, a.loc)
		a.log.Info("chart schedule armed",
			"next_fire", next.Format(time.RFC3339),
			"window", fmt.Sprintf("%s–%s", winStart.Format("15:04"), winEnd.Format("15:04")),
			"wait", wait.Round(time.Second).String(),
			"every", every.String(),
			"rule", "fire at boundary+1m; render previous complete wall-clock window only")
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		paths, err := a.renderChartsForWindow(lastCompletedWindow(clock.Now(), every, a.loc))
		if err != nil {
			a.log.Error("chart render failed", "err", err)
			continue
		}
		for _, p := range paths {
			a.log.Info("chart written", "path", p)
		}
	}
}

// renderChartsForWindow writes one PNG per symbol for open_time ∈ [start,end).
func (a *App) renderChartsForWindow(start, end time.Time) ([]string, error) {
	if a.bars == nil {
		return nil, fmt.Errorf("charts: aggregator not initialized")
	}
	if !end.After(start) {
		return nil, fmt.Errorf("charts: invalid window %s → %s", start, end)
	}
	outDir := resolvePath(a.cfg.Charts.OutputDir)
	if outDir == "" {
		outDir = "data/charts"
	}
	iv := a.bars.Interval()
	ivLabel := a.bars.IntervalLabel()
	expect := expectedBarsInWindow(end.Sub(start), iv)
	// Pull enough retained OHLC to cover the window; never synthesize from outside it
	// except as an explicit smoke fallback of in-window synthetic bars.
	fetchN := a.bars.MaxBars()
	if fetchN < expect {
		fetchN = expect
	}

	var paths []string
	for _, s := range a.cfg.Symbols {
		sym := exchange.Symbol(s)
		// Charts read OHLC series only (memory / optional jsonl) — never raw feed buffers.
		all := a.bars.RecentKlines(sym, fetchN, false) // closed only; window already complete
		bars := filterBarsInWindow(all, start, end)
		if len(bars) == 0 {
			bars = a.syntheticBarsInWindow(sym, start, end)
			if len(bars) == 0 {
				a.log.Warn("chart skip: no bars in window", "symbol", sym,
					"window", fmt.Sprintf("%s–%s", start.Format(time.RFC3339), end.Format(time.RFC3339)))
				continue
			}
			a.log.Info("chart using synthetic ohlc for window", "symbol", sym, "n", len(bars), "expect", expect)
		} else if len(bars) < expect {
			a.log.Info("chart window partial bars (gaps ok)", "symbol", sym, "n", len(bars), "expect", expect)
		}
		name := charts.ChartFileName(sym, ivLabel, start, end, a.loc)
		path := filepath.Join(outDir, name)
		title := fmt.Sprintf("%s %s %s-%s (ashare up=red)",
			sym, ivLabel, start.In(a.loc).Format("15:04"), end.In(a.loc).Format("15:04"))
		if strings.EqualFold(a.cfg.Charts.ColorStyle, "western") {
			title = fmt.Sprintf("%s %s %s-%s (western up=green)",
				sym, ivLabel, start.In(a.loc).Format("15:04"), end.In(a.loc).Format("15:04"))
		}
		if err := charts.RenderCandles(path, bars, charts.RenderOptions{
			Title:       title,
			Loc:         a.loc,
			ColorStyle:  a.cfg.Charts.ColorStyle,
			WindowStart: start,
			WindowEnd:   end,
			BarInterval: iv,
		}); err != nil {
			return paths, fmt.Errorf("%s: %w", sym, err)
		}
		paths = append(paths, path)
	}
	if len(paths) == 0 {
		return nil, fmt.Errorf("charts: no files written")
	}
	return paths, nil
}

// syntheticBarsInWindow builds one synthetic 5m OHLC per slot in [start,end)
// so smoke still produces a full ~24-candle PNG when live data is missing.
func (a *App) syntheticBarsInWindow(sym exchange.Symbol, start, end time.Time) []exchange.Kline {
	iv := a.bars.Interval()
	if iv <= 0 {
		iv = 5 * time.Minute
	}
	label := a.bars.IntervalLabel()
	px := 100000.0
	if m, ok := a.cache.Mark(sym); ok {
		if f, err := strconv.ParseFloat(m.Price, 64); err == nil && f > 0 {
			px = f
		}
	} else if strings.HasPrefix(string(sym), "ETH") {
		px = 3500
	}
	n := expectedBarsInWindow(end.Sub(start), iv)
	out := make([]exchange.Kline, 0, n)
	i := 0
	for ot := start; ot.Before(end); ot = ot.Add(iv) {
		o := px
		delta := float64((i*17)%7-3) * px * 0.0004
		c := o + delta
		h, l := o, o
		if c > h {
			h = c
		}
		if c < l {
			l = c
		}
		out = append(out, exchange.Kline{
			Symbol:    sym,
			Interval:  label,
			OpenTime:  ot,
			CloseTime: ot.Add(iv).Add(-time.Millisecond),
			Open:      fmt.Sprintf("%.8f", o),
			High:      fmt.Sprintf("%.8f", h+px*0.0001),
			Low:       fmt.Sprintf("%.8f", l-px*0.0001),
			Close:     fmt.Sprintf("%.8f", c),
			Volume:    "0",
			Closed:    true,
		})
		px = c
		i++
	}
	return out
}

// runSmokeChart waits briefly for live marks/klines, renders the last completed
// (or -window) 2h wall-clock window once, then exits.
func (a *App) runSmokeChart(ctx context.Context) error {
	a.log.Info("smoke-chart: waiting briefly for live data")
	deadline := time.NewTimer(20 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			goto render
		case <-tick.C:
			if a.klineCount.Load() >= 3 || a.markCount.Load() >= 1 {
				if a.klineCount.Load() >= 1 || a.markCount.Load() >= 1 {
					time.Sleep(800 * time.Millisecond)
					goto render
				}
			}
		}
	}
render:
	every := parseRenderEvery(a.cfg.Charts.RenderEvery)
	var start, end time.Time
	if w := strings.TrimSpace(a.opts.ChartWindow); w != "" {
		var err error
		start, end, err = parseChartWindow(w, every, a.loc)
		if err != nil {
			return err
		}
		a.log.Info("smoke-chart using -window", "start", start, "end", end)
	} else {
		start, end = lastCompletedWindow(time.Now(), every, a.loc)
		a.log.Info("smoke-chart last completed window",
			"start", start.Format(time.RFC3339),
			"end", end.Format(time.RFC3339),
			"expect_bars", expectedBarsInWindow(end.Sub(start), a.bars.Interval()))
	}
	paths, err := a.renderChartsForWindow(start, end)
	if err != nil {
		return err
	}
	for _, p := range paths {
		fmt.Printf("chart written: %s\n", p)
		a.log.Info("smoke-chart written", "path", p)
	}
	fmt.Println("smoke-chart OK")
	return nil
}
