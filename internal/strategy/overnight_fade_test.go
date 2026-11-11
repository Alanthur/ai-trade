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
		CooldownSec: -1, LossCooldownSec: -1,
		UseLeadDay: boolPtr(false),
	})
	loc, err := usstock.NewYorkLocation()
	if err != nil {
		t.Fatal(err)
	}
	// Wednesday entry after Tuesday large up move.
	now := fixedWeekdayET(loc, time.Wednesday, 9, 45)
	prior := now.AddDate(0, 0, -1).Format("2006-01-02")
	s.SeedPriorCrypto("BTCUSDT", prior, 180) // +1.8%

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

func TestOvernightFadeFadesPriorDownDay(t *testing.T) {
	s := NewOvernightFade(OvernightFadeConfig{
		Qty: "0.001", Leverage: 5,
		LargeMoveBPS: 100,
		EntryStartMin: 0, EntryEndMin: 90,
		CooldownSec: -1, LossCooldownSec: -1,
		UseLeadDay: boolPtr(false),
	})
	loc, err := usstock.NewYorkLocation()
	if err != nil {
		t.Fatal(err)
	}
	now := fixedWeekdayET(loc, time.Thursday, 10, 0)
	prior := now.AddDate(0, 0, -1).Format("2006-01-02")
	s.SeedPriorCrypto("ETHUSDT", prior, -160)

	sigs, err := s.OnMark(context.Background(), exchange.MarkPrice{
		Symbol: "ETHUSDT", Price: "3500", EventTime: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sigs) != 1 || sigs[0].Side != exchange.SideBuy {
		t.Fatalf("want fade long after down day, got %+v", sigs)
	}
}

func TestOvernightFadeIgnoresSmallMove(t *testing.T) {
	s := NewOvernightFade(OvernightFadeConfig{
		Qty: "0.001", Leverage: 5,
		LargeMoveBPS: 150,
		EntryStartMin: 0, EntryEndMin: 90,
		CooldownSec: -1, LossCooldownSec: -1,
		UseLeadDay: boolPtr(false),
	})
	loc, err := usstock.NewYorkLocation()
	if err != nil {
		t.Fatal(err)
	}
	now := fixedWeekdayET(loc, time.Tuesday, 10, 0)
	prior := now.AddDate(0, 0, -1).Format("2006-01-02")
	s.SeedPriorCrypto("BTCUSDT", prior, 80) // below 150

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

func TestOvernightFadeFridayWeekendEntry(t *testing.T) {
	s := NewOvernightFade(OvernightFadeConfig{
		Qty: "0.001", Leverage: 5,
		LargeMoveBPS: 100,
		FridayThresholdMult: 0.75,
		FridaySizeMult: 1.25,
		WeekendEntry: boolPtr(true),
		CooldownSec: -1, LossCooldownSec: -1,
		UseLeadDay: boolPtr(false),
	})
	loc, err := usstock.NewYorkLocation()
	if err != nil {
		t.Fatal(err)
	}
	// Saturday after Friday large up.
	fri := fixedWeekdayET(loc, time.Friday, 16, 0)
	sat := fri.AddDate(0, 0, 1)
	sat = time.Date(sat.Year(), sat.Month(), sat.Day(), 14, 0, 0, 0, loc)
	s.SeedPriorCrypto("BTCUSDT", fri.Format("2006-01-02"), 120) // 120 >= 100*0.75

	sigs, err := s.OnMark(context.Background(), exchange.MarkPrice{
		Symbol: "BTCUSDT", Price: "100000", EventTime: sat,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sigs) != 1 || sigs[0].Side != exchange.SideSell {
		t.Fatalf("want weekend fade short, got %+v", sigs)
	}
	// Friday size boost 1.25 × 0.001
	if sigs[0].Qty != "0.00125" {
		t.Fatalf("want friday size mult qty 0.00125, got %s", sigs[0].Qty)
	}
}

func TestOvernightFadeOutsideEntryWindow(t *testing.T) {
	s := NewOvernightFade(OvernightFadeConfig{
		Qty: "0.001", Leverage: 5,
		LargeMoveBPS: 100,
		EntryStartMin: 0, EntryEndMin: 60,
		CooldownSec: -1, LossCooldownSec: -1,
		UseLeadDay: boolPtr(false),
	})
	loc, err := usstock.NewYorkLocation()
	if err != nil {
		t.Fatal(err)
	}
	now := fixedWeekdayET(loc, time.Wednesday, 14, 0) // past 90? past 60 min window
	prior := now.AddDate(0, 0, -1).Format("2006-01-02")
	s.SeedPriorCrypto("BTCUSDT", prior, 200)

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

func TestOvernightFadeLeadSource(t *testing.T) {
	s := NewOvernightFade(OvernightFadeConfig{
		Qty: "0.001", Leverage: 5,
		LeadMoveBPS: 50,
		EntryStartMin: 0, EntryEndMin: 90,
		CooldownSec: -1, LossCooldownSec: -1,
		UseCryptoDay: boolPtr(false),
	})
	loc, err := usstock.NewYorkLocation()
	if err != nil {
		t.Fatal(err)
	}
	now := fixedWeekdayET(loc, time.Tuesday, 9, 50)
	prior := now.AddDate(0, 0, -1).Format("2006-01-02")
	s.SeedPriorLead(prior, -95) // large down lead → fade long

	sigs, err := s.OnMark(context.Background(), exchange.MarkPrice{
		Symbol: "BTCUSDT", Price: "100000", EventTime: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sigs) != 1 || sigs[0].Side != exchange.SideBuy {
		t.Fatalf("want lead fade long, got %+v", sigs)
	}
}

func TestOvernightFadeName(t *testing.T) {
	if NewOvernightFade(OvernightFadeConfig{}).Name() != "overnight_fade" {
		t.Fatal("bad name")
	}
}

func fixedWeekdayET(loc *time.Location, want time.Weekday, hour, min int) time.Time {
	// Anchor near a known 2026 date and walk forward.
	base := time.Date(2026, 11, 9, hour, min, 0, 0, loc) // Mon
	for i := 0; i < 14; i++ {
		d := base.AddDate(0, 0, i)
		if d.Weekday() == want {
			return time.Date(d.Year(), d.Month(), d.Day(), hour, min, 0, 0, loc)
		}
	}
	return base
}
