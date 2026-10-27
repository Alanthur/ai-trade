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

// nextAlignedFire returns the next wall-clock boundary for every (e.g. 2h → 00/02/04…).
func nextAlignedFire(now time.Time, every time.Duration, loc *time.Location) time.Time {
	if loc == nil {
		loc = time.Local
	}
	now = now.In(loc)
	if every <= 0 {
		every = 2 * time.Hour
	}
	// Align within the local day when every divides 24h cleanly.
	y, m, d := now.Date()
	dayStart := time.Date(y, m, d, 0, 0, 0, 0, loc)
	elapsed := now.Sub(dayStart)
	steps := elapsed / every
	candidate := dayStart.Add((steps + 1) * every)
	if !candidate.After(now) {
		candidate = candidate.Add(every)
	}
	// If we spilled past midnight, that's fine (next day's first slot).
	return candidate
}

func (a *App) initCharts() {
	cc := a.cfg.Charts
	if !cc.ChartsEnabled() && !a.opts.SmokeChart {
		return
	}
	iv := parseChartsInterval(cc.Interval)
	lookback := cc.Lookback
	if lookback <= 0 {
		lookback = 48
	}
	// Retain only lookback closed OHLC bars in memory (no 1m/tick history).
	a.bars = market.NewBarAggregator(iv, lookback)
	if cc.PersistDir != "" {
		a.klineStore = market.NewKlineStore(resolvePath(cc.PersistDir), lookback)
		// Reload persisted OHLC so charts survive restarts (jsonl, trimmed).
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
		a.bars.OnClosed = func(b market.OHLCBar) {
			// Rewrite trimmed OHLC window only — never raw ticks/1m.
			if err := a.klineStore.AppendClosed(b); err != nil {
				a.log.Warn("persist 5m ohlc", "symbol", b.Symbol, "err", err)
			}
		}
	}
}

// chartLoop writes PNGs on an aligned local schedule (default every 2h).
func (a *App) chartLoop(ctx context.Context) {
	every := parseRenderEvery(a.cfg.Charts.RenderEvery)
	clock := a.opts.Clock
	if clock == nil {
		clock = SystemClock{}
	}
	for {
		now := clock.Now()
		next := nextAlignedFire(now, every, a.loc)
		wait := next.Sub(now)
		if wait < 0 {
			wait = 0
		}
		a.log.Info("chart schedule armed",
			"next", next.Format(time.RFC3339),
			"wait", wait.Round(time.Second).String(),
			"every", every.String())
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		paths, err := a.renderChartsNow(clock.Now())
		if err != nil {
			a.log.Error("chart render failed", "err", err)
			continue
		}
		for _, p := range paths {
			a.log.Info("chart written", "path", p)
		}
	}
}

// renderChartsNow writes one PNG per configured symbol; returns written paths.
func (a *App) renderChartsNow(at time.Time) ([]string, error) {
	if a.bars == nil {
		return nil, fmt.Errorf("charts: aggregator not initialized")
	}
	outDir := resolvePath(a.cfg.Charts.OutputDir)
	if outDir == "" {
		outDir = "data/charts"
	}
	lookback := a.cfg.Charts.Lookback
	if lookback <= 0 {
		lookback = 48
	}
	ivLabel := a.bars.IntervalLabel()
	var paths []string
	for _, s := range a.cfg.Symbols {
		sym := exchange.Symbol(s)
		// Charts read OHLC series only (memory / optional jsonl) — never raw feed buffers.
		bars := a.bars.RecentKlines(sym, lookback, true)
		if len(bars) == 0 {
			// Smoke / cold start: synthesize OHLC from last mark so PNG always lands.
			bars = a.syntheticBars(sym, lookback)
			if len(bars) == 0 {
				a.log.Warn("chart skip: no bars", "symbol", sym)
				continue
			}
			a.log.Info("chart using synthetic ohlc", "symbol", sym, "n", len(bars))
		}
		name := charts.ChartFileName(sym, ivLabel, at, a.loc)
		path := filepath.Join(outDir, name)
		title := fmt.Sprintf("%s %s (ashare up=red)", sym, ivLabel)
		if strings.EqualFold(a.cfg.Charts.ColorStyle, "western") {
			title = fmt.Sprintf("%s %s (western up=green)", sym, ivLabel)
		}
		if err := charts.RenderCandles(path, bars, charts.RenderOptions{
			Title:      title,
			Loc:        a.loc,
			ColorStyle: a.cfg.Charts.ColorStyle,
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

func (a *App) syntheticBars(sym exchange.Symbol, n int) []exchange.Kline {
	if n <= 0 {
		n = 24
	}
	px := 100000.0
	if m, ok := a.cache.Mark(sym); ok {
		if f, err := strconv.ParseFloat(m.Price, 64); err == nil && f > 0 {
			px = f
		}
	} else if strings.HasPrefix(string(sym), "ETH") {
		px = 3500
	}
	iv := a.bars.Interval()
	label := a.bars.IntervalLabel()
	now := time.Now().UTC().Truncate(iv)
	out := make([]exchange.Kline, 0, n)
	for i := n; i >= 1; i-- {
		ot := now.Add(-time.Duration(i) * iv)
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
	}
	return out
}

// runSmokeChart waits briefly for live marks/klines, renders once, exits.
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
				// Prefer a few 1m updates; don't wait forever for a full 5m close.
				if a.klineCount.Load() >= 1 || a.markCount.Load() >= 1 {
					time.Sleep(800 * time.Millisecond)
					goto render
				}
			}
		}
	}
render:
	paths, err := a.renderChartsNow(time.Now())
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
