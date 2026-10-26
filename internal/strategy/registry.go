package strategy

import (
	"fmt"
	"strings"
	"time"

	"ai-trade/internal/config"
	"ai-trade/internal/exchange"
)

// KnownNames lists replaceable short-horizon paper strategies.
var KnownNames = []string{
	"ma_crossover",
	"tick_momentum",
	"mean_reversion",
	"range_breakout",
	"poly_news",
	"manual",
}

// LossNotifier is optionally implemented by strategies that pause after losing closes.
type LossNotifier interface {
	NotifyLoss(symbol exchange.Symbol, at time.Time)
}

// NewFromConfig builds one strategy from a StrategyConfig entry.
func NewFromConfig(cfg config.StrategyConfig) (Strategy, error) {
	name := normalizeName(cfg.Name)
	switch name {
	case "", "ma_crossover", "ma", "sma":
		return NewMACrossover(MACrossoverConfig{
			Qty:        cfg.Qty,
			Leverage:   cfg.Leverage,
			FastPeriod: cfg.FastPeriod,
			SlowPeriod: cfg.SlowPeriod,
		}), nil
	case "tick_momentum", "momentum", "agg_momentum":
		return NewTickMomentum(TickMomentumConfig{
			Qty:               cfg.Qty,
			Leverage:          cfg.Leverage,
			TickWindow:        cfg.TickWindow,
			MomentumBPS:       cfg.MomentumBPS,
			CooldownSec:        cfg.CooldownSec,
			LossCooldownSec:    cfg.LossCooldownSec,
			DisableRegimeGate: cfg.DisableRegimeGate,
		}), nil
	case "mean_reversion", "meanrev", "mr":
		return NewMeanReversion(MeanReversionConfig{
			Qty:               cfg.Qty,
			Leverage:          cfg.Leverage,
			MarkWindow:        cfg.MarkWindow,
			ReversionBPS:      cfg.ReversionBPS,
			CooldownSec:        cfg.CooldownSec,
			LossCooldownSec:    cfg.LossCooldownSec,
			DisableRegimeGate: cfg.DisableRegimeGate,
		}), nil
	case "range_breakout", "breakout", "range":
		return NewRangeBreakout(RangeBreakoutConfig{
			Qty:               cfg.Qty,
			Leverage:          cfg.Leverage,
			RangeBars:         cfg.RangeBars,
			BreakoutBPS:       cfg.BreakoutBPS,
			CooldownSec:        cfg.CooldownSec,
			LossCooldownSec:    cfg.LossCooldownSec,
			DisableRegimeGate: cfg.DisableRegimeGate,
		}), nil
	case "poly_news", "poly", "news_poly":
		return NewPolyNews(PolyNewsConfig{
			Qty:      cfg.Qty,
			Leverage: cfg.Leverage,
		}), nil
	case "manual":
		return Manual{}, nil
	default:
		return nil, fmt.Errorf("strategy: unknown name %q (want %s)", cfg.Name, strings.Join(KnownNames, "|"))
	}
}

// NewAllFromConfig builds the enabled strategy set.
// Prefer Root.Strategies when non-empty; otherwise a single Root.Strategy entry.
func NewAllFromConfig(root config.Root) ([]Strategy, []config.StrategyConfig, error) {
	cfgs := config.EnabledStrategies(root)
	out := make([]Strategy, 0, len(cfgs))
	for _, c := range cfgs {
		s, err := NewFromConfig(c)
		if err != nil {
			return nil, nil, err
		}
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil, nil, fmt.Errorf("strategy: no strategies enabled")
	}
	return out, cfgs, nil
}

func normalizeName(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}
