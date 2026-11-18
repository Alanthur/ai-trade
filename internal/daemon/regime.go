package daemon

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"ai-trade/internal/config"
	"ai-trade/internal/exchange"
	"ai-trade/internal/strategy"
	"ai-trade/internal/strategy/steering"
)

func engineConfigFrom(cfg config.RegimeGatingConfig) strategy.EngineConfig {
	return strategy.EngineConfig{
		Enabled:          cfg.RegimeEnabled(),
		RefreshSec:       cfg.RefreshSec,
		FlattenOnFlip:    cfg.FlattenOnFlip,
		PriceWeight:      cfg.PriceWeight,
		PolyNewsWeight:   cfg.PolyNewsWeight,
		FastWindow:       cfg.FastWindow,
		SlowWindow:       cfg.SlowWindow,
		TrendSepBPS:      cfg.TrendSepBPS,
		ChopSepBPS:       cfg.ChopSepBPS,
		ATRWindow:        cfg.ATRWindow,
		ATRTrendMin:      cfg.ATRTrendMin,
		BBPeriod:         cfg.BBPeriod,
		BBWidthChop:      cfg.BBWidthChop,
		ConfirmRefreshes: cfg.ConfirmRefreshes,
		ScoreEnter:       cfg.ScoreEnter,
		ScoreExit:        cfg.ScoreExit,
		Allow:            cfg.Allow,
	}
}

func (a *App) initRegime() {
	if !a.cfg.Regime.RegimeEnabled() {
		return
	}
	primary := exchange.Symbol("BTCUSDT")
	if len(a.cfg.Symbols) > 0 {
		primary = exchange.Symbol(a.cfg.Symbols[0])
	}
	a.regime = strategy.NewRegimeEngine(engineConfigFrom(a.cfg.Regime), primary)
	if n := a.cfg.Research.VolScale.HistoryLen; n > 0 {
		a.regime.SetRVHistoryCap(n)
	}
	// Warm from persisted/live 5m OHLC when charts path already loaded bars.
	if a.bars != nil {
		for _, s := range a.cfg.Symbols {
			sym := exchange.Symbol(s)
			for _, bar := range a.bars.RecentOHLC(sym, 0, false) {
				if px := parseCloseFloat(bar.Close); px > 0 {
					a.regime.Observe5mClose(sym, px)
					// Also seed mark history so first 60s refresh is not stuck on unknown.
					a.regime.ObserveMark(sym, px)
				}
			}
		}
	}
}

// regimeLoop recomputes market regime every refresh_sec (default 60s).
// Allow/deny updates only on confirmed commit inside Refresh — subsequent opens see the new list.
func (a *App) regimeLoop(ctx context.Context) {
	if a.regime == nil || !a.regime.Enabled() {
		return
	}
	// First classification ASAP once marks start flowing (still logged as refresh).
	a.refreshRegime(ctx, true)
	t := time.NewTicker(a.regime.RefreshInterval())
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			a.refreshRegime(ctx, false)
		}
	}
}

func (a *App) refreshRegime(ctx context.Context, bootstrap bool) {
	if a.regime == nil {
		return
	}
	snap := a.regime.Refresh(time.Now())
	allowed := strategy.FormatAllowed(snap.Allowed)
	confirm := fmt.Sprintf("%d/%d", snap.ConfirmCount, snap.ConfirmNeed)
	a.log.Info("regime refresh",
		"regime", snap.Regime.String(),
		"raw", snap.RawRegime.String(),
		"pending", snap.Pending.String(),
		"confirm", confirm,
		"prev", snap.Prev.String(),
		"flipped", snap.Flipped,
		"score", fmt.Sprintf("%.3f", snap.Score),
		"price_regime", snap.PriceRegime.String(),
		"bias", string(snap.Bias),
		"primary", snap.Primary,
		"allowed", allowed,
		"bootstrap", bootstrap,
		"reasons", strings.Join(snap.Reasons, "; "),
	)
	if snap.Flipped {
		a.log.Info("regime flip",
			"from", snap.Prev.String(),
			"to", snap.Regime.String(),
			"raw", snap.RawRegime.String(),
			"confirm", confirm,
			"allowed", allowed,
			"active_strategies", allowed,
		)
		if a.regime.FlattenOnFlip() {
			a.flattenMismatchedOnRegimeFlip(ctx, snap.Regime)
		}
	} else if snap.RawRegime != snap.Regime {
		a.log.Info("regime flicker ignored",
			"committed", snap.Regime.String(),
			"raw", snap.RawRegime.String(),
			"pending", snap.Pending.String(),
			"confirm", confirm,
		)
	}
}

func (a *App) applySteeringBiasToRegime(d steering.Decision) {
	if a.regime == nil || !a.regime.Enabled() {
		return
	}
	a.regime.SetBias(strategy.BiasInput{
		Bias:       d.Bias,
		Aligned:    d.Aligned,
		Conflict:   d.Conflict,
		NewsScore:  d.NewsScore,
		PolyYesAvg: d.PolyYesAvg,
	})
}

// regimeAllowsOpen gates new opens against the central allowlist.
// Reduce-only / exits are never blocked by regime.
func (a *App) regimeAllowsOpen(strategyID string, reduceOnly bool) (bool, strategy.MarketRegime) {
	if reduceOnly || a.regime == nil || !a.regime.Enabled() {
		return true, strategy.MarketUnknown
	}
	return a.regime.AllowOpen(strategyID)
}

func (a *App) flattenMismatchedOnRegimeFlip(ctx context.Context, reg strategy.MarketRegime) {
	for _, b := range a.books {
		ok, _ := a.regime.AllowOpen(b.id)
		if ok {
			continue
		}
		snap := b.engine.Account().Snapshot()
		for _, pv := range snap.Positions {
			if pv.Qty == "" || pv.Qty == "0" {
				continue
			}
			closeSide := exchange.SideSell
			if strings.EqualFold(pv.Side, "short") {
				closeSide = exchange.SideBuy
			}
			ack, err := b.router.Place(ctx, exchange.OrderRequest{
				Symbol:     exchange.Symbol(pv.Symbol),
				Side:       closeSide,
				Type:       exchange.OrderTypeMarket,
				Qty:        pv.Qty,
				ReduceOnly: true,
				ClientID:   b.id + "-regime-flatten",
			})
			if err != nil {
				a.log.Warn("regime flatten failed",
					"strategy", b.id, "symbol", pv.Symbol, "regime", reg.String(), "err", err)
				continue
			}
			a.log.Info("regime flatten mismatched position",
				"strategy", b.id, "symbol", pv.Symbol, "regime", reg.String(),
				"order_id", ack.OrderID)
		}
	}
}

func parseCloseFloat(s string) float64 {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0
	}
	return f
}
