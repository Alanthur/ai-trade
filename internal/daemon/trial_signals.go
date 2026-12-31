package daemon

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"time"

	"ai-trade/internal/config"
	"ai-trade/internal/exchange"
	"ai-trade/internal/strategy"
)

// State is per arm and per symbol. A pending flip is intentionally discarded
// on restart: without every intervening close we cannot confirm persistence.
type trialSignals map[exchange.Symbol]*trialSeries

type trialSeries struct {
	trend   *strategy.SuperTrend
	rule    config.FlipConfirmation
	log     *slog.Logger
	last    time.Time
	atr     float64
	pending *pendingFlip
}

type pendingFlip struct {
	signal        strategy.Signal
	at            time.Time
	level, volume float64
}

func (s trialSignals) Name() string { return "supertrend" }
func (s trialSignals) OnTick(context.Context, exchange.Tick) ([]strategy.Signal, error) {
	return nil, nil
}
func (s trialSignals) NotifyLoss(sym exchange.Symbol, at time.Time) {
	if x := s[sym]; x != nil {
		x.pending = nil
		x.trend.NotifyLoss(sym, at)
	}
}
func (s trialSignals) OnMark(ctx context.Context, m exchange.MarkPrice) ([]strategy.Signal, error) {
	if x := s[m.Symbol]; x != nil {
		return x.trend.OnMark(ctx, m)
	}
	return nil, nil
}

func (s trialSignals) OnKline(ctx context.Context, k exchange.Kline) ([]strategy.Signal, error) {
	x := s[k.Symbol]
	if x == nil || !k.Closed || k.Interval != exchange.Interval1m || !k.CloseTime.After(x.last) {
		return nil, nil
	}
	if k.CloseTime.Sub(x.last) != time.Minute {
		x.pending = nil
	}
	x.last = k.CloseTime
	h, l, c, v := barNumber(k.High), barNumber(k.Low), barNumber(k.Close), barNumber(k.Volume)
	if l <= 0 || h < c || c < l {
		x.pending = nil
		return nil, fmt.Errorf("invalid closed trial bar for %s", k.Symbol)
	}
	raw, err := x.trend.OnKline(ctx, k)
	if err != nil {
		return nil, err
	}
	line, dir, atr := x.trend.ClosedTrend(k.Symbol)
	x.atr = atr
	if x.rule.Bars == 0 {
		return raw, nil
	}
	if len(raw) > 0 {
		// A fresh flip supersedes the prior candidate, never confirming itself.
		x.pending = nil
		if v <= 0 {
			return nil, nil
		}
		level := h * (1 + x.rule.BreakoutBPS/10000)
		if raw[0].Side == exchange.SideSell {
			level = l * (1 - x.rule.BreakoutBPS/10000)
		}
		x.pending = &pendingFlip{raw[0], k.CloseTime, level, v}
		x.log.Info("trial flip", "at", k.CloseTime, "side", raw[0].Side, "close", c, "breakout", level, "volume", v)
		return nil, nil
	}
	return x.confirm(k.CloseTime, dir, line, c, v), nil
}

func barNumber(s string) float64 {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return 0
	}
	return v
}

func (x *trialSeries) confirm(now time.Time, dir int, line, close, volume float64) []strategy.Signal {
	p := x.pending
	if p == nil {
		return nil
	}
	buy := p.signal.Side == exchange.SideBuy
	age := now.Sub(p.at)
	if dir == 0 || (dir > 0) != buy || line <= 0 || age <= 0 || age > time.Duration(x.rule.Bars)*time.Minute {
		x.pending = nil
		return nil
	}
	if age < time.Duration(x.rule.Bars)*time.Minute {
		return nil
	}
	x.pending = nil
	ok := volume > 0 && volume >= p.volume*x.rule.VolumeRatio &&
		((buy && close > p.level) || (!buy && close < p.level))
	x.log.Info("trial confirmation", "flip_at", p.at, "at", now, "close", close, "volume", volume, "confirmed", ok)
	if !ok {
		return nil
	}
	sig := p.signal
	sig.MoveFrac = math.Max(0.0003, math.Abs(close-line)/close)
	sig.Reason += fmt.Sprintf(" confirmed_after=%d close=%.6f", x.rule.Bars, close)
	return []strategy.Signal{sig}
}
