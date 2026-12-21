package daemon

import (
	"fmt"
	"strings"
	"time"

	"ai-trade/internal/exchange"
	"ai-trade/internal/paper"
	"ai-trade/internal/risk"
	"ai-trade/internal/strategy"
	"ai-trade/internal/summary"

	"github.com/shopspring/decimal"
)

func observeOnly(b *book, sym exchange.Symbol) bool {
	for _, s := range b.cfg.ObserveOnlySymbols {
		if strings.EqualFold(strings.TrimSpace(s), string(sym)) {
			return true
		}
	}
	return false
}

func (a *App) directionAligned(b *book, side exchange.Side, reg strategy.MarketRegime) bool {
	// Contrarian and event books have their own entry direction.
	if b.invert || !a.cfg.Research.RVRoute.IsTrend(b.id) {
		return true
	}
	switch reg {
	case strategy.MarketTrendUp:
		return side == exchange.SideBuy
	case strategy.MarketTrendDown:
		return side == exchange.SideSell
	}
	return true
}

func (a *App) freshMark(sym exchange.Symbol, now time.Time) (decimal.Decimal, bool) {
	m, ok := a.cache.Mark(sym)
	if !ok {
		return decimal.Zero, false
	}
	if s := a.cfg.Risk.MaxMarkAgeSec; s > 0 {
		age := now.Sub(m.EventTime)
		if m.EventTime.IsZero() || age > time.Duration(s)*time.Second || age < -5*time.Second {
			return decimal.Zero, false
		}
	}
	px, err := decimal.NewFromString(m.Price)
	return px, err == nil && px.IsPositive()
}

// Called with tradeMu held, after closing a flip and before displacing other books.
func (a *App) openRiskBlock(b *book, sig strategy.Signal) string {
	if sig.ReduceOnly {
		return ""
	}
	if observeOnly(b, sig.Symbol) {
		return "observe_only"
	}
	if a.dailyLossPaused(b) {
		return "daily_loss"
	}
	if b.cfg.OneSymbolOpenEnabled() {
		if _, ok := b.engine.Account().OtherOpenSymbol(sig.Symbol); ok {
			return "one_symbol_open"
		}
	}
	cfg := a.cfg.Risk
	acct := b.engine.Account()
	if cfg.MaxBookDrawdownPct > 0 {
		dd := risk.DrawdownPct(acct.Equity(), acct.Peak())
		if dd.GreaterThanOrEqual(decimal.NewFromFloat(cfg.MaxBookDrawdownPct)) {
			return "book_drawdown_pct=" + dd.StringFixed(2)
		}
	}
	if cfg.MaxMarkAgeSec <= 0 && cfg.MaxSymbolNotionalUSDT <= 0 {
		return ""
	}
	mark, ok := a.freshMark(sig.Symbol, a.nowLocal())
	if !ok {
		return "stale_or_missing_mark"
	}
	qty, err := decimal.NewFromString(sig.Qty)
	if err != nil || !qty.IsPositive() {
		return "invalid_qty"
	}
	if cfg.MaxSymbolNotionalUSDT > 0 {
		total := qty.Mul(mark)
		for _, other := range a.books {
			p, held := other.engine.Account().Position(sig.Symbol)
			if held && (p.Side == paper.PosLong) == (sig.Side == exchange.SideBuy) {
				total = total.Add(p.Qty.Mul(mark))
			}
		}
		if total.GreaterThan(decimal.NewFromFloat(cfg.MaxSymbolNotionalUSDT)) {
			return "symbol_notional=" + total.StringFixed(2)
		}
	}
	return ""
}

// Reapply each balance change in order so reaching today's floor stays latched,
// including across process restarts and paper resets on the same day.
func (a *App) restoreDay(root string) error {
	start, end := summary.DayWindow(a.nowLocal(), a.loc)
	fills, err := paper.LoadFillsForWindow(root, start, end)
	if err != nil {
		return fmt.Errorf("restore daily risk: %w", err)
	}
	books := make(map[string]*book)
	for _, b := range a.books {
		books[b.id] = b
		b.entryFees = make(map[exchange.Symbol]decimal.Decimal)
	}
	for _, f := range fills {
		b := books[f.StrategyID]
		if b == nil || !f.Time.Before(end) {
			continue
		}
		var delta decimal.Decimal
		switch f.Action {
		case "open", "increase":
			fee, err := decimal.NewFromString(f.Fee)
			if err != nil {
				return fmt.Errorf("bad entry fee on %s: %w", f.ID, err)
			}
			if f.Action == "open" {
				b.entryFees[f.Symbol] = decimal.Zero
			}
			b.entryFees[f.Symbol] = b.entryFees[f.Symbol].Add(fee)
			delta = fee.Neg()
		case "close", "reduce":
			realized, err := decimal.NewFromString(f.Realized)
			if err != nil {
				return fmt.Errorf("bad realized pnl on %s: %w", f.ID, err)
			}
			delta = realized
			if f.Action == "close" {
				delete(b.entryFees, f.Symbol)
			}
		default:
			continue
		}
		if !f.Time.Before(start) {
			a.noteDayRealized(b, delta)
		}
	}
	return nil
}
