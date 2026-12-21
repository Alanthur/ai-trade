package daemon

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"ai-trade/internal/config"
	"ai-trade/internal/exchange"
	"ai-trade/internal/exchange/gate"
	"ai-trade/internal/gex"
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
	a.otherRegimes = make(map[exchange.Symbol]*strategy.RegimeEngine)
	for _, s := range a.cfg.Symbols {
		sym := exchange.Symbol(s)
		if sym == primary || isUSIndexTradeSymbol(sym) {
			continue
		}
		r := strategy.NewRegimeEngine(engineConfigFrom(a.cfg.Regime), sym)
		if n := a.cfg.Research.VolScale.HistoryLen; n > 0 {
			r.SetRVHistoryCap(n)
		}
		a.otherRegimes[sym] = r
	}
	// Warm from persisted/live 5m OHLC when charts path already loaded bars.
	if a.bars != nil {
		for _, s := range a.cfg.Symbols {
			sym := exchange.Symbol(s)
			for _, bar := range a.bars.RecentOHLC(sym, 0, false) {
				if px := parseCloseFloat(bar.Close); px > 0 {
					a.regimeFor(sym).Observe5mClose(sym, px)
					// Also seed mark history so first 60s refresh is not stuck on unknown.
					a.regimeFor(sym).ObserveMark(sym, px)
				}
			}
		}
	}
	a.initUSGEX()
}

