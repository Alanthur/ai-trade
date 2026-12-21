package daemon

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"time"

	"ai-trade/internal/exchange"
	"ai-trade/internal/paper"
	"ai-trade/internal/review"
	"ai-trade/internal/strategy"
	"ai-trade/internal/summary"
)

type signalObservation struct {
	at       time.Time
	strategy string
	symbol   exchange.Symbol
	side     exchange.Side
	price    float64
	next     int
}

type signalMonitor struct {
	sync.Mutex
	pending []signalObservation
}

// Record before the entry gates, including shadow-only and rejected signals.
func (a *App) trackSignal(b *book, s strategy.Signal) {
	now := a.nowLocal()
	px, ok := a.freshMark(s.Symbol, now)
	if !ok {
		return
	}
	m := &a.observations
	m.Lock()
	defer m.Unlock()
	if len(m.pending) >= 4096 {
		return
	}
	m.pending = append(m.pending, signalObservation{now, b.id, s.Symbol, s.Side, px.InexactFloat64(), 0})
}

func (a *App) evaluateSignals(now time.Time) {
	m := &a.observations
	m.Lock()
	defer m.Unlock()
	horizons := [...]int{5, 15, 30}
	out := m.pending[:0]
	for _, p := range m.pending {
		for p.next < len(horizons) {
			minutes := horizons[p.next]
			delay := now.Sub(p.at) - time.Duration(minutes)*time.Minute
			if delay < 0 {
				break
			}
			px, ok := a.freshMark(p.symbol, now)
			if delay <= 30*time.Second && ok {
				bps := (px.InexactFloat64()/p.price - 1) * 10000
				if p.side == exchange.SideSell {
					bps = -bps
				}
				a.log.Info("signal outcome", "strategy", p.strategy, "symbol", p.symbol,
					"side", p.side, "signal_at", p.at, "minutes", minutes, "gross_bps", bps,
					"estimated_net_bps", bps-a.roundTripCostBPS())
			}
			p.next++
		}
		if p.next < len(horizons) {
			out = append(out, p)
		}
	}
	m.pending = out
}

func (a *App) monitorLoop(ctx context.Context) {
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	last := a.nowLocal()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			now := a.nowLocal()
			a.evaluateSignals(now)
			if now.Sub(last) < time.Minute {
				continue
			}
			var stale []string
			for _, s := range a.cfg.Symbols {
				if _, ok := a.freshMark(exchange.Symbol(s), now); !ok {
					stale = append(stale, s)
				}
			}
			a.log.Info("heartbeat", "marks", a.markCount.Load(), "ticks", a.tickCount.Load(),
				"orders", a.orderCount.Load(), "stale", stale, "elapsed", now.Sub(last))
			if len(stale) > 0 || now.Sub(last) > 2*time.Minute {
				a.log.Warn("market data gap", "symbols", stale, "elapsed", now.Sub(last))
			}
			last = now
		}
	}
}

// Restore missing reports only when there are fills. Do not replace existing
// historical evidence or fabricate zero-trade days during outages.
func (a *App) backfillReviews(ctx context.Context) {
	today, _ := summary.DayWindow(a.nowLocal(), a.loc)
	dir := resolvePath(a.cfg.Daemon.ReviewsDir)
	for i := 1; i <= 14 && ctx.Err() == nil; i++ {
		day := today.AddDate(0, 0, -i)
		base := filepath.Join(dir, "review-"+day.Format("2006-01-02"))
		_, jsonErr := os.Stat(base + ".json")
		_, mdErr := os.Stat(base + ".md")
		if !os.IsNotExist(jsonErr) || !os.IsNotExist(mdErr) {
			continue
		}
		rows, err := paper.LoadFillsForWindow(resolvePath(a.cfg.Daemon.PaperDir), day, day.AddDate(0, 0, 1))
		if err != nil {
			a.log.Warn("backfill scan", "day", day, "err", err)
			continue
		}
		if len(rows) == 0 || rows[len(rows)-1].Time.Before(day) {
			continue
		}
		// The current version, parameters and live GEX snapshot are not historical evidence.
		res, err := review.Generate(review.Options{
			PaperDir: resolvePath(a.cfg.Daemon.PaperDir), OutDir: dir, Date: day,
			Loc: a.loc, DayCut: a.cfg.Timezone.DayCut, SignalsDir: resolvePath(a.cfg.Signals.Dir),
			ReplayNotes: "启动时从历史成交补报。原运行版本和配置指纹未核实。",
			GEXSummary:  &review.GEXSummary{Source: "missing"},
		})
		if err != nil {
			a.log.Warn("backfill review", "day", day, "err", err)
		} else {
			a.log.Info("review backfilled", "day", day.Format("2006-01-02"), "closed", res.Report.Metrics.ClosedTradeCount, "net", res.Report.Metrics.NetClosedPnL)
		}
	}
}
