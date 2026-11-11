package strategy

import (
	"context"
	"testing"
	"time"

	"ai-trade/internal/exchange"
	"ai-trade/internal/exchange/usstock"
)

func TestOvernightFadeFadesPriorUpDay(t *testing.T) {
	s := NewOvernightFade(OvernightFadeConfig{
		Qty: "0.001", Leverage: 5,
		LargeMoveBPS: 100, LeadMoveBPS: 100,
		EntryStartMin: 0, EntryEndMin: 90,
		MaxOpensPerDay: 1,
		CooldownSec: -1, LossCooldownSec: -1,
		UseLeadDay: boolPtr(false),
	})
	loc, err := usstock.NewYorkLocation()
	if err != nil {
		t.Fatal(err)
	}
	now := fixedWeekdayET(loc, time.Wednesday, 9, 45)
	prior := now.AddDate(0, 0, -1).Format("2006-01-02")
	s.SeedPriorCrypto("BTCUSDT", prior, 220)

	sigs, err := s.OnMark(context.Background(), exchange.MarkPrice{
		Symbol: "BTCUSDT", Price: "100000", EventTime: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sigs) != 1 || sigs[0].Side != exchange.SideSell {
		t.Fatalf("want fade short after up day, got %+v", sigs)
	}
}

func TestOvernightFadeNoEntryBeforeNextDayMidnightET(t *testing.T) {
	s := NewOvernightFade(OvernightFadeConfig{
		Qty: "0.001", Leverage: 5,
		LargeMoveBPS: 100,
		EntryStartMin: 0, EntryEndMin: 90,
		MaxOpensPerDay: 1,
		CooldownSec: -1, LossCooldownSec: -1,
		UseLeadDay: boolPtr(false),
	})
	loc, err := usstock.NewYorkLocation()
	if err != nil {
		t.Fatal(err)
	}
	// Same ET calendar day as the large move — must refuse.
	moveDay := fixedWeekdayET(loc, time.Tuesday, 15, 0)
	s.SeedPriorCrypto("BTCUSDT", moveDay.Format("2006-01-02"), 300)
	// Force arm as if somehow armed same day (should still hard-gate).
	s.ForceArm(moveDay.Format("2006-01-02"), moveDay.Format("2006-01-02"), 1, 300, false)

	sigs, err := s.OnMark(context.Background(), exchange.MarkPrice{
		Symbol: "BTCUSDT", Price: "100000", EventTime: moveDay,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sigs) != 0 {
		t.Fatalf("want no entry before next-day 00:00 ET, got %+v", sigs)
	}
}

func TestOvernightFadeIgnoresSmallMove(t *testing.T) {
	s := NewOvernightFade(OvernightFadeConfig{
		Qty: "0.001", Leverage: 5,
		LargeMoveBPS: 200,
		EntryStartMin: 0, EntryEndMin: 90,
		MaxOpensPerDay: 1,
		CooldownSec: -1, LossCooldownSec: -1,
		UseLeadDay: boolPtr(false),
	})
	loc, err := usstock.NewYorkLocation()
	if err != nil {
		t.Fatal(err)
	}
	now := fixedWeekdayET(loc, time.Tuesday, 10, 0)
	prior := now.AddDate(0, 0, -1).Format("2006-01-02")
	s.SeedPriorCrypto("BTCUSDT", prior, 80)

	sigs, err := s.OnMark(context.Background(), exchange.MarkPrice{
		Symbol: "BTCUSDT", Price: "100000", EventTime: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sigs) != 0 {
		t.Fatalf("want no trade on small move, got %+v", sigs)
	}
}

func TestOvernightFadeOneShotPerCycle(t *testing.T) {
	s := NewOvernightFade(OvernightFadeConfig{
		Qty: "0.001", Leverage: 5,
		LargeMoveBPS: 100,
		EntryStartMin: 0, EntryEndMin: 90,
		MaxOpensPerDay: 2, // allow day cap >1 so we test cycle one-shot specifically
		CooldownSec: -1, LossCooldownSec: -1,
		UseLeadDay: boolPtr(false),
	})
	loc, err := usstock.NewYorkLocation()
	if err != nil {
		t.Fatal(err)
	}
	now := fixedWeekdayET(loc, time.Wednesday, 9, 50)
	prior := now.AddDate(0, 0, -1).Format("2006-01-02")
	s.SeedPriorCrypto("BTCUSDT", prior, 250)

	ctx := context.Background()
	sigs1, err := s.OnMark(ctx, exchange.MarkPrice{Symbol: "BTCUSDT", Price: "100000", EventTime: now})
	if err != nil {
		t.Fatal(err)
	}
	if len(sigs1) != 1 {
		t.Fatalf("want first open, got %+v", sigs1)
	}
	// Same cycle, later mark — must not re-enter.
	later := now.Add(20 * time.Minute)
	sigs2, err := s.OnMark(ctx, exchange.MarkPrice{Symbol: "BTCUSDT", Price: "100100", EventTime: later})
	if err != nil {
		t.Fatal(err)
	}
	if len(sigs2) != 0 {
		t.Fatalf("want one-shot (no second open), got %+v", sigs2)
	}
}

func TestOvernightFadeMaxOneOpenPerDay(t *testing.T) {
	s := NewOvernightFade(OvernightFadeConfig{
		Qty: "0.001", Leverage: 5,
		LargeMoveBPS: 100,
		EntryStartMin: 0, EntryEndMin: 90,
		MaxOpensPerDay: 1,
		CooldownSec: -1, LossCooldownSec: -1,
		UseLeadDay: boolPtr(false),
	})
	loc, err := usstock.NewYorkLocation()
	if err != nil {
		t.Fatal(err)
	}
	now := fixedWeekdayET(loc, time.Thursday, 10, 0)
	prior := now.AddDate(0, 0, -1).Format("2006-01-02")
	s.SeedPriorCrypto("BTCUSDT", prior, 250)
	s.SeedOpensToday(now.Format("2006-01-02"), 1) // already used today's quota

	sigs, err := s.OnMark(context.Background(), exchange.MarkPrice{
		Symbol: "BTCUSDT", Price: "100000", EventTime: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sigs) != 0 {
		t.Fatalf("want max 1 open/day block, got %+v", sigs)
	}
}

func TestOvernightFadeFridayWeekendEntryAndSundayForceExit(t *testing.T) {
	s := NewOvernightFade(OvernightFadeConfig{
		Qty: "0.001", Leverage: 5,
		LargeMoveBPS: 100,
		FridayThresholdMult: 0.85,
		FridaySizeMult:      1.15,
		WeekendEntry:        boolPtr(true),
		SundayExitHourET:    20,
		SundayExitMinET:     0,
		MaxOpensPerDay:      1,
		CooldownSec: -1, LossCooldownSec: -1,
		UseLeadDay: boolPtr(false),
	})
	loc, err := usstock.NewYorkLocation()
	if err != nil {
		t.Fatal(err)
	}
	fri := fixedWeekdayET(loc, time.Friday, 16, 0)
	sat := fri.AddDate(0, 0, 1)
	sat = time.Date(sat.Year(), sat.Month(), sat.Day(), 14, 0, 0, 0, loc) // after Sat 00:00 ET
	s.SeedPriorCrypto("BTCUSDT", fri.Format("2006-01-02"), 200)            // 200 >= 100*0.85

	ctx := context.Background()
	sigs, err := s.OnMark(ctx, exchange.MarkPrice{Symbol: "BTCUSDT", Price: "100000", EventTime: sat})
	if err != nil {
		t.Fatal(err)
	}
	if len(sigs) != 1 || sigs[0].Side != exchange.SideSell {
		t.Fatalf("want weekend fade short, got %+v", sigs)
	}
	if sigs[0].Qty != "0.00115" {
		t.Fatalf("want friday size mult qty 0.00115, got %s", sigs[0].Qty)
	}

	// Sunday 20:00 ET → force exit.
	sun := sat.AddDate(0, 0, 1)
	cutoff := time.Date(sun.Year(), sun.Month(), sun.Day(), 20, 0, 0, 0, loc)
	exit, err := s.OnMark(ctx, exchange.MarkPrice{Symbol: "BTCUSDT", Price: "99500", EventTime: cutoff})
	if err != nil {
		t.Fatal(err)
	}
	if len(exit) != 1 || !exit[0].ReduceOnly || !exit[0].ForceClose {
		t.Fatalf("want force_exit_sunday_evening, got %+v", exit)
	}
	if exit[0].Reason != "force_exit_sunday_evening" {
		t.Fatalf("reason=%q", exit[0].Reason)
	}
	if exit[0].Side != exchange.SideBuy { // close short
		t.Fatalf("want buy to cover short, got %s", exit[0].Side)
	}

	// No second force / no re-open after exit.
	again, err := s.OnMark(ctx, exchange.MarkPrice{Symbol: "BTCUSDT", Price: "99400", EventTime: cutoff.Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if len(again) != 0 {
		t.Fatalf("want idle after force exit, got %+v", again)
	}
}

func TestOvernightFadeOutsideEntryWindow(t *testing.T) {
	s := NewOvernightFade(OvernightFadeConfig{
		Qty: "0.001", Leverage: 5,
		LargeMoveBPS: 100,
		EntryStartMin: 0, EntryEndMin: 60,
		MaxOpensPerDay: 1,
		CooldownSec: -1, LossCooldownSec: -1,
		UseLeadDay: boolPtr(false),
	})
	loc, err := usstock.NewYorkLocation()
	if err != nil {
		t.Fatal(err)
	}
	now := fixedWeekdayET(loc, time.Wednesday, 14, 0)
	prior := now.AddDate(0, 0, -1).Format("2006-01-02")
	s.SeedPriorCrypto("BTCUSDT", prior, 300)

	sigs, err := s.OnMark(context.Background(), exchange.MarkPrice{
		Symbol: "BTCUSDT", Price: "100000", EventTime: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sigs) != 0 {
		t.Fatalf("want idle outside entry window, got %+v", sigs)
	}
}

func TestOvernightFadeRTHCloseEntry(t *testing.T) {
	s := NewOvernightFade(OvernightFadeConfig{
		Qty: "0.001", Leverage: 5,
		LargeMoveBPS: 100,
		CloseEntry: boolPtr(true), CloseWindowMin: 15,
		MaxOpensPerDay: 1,
		CooldownSec: -1, LossCooldownSec: -1,
		UseLeadDay: boolPtr(false),
	})
	loc, err := usstock.NewYorkLocation()
	if err != nil {
		t.Fatal(err)
	}
	// Wednesday 16:05 ET — inside close window; same-day large up → fade short.
	now := fixedWeekdayET(loc, time.Wednesday, 16, 5)
	day := now.Format("2006-01-02")
	s.SeedCryptoDayOpen("BTCUSDT", day, 100000)

	sigs, err := s.OnMark(context.Background(), exchange.MarkPrice{
		Symbol: "BTCUSDT", Price: "102500", EventTime: now, // +250 bps
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sigs) != 1 || sigs[0].Side != exchange.SideSell {
		t.Fatalf("want rth_close fade short, got %+v", sigs)
	}
	if !containsStr(sigs[0].Reason, "mode=rth_close") {
		t.Fatalf("reason should mark rth_close: %s", sigs[0].Reason)
	}

	// One-shot: next-day window must not re-enter same source day.
	thu := now.AddDate(0, 0, 1)
	thu = time.Date(thu.Year(), thu.Month(), thu.Day(), 10, 0, 0, 0, loc)
	s.SeedPriorCrypto("BTCUSDT", day, 250)
	again, err := s.OnMark(context.Background(), exchange.MarkPrice{
		Symbol: "BTCUSDT", Price: "102000", EventTime: thu,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(again) != 0 {
		t.Fatalf("want one-shot (no next-day re-entry after close fade), got %+v", again)
	}
}

func TestOvernightFadeAdaptiveNasdaqThreshold(t *testing.T) {
	s := NewOvernightFade(OvernightFadeConfig{
		Qty: "0.001", Leverage: 5,
		LeadMoveBPS: 200, LeadCalmBPS: 50, LeadCalmTriggerBPS: 100, LeadLookbackDays: 3,
		EntryStartMin: 0, EntryEndMin: 90,
		MaxOpensPerDay: 1,
		CooldownSec: -1, LossCooldownSec: -1,
		UseCryptoDay: boolPtr(false),
	})
	loc, err := usstock.NewYorkLocation()
	if err != nil {
		t.Fatal(err)
	}
	now := fixedWeekdayET(loc, time.Thursday, 10, 0)
	// Prior 3 calm days (<0.5%), move day +1.2% → should arm (calm trigger).
	d0 := now.AddDate(0, 0, -4).Format("2006-01-02")
	d1 := now.AddDate(0, 0, -3).Format("2006-01-02")
	d2 := now.AddDate(0, 0, -2).Format("2006-01-02")
	move := now.AddDate(0, 0, -1).Format("2006-01-02")
	s.SeedLeadHistory([]string{d0, d1, d2}, []float64{20, -30, 40})
	s.SeedPriorLead(move, 120) // 1.2% > 1% calm trigger; would fail 2% default

	sigs, err := s.OnMark(context.Background(), exchange.MarkPrice{
		Symbol: "BTCUSDT", Price: "100000", EventTime: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sigs) != 1 || sigs[0].Side != exchange.SideSell {
		t.Fatalf("want calm-regime fade on 1.2%% Nasdaq day, got %+v", sigs)
	}

	// Reset: prior has a ≥1% day → still need >2%; 1.2% must NOT arm.
	s2 := NewOvernightFade(OvernightFadeConfig{
		Qty: "0.001", Leverage: 5,
		LeadMoveBPS: 200, LeadCalmBPS: 50, LeadCalmTriggerBPS: 100, LeadLookbackDays: 3,
		EntryStartMin: 0, EntryEndMin: 90,
		MaxOpensPerDay: 1,
		CooldownSec: -1, LossCooldownSec: -1,
		UseCryptoDay: boolPtr(false),
	})
	s2.SeedLeadHistory([]string{d0, d1, d2}, []float64{20, 120, 40}) // mid day 1.2% ≥1%
	s2.SeedPriorLead(move, 120)
	sigs2, err := s2.OnMark(context.Background(), exchange.MarkPrice{
		Symbol: "BTCUSDT", Price: "100000", EventTime: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sigs2) != 0 {
		t.Fatalf("want reject 1.2%% when prior had ≥1%% day, got %+v", sigs2)
	}

	// Same volatile prior, but today 2.1% → arm.
	s3 := NewOvernightFade(OvernightFadeConfig{
		Qty: "0.001", Leverage: 5,
		LeadMoveBPS: 200, LeadCalmBPS: 50, LeadCalmTriggerBPS: 100, LeadLookbackDays: 3,
		EntryStartMin: 0, EntryEndMin: 90,
		MaxOpensPerDay: 1,
		CooldownSec: -1, LossCooldownSec: -1,
		UseCryptoDay: boolPtr(false),
	})
	s3.SeedLeadHistory([]string{d0, d1, d2}, []float64{20, 120, 40})
	s3.SeedPriorLead(move, 210)
	sigs3, err := s3.OnMark(context.Background(), exchange.MarkPrice{
		Symbol: "BTCUSDT", Price: "100000", EventTime: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sigs3) != 1 {
		t.Fatalf("want fade when |r|>2%% even after volatile prior, got %+v", sigs3)
	}
}

func TestOvernightFadeName(t *testing.T) {
	if NewOvernightFade(OvernightFadeConfig{}).Name() != "overnight_fade" {
		t.Fatal("bad name")
	}
	of := NewOvernightFade(OvernightFadeConfig{})
	if of.cfg.LeadMoveBPS != 200 || of.cfg.LeadCalmBPS != 50 || of.cfg.LeadCalmTriggerBPS != 100 ||
		of.cfg.SundayExitHourET != 20 || of.cfg.MaxOpensPerDay != 1 || of.cfg.CloseWindowMin != 15 {
		t.Fatalf("defaults unexpected: %+v", of.cfg)
	}
}

func containsStr(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || len(sub) == 0 ||
		(func() bool {
			for i := 0; i+len(sub) <= len(s); i++ {
				if s[i:i+len(sub)] == sub {
					return true
				}
			}
			return false
		})())
}

func fixedWeekdayET(loc *time.Location, want time.Weekday, hour, min int) time.Time {
	base := time.Date(2026, 11, 9, hour, min, 0, 0, loc) // Mon
	for i := 0; i < 14; i++ {
		d := base.AddDate(0, 0, i)
		if d.Weekday() == want {
			return time.Date(d.Year(), d.Month(), d.Day(), hour, min, 0, 0, loc)
		}
	}
	return base
}