func (a *App) initUSGEX() {
	gc := a.cfg.GEX
	// Always isolate US from news-blended crypto regime when GEX block is present/default-on.
	if !gc.GEXEnabled() {
		return
	}
	cfg := gex.USConfig{
		Enabled:           true,
		Provider:          gc.Provider,
		Symbols:           append([]string(nil), gc.Symbols...),
		MaxDTE:            gc.MaxDTEDays,
		PollSec:           gc.PollSec,
		PersistDir:        gc.PersistDir,
		PositiveThreshold: gc.PositiveThreshold,
		NegativeThreshold: gc.NegativeThreshold,
		ConfirmRefreshes:  gc.ConfirmRefreshes,
		FlipBandPct:       gc.FlipBandPct,
		FlipBandPoints:    gc.FlipBandPoints,
		PersistRegime:     gc.PersistRegimeEnabled(),
		Fallback:          gc.Fallback,
		Allow:             gc.Allow,
	}
	a.usGEX = gex.NewUSGate(cfg)

	// News-free US price-structure fallback engine (SPY marks; poly weight forced 0).
	usAllow := gc.Allow
	if usAllow == nil {
		usAllow = gex.DefaultUSConfig().Allow
	}
	usEngCfg := strategy.EngineConfig{
		Enabled:          true,
		RefreshSec:       a.cfg.Regime.RefreshSec,
		FlattenOnFlip:    false,
		PriceWeight:      1.0,
		PolyNewsWeight:   0.0, // never news for US fallback
		FastWindow:       a.cfg.Regime.FastWindow,
		SlowWindow:       a.cfg.Regime.SlowWindow,
		TrendSepBPS:      a.cfg.Regime.TrendSepBPS,
		ChopSepBPS:       a.cfg.Regime.ChopSepBPS,
		ATRWindow:        a.cfg.Regime.ATRWindow,
		ATRTrendMin:      a.cfg.Regime.ATRTrendMin,
		BBPeriod:         a.cfg.Regime.BBPeriod,
		BBWidthChop:      a.cfg.Regime.BBWidthChop,
		ConfirmRefreshes: a.cfg.Regime.ConfirmRefreshes,
		ScoreEnter:       a.cfg.Regime.ScoreEnter,
		ScoreExit:        a.cfg.Regime.ScoreExit,
		Allow:            usAllow,
	}
	a.usPrice = strategy.NewRegimeEngine(usEngCfg, exchange.Symbol("SPYUSDT"))
	if a.bars != nil {
		for _, s := range []string{"SPYUSDT", "QQQUSDT", "DIAUSDT"} {
			sym := exchange.Symbol(s)
			for _, bar := range a.bars.RecentOHLC(sym, 0, false) {
				if px := parseCloseFloat(bar.Close); px > 0 {
					a.usPrice.Observe5mClose(sym, px)
					a.usPrice.ObserveMark(sym, px)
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
	for sym, r := range a.otherRegimes {
		s := r.Refresh(time.Now())
		if s.Flipped && r.FlattenOnFlip() {
			a.flattenMismatchedOnRegimeFlip(ctx, sym, s.Regime)
		}
		a.log.Info("symbol regime", "symbol", sym, "regime", s.Regime.String(), "flipped", s.Flipped)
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
			a.flattenMismatchedOnRegimeFlip(ctx, snap.Primary, snap.Regime)
		}
	} else if snap.RawRegime != snap.Regime {
		a.log.Info("regime flicker ignored",
			"committed", snap.Regime.String(),
			"raw", snap.RawRegime.String(),
			"pending", snap.Pending.String(),
			"confirm", confirm,
		)
	}
	// Keep US price-structure fallback warm (no news bias).
	if a.usPrice != nil && a.usPrice.Enabled() {
		usSnap := a.usPrice.Refresh(time.Now())
		if a.usGEX != nil {
			a.usGEX.SetPriceFallback(usSnap.Regime)
		}
	}
}

func (a *App) gexLoop(ctx context.Context) {
	if a.usGEX == nil || !a.usGEX.Enabled() {
		return
	}
	a.refreshGEX(ctx, true)
	t := time.NewTicker(a.usGEX.PollInterval())
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			a.refreshGEX(ctx, false)
		}
	}
}

func (a *App) refreshGEX(ctx context.Context, bootstrap bool) {
	if a.usGEX == nil {
		return
	}
	if a.usPrice != nil && a.usPrice.Enabled() {
		a.usGEX.SetPriceFallback(a.usPrice.CurrentRegime())
	}
	snap := a.usGEX.Refresh(ctx, time.Now().UTC())
	dir := a.usGEX.PersistDir()
	if dir != "" && !filepath.IsAbs(dir) {
		dir = resolvePath(dir)
	}
	if dir != "" {
		if err := gex.PersistSnapshot(dir, snap); err != nil {
			a.log.Warn("gex persist failed", "err", err, "dir", dir)
		}
	}
	reg := a.usGEX.CurrentRegime()
	a.log.Info("gex us regime",
		"bootstrap", bootstrap,
		"ok", snap.OK,
		"provider", snap.Provider,
		"net_gex", fmt.Sprintf("%.0f", snap.NetGEX),
		"net_gex_bn", fmt.Sprintf("%+.3f", snap.NetGEXBn),
		"sign", snap.Sign,
		"hint", snap.RegimeHint,
		"us_regime", reg.String(),
		"flip", fmt.Sprintf("%.2f", snap.Flip),
		"flip_ok", snap.FlipOK,
		"spot", fmt.Sprintf("%.2f", snap.Spot),
		"dist_to_flip_pct", fmt.Sprintf("%+.3f", snap.DistToFlipPct),
		"band", fmt.Sprintf("%.2f", snap.BandHalfWidth),
		"in_flip_band", snap.InFlipBand,
		"band_hold", snap.BandHold,
		"raw", snap.RawRegime,
		"confirm", fmt.Sprintf("%d/%d", snap.ConfirmCount, snap.ConfirmNeed),
		"err", snap.Err,
		"notes", strings.Join(snap.SourceNotes, "; "),
	)
}

func (a *App) applySteeringBiasToRegime(d steering.Decision) {
	if a.regime == nil || !a.regime.Enabled() {
		return
	}
	// Crypto-only: never fold news/poly into US GEX / usPrice engines.
	if a.cfg.Signals.Steering.PolyObserveOnly {
		d.PolyYesAvg = 0.5
	}
	bias := strategy.BiasInput{
		Bias:       d.Bias,
		Aligned:    d.Aligned,
		Conflict:   d.Conflict,
		NewsScore:  d.NewsScore,
		PolyYesAvg: d.PolyYesAvg,
	}
	a.regime.SetBias(bias)
	for _, r := range a.otherRegimes {
		r.SetBias(bias)
	}
}

func (a *App) regimeFor(sym exchange.Symbol) *strategy.RegimeEngine {
	if r := a.otherRegimes[sym]; r != nil {
		return r
	}
	return a.regime
}

// regimeAllowsOpen gates new opens. US-index symbols use GEX (or price fallback);
// crypto uses the corresponding symbol engine.
func (a *App) regimeAllowsOpen(strategyID string, reduceOnly bool, symbol exchange.Symbol) (bool, strategy.MarketRegime) {
	if reduceOnly {
		return true, strategy.MarketUnknown
	}
	if isUSIndexTradeSymbol(symbol) {
		if a.usGEX != nil && a.usGEX.Enabled() {
			return a.usGEX.AllowOpen(strategyID)
		}
		if a.usPrice != nil && a.usPrice.Enabled() {
			return a.usPrice.AllowOpen(strategyID)
		}
		// No US gate configured → fail closed (deny) rather than inherit news-blended crypto regime.
		return false, strategy.MarketUnknown
	}
	if a.regime == nil || !a.regime.Enabled() {
		return true, strategy.MarketUnknown
	}
	return a.regimeFor(symbol).AllowOpen(strategyID)
}

func (a *App) flattenMismatchedOnRegimeFlip(ctx context.Context, sym exchange.Symbol, reg strategy.MarketRegime) {
	a.tradeMu.Lock()
	defer a.tradeMu.Unlock()
	for _, b := range a.books {
		ok, _ := a.regimeAllowsOpen(b.id, false, sym)
		if ok {
			continue
		}
		snap := b.engine.Account().Snapshot()
		for _, pv := range snap.Positions {
			if exchange.Symbol(pv.Symbol) != sym || pv.Qty == "" || pv.Qty == "0" {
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
			a.orderCount.Add(1)
			a.logTrade(b.id, ack, "regime flatten")
			a.notifyLossIfAny(b, sym, ack)
			a.log.Info("regime flatten mismatched position",
				"strategy", b.id, "symbol", pv.Symbol, "regime", reg.String(),
				"order_id", ack.OrderID)
		}
	}
}

func isUSIndexTradeSymbol(sym exchange.Symbol) bool {
	up := strings.ToUpper(strings.TrimSpace(string(sym)))
	if up == "" {
		return false
	}
	if gate.IsCFDSymbol(exchange.Symbol(up)) {
		return true
	}
	switch up {
	case "SPYUSDT", "SPY", "QQQUSDT", "QQQ", "DIAUSDT", "DIA",
		"US500", "US500USDT", "NAS100", "NAS100USDT", "US30", "US30USDT":
		return true
	default:
		return false
	}
}

func parseCloseFloat(s string) float64 {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0
	}
	return f
}
