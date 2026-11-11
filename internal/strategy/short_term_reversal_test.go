package strategy

import (
	"context"
	"testing"
	"time"

	"ai-trade/internal/exchange"
	"ai-trade/internal/exchange/usstock"
)

func boolPtr(v bool) *bool { return &v }

func TestShortTermReversalFadesLongImpulse(t *testing.T) {
	off := false
	s := NewShortTermReversal(ShortTermReversalConfig{
		Qty: "0.001", Leverage: 5,
		OpenWindowMin: 15, FadeUntilMin: 30, MinFadeAfterMin: 1,
		ImpulseBPS: 18, ReversalFrac: 0.35, PullbackBPS: 8,
		RequireFlowConfirm: &off,
		CooldownSec: -1, LossCooldownSec: -1,
	})

	// Simulate 09:40 ET on a weekday (10 min after open).
	loc, err := usstock.NewYorkLocation()
	if err != nil {
		t.Fatal(err)
	}
	now := nextWeekdayET(loc, 9, 40)

	s.ForceImpulse(1, 24, etDayKey(now))
	s.SetLead(usstock.LeadSnapshot{
		At: now, SessionOpen: true, AvgReturnBPS: 12, // retraced from 24 → below 24*0.65=15.6
		Bias: usstock.BiasLong,
	})
	s.SeedSessionExtremes("BTCUSDT", 101000, 100000)

	ctx := context.Background()
	sigs, err := s.OnMark(ctx, exchange.MarkPrice{
		Symbol: "BTCUSDT", Price: "100850", EventTime: now, // ~14.9 bps off high
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sigs) != 1 || sigs[0].Side != exchange.SideSell {
		t.Fatalf("want fade short, got %+v", sigs)
	}
}

func TestShortTermReversalNeedsPullback(t *testing.T) {
	off := false
	s := NewShortTermReversal(ShortTermReversalConfig{
		Qty: "0.001", Leverage: 5,
		OpenWindowMin: 15, FadeUntilMin: 30, MinFadeAfterMin: 1,
		ImpulseBPS: 18, ReversalFrac: 0.35, PullbackBPS: 8,
		RequireFlowConfirm: &off,
		CooldownSec: -1, LossCooldownSec: -1,
	})
	loc, err := usstock.NewYorkLocation()
	if err != nil {
		t.Fatal(err)
	}
	now := nextWeekdayET(loc, 9, 42)
	s.ForceImpulse(1, 24, etDayKey(now))
	s.SetLead(usstock.LeadSnapshot{At: now, SessionOpen: true, AvgReturnBPS: 10})
	s.SeedSessionExtremes("ETHUSDT", 3500, 3400)

	sigs, err := s.OnMark(context.Background(), exchange.MarkPrice{
		Symbol: "ETHUSDT", Price: "3498", EventTime: now, // ~5.7 bps off high — too small
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sigs) != 0 {
		t.Fatalf("want reject without pullback, got %+v", sigs)
	}
}

func TestShortTermReversalFlowConfirm(t *testing.T) {
	on := true
	s := NewShortTermReversal(ShortTermReversalConfig{
		Qty: "0.001", Leverage: 5,
		OpenWindowMin: 15, FadeUntilMin: 30, MinFadeAfterMin: 1,
		ImpulseBPS: 18, ReversalFrac: 0.35, PullbackBPS: 8,
		FlowWindow: 10, BuyRatioMin: 0.55, RequireFlowConfirm: &on,
		CooldownSec: -1, LossCooldownSec: -1,
	})
	loc, err := usstock.NewYorkLocation()
	if err != nil {
		t.Fatal(err)
	}
	now := nextWeekdayET(loc, 9, 45)
	s.ForceImpulse(1, 22, etDayKey(now))
	s.SetLead(usstock.LeadSnapshot{At: now, SessionOpen: true, AvgReturnBPS: 8})
	s.SeedSessionExtremes("BTCUSDT", 100000, 99000)
	// Still buy-dominated → should reject fade short.
	buys := make([]bool, 12)
	for i := range buys {
		buys[i] = true
	}
	s.SeedFlow("BTCUSDT", buys, nil)

	sigs, err := s.OnMark(context.Background(), exchange.MarkPrice{
		Symbol: "BTCUSDT", Price: "99850", EventTime: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sigs) != 0 {
		t.Fatalf("want flow reject, got %+v", sigs)
	}

	// Sell aggression → allow fade short.
	sells := make([]bool, 12)
	for i := range sells {
		sells[i] = false
	}
	s.SeedFlow("BTCUSDT", sells, nil)
	sigs, err = s.OnMark(context.Background(), exchange.MarkPrice{
		Symbol: "BTCUSDT", Price: "99850", EventTime: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sigs) != 1 || sigs[0].Side != exchange.SideSell {
		t.Fatalf("want fade short after sell flow, got %+v", sigs)
	}
}

func TestShortTermReversalIdleOutsideWindow(t *testing.T) {
	off := false
	s := NewShortTermReversal(ShortTermReversalConfig{
		RequireFlowConfirm: &off,
		CooldownSec: -1, LossCooldownSec: -1,
	})
	loc, err := usstock.NewYorkLocation()
	if err != nil {
		t.Fatal(err)
	}
	now := nextWeekdayET(loc, 11, 0) // past fade window
	s.ForceImpulse(1, 30, etDayKey(now))
	s.SetLead(usstock.LeadSnapshot{At: now, SessionOpen: true, AvgReturnBPS: 5})
	s.SeedSessionExtremes("BTCUSDT", 101000, 100000)
	sigs, err := s.OnMark(context.Background(), exchange.MarkPrice{
		Symbol: "BTCUSDT", Price: "100800", EventTime: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sigs) != 0 {
		t.Fatalf("want idle after fade window, got %+v", sigs)
	}
}

func TestShortTermReversalName(t *testing.T) {
	if NewShortTermReversal(ShortTermReversalConfig{}).Name() != "short_term_reversal" {
		t.Fatal("bad name")
	}
	_ = boolPtr(true)
}

func nextWeekdayET(loc *time.Location, hour, min int) time.Time {
	now := time.Now().In(loc)
	for i := 0; i < 10; i++ {
		d := now.AddDate(0, 0, i)
		if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
			continue
		}
		return time.Date(d.Year(), d.Month(), d.Day(), hour, min, 0, 0, loc)
	}
	return time.Date(2026, 11, 11, hour, min, 0, 0, loc) // Wed
}
