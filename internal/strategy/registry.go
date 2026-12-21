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
	"rsi_reversion",
	"bollinger_bounce",
	"ema_cross",
	"macd_cross",
	"donchian_breakout",
	"supertrend",
	"us_session_track",
	"short_term_reversal",
	"overnight_fade",
	"macro_event_scalp",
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
			Qty:               cfg.Qty,
			Leverage:          cfg.Leverage,
			FastPeriod:        cfg.FastPeriod,
			SlowPeriod:        cfg.SlowPeriod,
			DisableRegimeGate: cfg.DisableRegimeGate,
		}), nil
	case "tick_momentum", "momentum", "agg_momentum":
		return NewTickMomentum(TickMomentumConfig{
			Qty:               cfg.Qty,
			Leverage:          cfg.Leverage,
			TickWindow:        cfg.TickWindow,
			MomentumBPS:       cfg.MomentumBPS,
			CooldownSec:       cfg.CooldownSec,
			LossCooldownSec:   cfg.LossCooldownSec,
			DisableRegimeGate: cfg.DisableRegimeGate,
		}), nil
	case "mean_reversion", "meanrev", "mr":
		return NewMeanReversion(MeanReversionConfig{
			Qty:               cfg.Qty,
			Leverage:          cfg.Leverage,
			MarkWindow:        cfg.MarkWindow,
			ReversionBPS:      cfg.ReversionBPS,
			CooldownSec:       cfg.CooldownSec,
			LossCooldownSec:   cfg.LossCooldownSec,
			DisableRegimeGate: cfg.DisableRegimeGate,
		}), nil
	case "range_breakout", "breakout", "range":
		return NewRangeBreakout(RangeBreakoutConfig{
			Qty:               cfg.Qty,
			Leverage:          cfg.Leverage,
			RangeBars:         cfg.RangeBars,
			ConfirmBreakout:   cfg.ConfirmBreakout,
			BreakoutBPS:       cfg.BreakoutBPS,
			CooldownSec:       cfg.CooldownSec,
			LossCooldownSec:   cfg.LossCooldownSec,
			DisableRegimeGate: cfg.DisableRegimeGate,
		}), nil
	case "poly_news", "poly", "news_poly":
		return NewPolyNews(PolyNewsConfig{
			Qty:      cfg.Qty,
			Leverage: cfg.Leverage,
		}), nil
	case "rsi_reversion", "rsi", "rsi_mr":
		return NewRSIReversion(RSIReversionConfig{
			Qty:               cfg.Qty,
			Leverage:          cfg.Leverage,
			RSIPeriod:         cfg.RSIPeriod,
			Oversold:          cfg.RSIOversold,
			Overbought:        cfg.RSIOverbought,
			SlowMAPeriod:      cfg.SlowMAPeriod,
			UseSlowMAFilter:   cfg.UseSlowMAFilter,
			CooldownSec:       cfg.CooldownSec,
			LossCooldownSec:   cfg.LossCooldownSec,
			DisableRegimeGate: cfg.DisableRegimeGate,
		}), nil
	case "bollinger_bounce", "boll", "bollinger":
		return NewBollingerBounce(BollingerBounceConfig{
			Qty:               cfg.Qty,
			Leverage:          cfg.Leverage,
			Period:            cfg.BollPeriod,
			StdDev:            cfg.BollStdDev,
			MinBandwidth:      cfg.MinBandwidth,
			CooldownSec:       cfg.CooldownSec,
			LossCooldownSec:   cfg.LossCooldownSec,
			DisableRegimeGate: cfg.DisableRegimeGate,
		}), nil
	case "ema_cross", "ema", "ema_crossover":
		return NewEMACross(EMACrossConfig{
			Qty:               cfg.Qty,
			Leverage:          cfg.Leverage,
			FastPeriod:        cfg.FastPeriod,
			SlowPeriod:        cfg.SlowPeriod,
			CooldownSec:       cfg.CooldownSec,
			LossCooldownSec:   cfg.LossCooldownSec,
			DisableRegimeGate: cfg.DisableRegimeGate,
		}), nil
	case "macd_cross", "macd":
		return NewMACDCross(MACDCrossConfig{
			Qty:               cfg.Qty,
			Leverage:          cfg.Leverage,
			FastPeriod:        firstPositive(cfg.MACDFast, cfg.FastPeriod),
			SlowPeriod:        firstPositive(cfg.MACDSlow, cfg.SlowPeriod),
			SignalPeriod:      cfg.MACDSignal,
			RequireZeroSide:   cfg.MACDRequireZero,
			CooldownSec:       cfg.CooldownSec,
			LossCooldownSec:   cfg.LossCooldownSec,
			DisableRegimeGate: cfg.DisableRegimeGate,
		}), nil
	case "donchian_breakout", "donchian":
		period := cfg.DonchianPeriod
		if period <= 0 {
			period = cfg.RangeBars
		}
		return NewDonchianBreakout(DonchianBreakoutConfig{
			Qty:               cfg.Qty,
			Leverage:          cfg.Leverage,
			Period:            period,
			VotePeriods:       append([]int(nil), cfg.DonchianVotePeriods...),
			VoteMin:           cfg.DonchianVoteMin,
			BreakoutBPS:       cfg.BreakoutBPS,
			CooldownSec:       cfg.CooldownSec,
			LossCooldownSec:   cfg.LossCooldownSec,
			DisableRegimeGate: cfg.DisableRegimeGate,
		}), nil
	case "supertrend", "st":
		return NewSuperTrend(SuperTrendConfig{
			Qty:               cfg.Qty,
			Leverage:          cfg.Leverage,
			ATRPeriod:         cfg.SuperTrendPeriod,
			Multiplier:        cfg.SuperTrendMult,
			CooldownSec:       cfg.CooldownSec,
			LossCooldownSec:   cfg.LossCooldownSec,
			DisableRegimeGate: cfg.DisableRegimeGate,
		}), nil
	case "us_session_track", "us_session", "us_equity_lead":
		return NewUSSessionTrack(USSessionTrackConfig{
			Qty:             cfg.Qty,
			Leverage:        cfg.Leverage,
			CooldownSec:     cfg.CooldownSec,
			LossCooldownSec: cfg.LossCooldownSec,
		}), nil
	case "short_term_reversal", "str", "open_fade", "opening_range_reversal":
		flowWin := cfg.FlowWindow
		if flowWin <= 0 {
			flowWin = cfg.TickWindow
		}
		return NewShortTermReversal(ShortTermReversalConfig{
			Qty:                cfg.Qty,
			Leverage:           cfg.Leverage,
			OpenWindowMin:      cfg.OpenWindowMin,
			FadeUntilMin:       cfg.FadeUntilMin,
			MinFadeAfterMin:    cfg.MinFadeAfterMin,
			ImpulseBPS:         cfg.ImpulseBPS,
			ReversalFrac:       cfg.ReversalFrac,
			PullbackBPS:        cfg.PullbackBPS,
			FlowWindow:         flowWin,
			RequireFlowConfirm: cfg.RequireFlowConfirm,
			BuyRatioMin:        cfg.BuyRatioMin,
			CooldownSec:        cfg.CooldownSec,
			LossCooldownSec:    cfg.LossCooldownSec,
		}), nil
	case "overnight_fade", "next_day_reversal", "ndr", "fade_overnight":
		return NewOvernightFade(OvernightFadeConfig{
			Qty:                 cfg.Qty,
			Leverage:            cfg.Leverage,
			LargeMoveBPS:        cfg.LargeMoveBPS,
			LeadMoveBPS:         cfg.LeadMoveBPS,
			LeadCalmBPS:         cfg.LeadCalmBPS,
			LeadCalmTriggerBPS:  cfg.LeadCalmTriggerBPS,
			LeadLookbackDays:    cfg.LeadLookbackDays,
			UseCryptoDay:        cfg.UseCryptoDay,
			UseLeadDay:          cfg.UseLeadDay,
			RequireBoth:         cfg.RequireBoth,
			EntryStartMin:       cfg.EntryStartMin,
			EntryEndMin:         cfg.EntryEndMin,
			WeekendEntry:        cfg.WeekendEntry,
			CloseEntry:          cfg.CloseEntry,
			CloseWindowMin:      cfg.CloseWindowMin,
			FridayThresholdMult: cfg.FridayThresholdMult,
			FridaySizeMult:      cfg.FridaySizeMult,
			SundayExitHourET:    cfg.SundayExitHourET,
			SundayExitMinET:     cfg.SundayExitMinET,
			MaxOpensPerDay:      cfg.MaxOpensPerDay,
			CooldownSec:         cfg.CooldownSec,
			LossCooldownSec:     cfg.LossCooldownSec,
		}), nil
	case "macro_event_scalp", "us_macro_event", "macro_scalp", "macro_event":
		return NewMacroEventScalp(MacroEventScalpConfig{
			Qty:                cfg.Qty,
			Leverage:           cfg.Leverage,
			PostWindowSec:      cfg.PostWindowSec,
			PrePadSec:          cfg.PrePadSec,
			MaxHoldSec:         cfg.MaxHoldSec,
			MinNewsAbsScore:    cfg.MinNewsAbsScore,
			LeadConfirmBPS:     cfg.LeadConfirmBPS,
			RequireLeadConfirm: cfg.RequireLeadConfirm,
			RequireAligned:     cfg.RequireAligned,
			CalendarPath:       cfg.CalendarPath,
			OneSymbolPerEvent:  cfg.OneSymbolPerEvent,
			EnableFedSpeech:    cfg.EnableFedSpeech,
			SpeechWindowSec:    cfg.SpeechWindowSec,
			RequireSpeechTone:  cfg.RequireSpeechTone,
			CooldownSec:        cfg.CooldownSec,
			LossCooldownSec:    cfg.LossCooldownSec,
		}), nil
	case "manual":
		return Manual{}, nil
	default:
		return nil, fmt.Errorf("strategy: unknown name %q (want %s)", cfg.Name, strings.Join(KnownNames, "|"))
	}
}

func firstPositive(vals ...int) int {
	for _, v := range vals {
		if v > 0 {
			return v
		}
	}
	return 0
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
