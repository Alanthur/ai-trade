package strategy

import (
	"context"
	"testing"
	"time"

	"ai-trade/internal/exchange"
	"ai-trade/internal/exchange/usstock"
	"ai-trade/internal/signals/macrocal"
	"ai-trade/internal/strategy/steering"
)

func TestMacroEventScalpOpenAndTimeStop(t *testing.T) {
	loc := time.FixedZone("EST", -5*3600)
	rel := time.Date(2026, 11, 13, 8, 30, 0, 0, loc)
	s := NewMacroEventScalp(MacroEventScalpConfig{
		Qty: "0.001", Leverage: 100,
		PostWindowSec: 900, PrePadSec: 30, MaxHoldSec: 60,
		RequireLeadConfirm: boolPtrFalse(),
	})
	s.SeedCalendar([]macrocal.Event{{
		ID: "cpi-20261113", Kind: macrocal.KindCPI, Title: "CPI test",
		AtET: rel, AtETRaw: "2026-11-13T08:30",
	}}, "test")
	s.SetDecision(steering.Decision{
		Bias:      steering.BiasShort,
		NewsScore: -0.4,
		Aligned:   true,
		TopNews:   []string{"US CPI hotter than expected [bearish]"},
	})

	markAt := rel.Add(2 * time.Minute)
	sigs, err := s.OnMark(context.Background(), exchange.MarkPrice{
		Symbol: exchange.Symbol("BTCUSDT"), Price: "100000", EventTime: markAt,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sigs) != 1 || sigs[0].Side != exchange.SideSell || sigs[0].ReduceOnly {
		t.Fatalf("want short open, got %+v", sigs)
	}

	// Second symbol same event → blocked by one-shot / one-symbol.
	sigs2, _ := s.OnMark(context.Background(), exchange.MarkPrice{
		Symbol: exchange.Symbol("ETHUSDT"), Price: "3000", EventTime: markAt.Add(time.Second),
	})
	if len(sigs2) != 0 {
		t.Fatalf("expected no second open, got %+v", sigs2)
	}

	// Time stop after MaxHoldSec.
	stopAt := markAt.Add(61 * time.Second)
	sigs3, _ := s.OnMark(context.Background(), exchange.MarkPrice{
		Symbol: exchange.Symbol("BTCUSDT"), Price: "100000", EventTime: stopAt,
	})
	if len(sigs3) != 1 || !sigs3[0].ForceClose || !sigs3[0].ReduceOnly {
		t.Fatalf("want force time stop, got %+v", sigs3)
	}
	if sigs3[0].Side != exchange.SideBuy {
		t.Fatalf("close side want buy, got %s", sigs3[0].Side)
	}
}

func TestMacroEventScalpNoDecisionNoOp(t *testing.T) {
	loc := time.FixedZone("EST", -5*3600)
	rel := time.Date(2026, 11, 13, 8, 30, 0, 0, loc)
	s := NewMacroEventScalp(MacroEventScalpConfig{PostWindowSec: 900, MaxHoldSec: 600})
	s.SeedCalendar([]macrocal.Event{{
		ID: "cpi-x", Kind: macrocal.KindCPI, Title: "CPI", AtET: rel, AtETRaw: "2026-11-13T08:30",
	}}, "test")
	sigs, err := s.OnMark(context.Background(), exchange.MarkPrice{
		Symbol: exchange.Symbol("BTCUSDT"), Price: "1", EventTime: rel.Add(time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sigs) != 0 {
		t.Fatalf("without steering decision must no-op, got %+v", sigs)
	}
}

func TestMacroEventScalpLeadConfirmRequired(t *testing.T) {
	loc := time.FixedZone("EST", -5*3600)
	rel := time.Date(2026, 12, 9, 14, 0, 0, 0, loc)
	req := true
	s := NewMacroEventScalp(MacroEventScalpConfig{
		PostWindowSec: 900, MaxHoldSec: 600, RequireLeadConfirm: &req, LeadConfirmBPS: 8,
	})
	s.SeedCalendar([]macrocal.Event{{
		ID: "fomc-x", Kind: macrocal.KindFOMC, Title: "FOMC", AtET: rel, AtETRaw: "2026-12-09T14:00",
	}}, "test")
	s.SetDecision(steering.Decision{Bias: steering.BiasLong, NewsScore: 0.5})
	// No lead yet → skip.
	sigs, _ := s.OnMark(context.Background(), exchange.MarkPrice{
		Symbol: exchange.Symbol("BTCUSDT"), Price: "1", EventTime: rel.Add(time.Minute),
	})
	if len(sigs) != 0 {
		t.Fatalf("want skip without lead, got %+v", sigs)
	}
	s.SetLead(usstock.LeadSnapshot{AvgReturnBPS: 12, Bias: usstock.BiasLong, At: rel})
	sigs2, _ := s.OnMark(context.Background(), exchange.MarkPrice{
		Symbol: exchange.Symbol("BTCUSDT"), Price: "1", EventTime: rel.Add(2 * time.Minute),
	})
	if len(sigs2) != 1 || sigs2[0].Side != exchange.SideBuy {
		t.Fatalf("want long with lead confirm, got %+v", sigs2)
	}
}

func TestMacroHeadlineBias(t *testing.T) {
	dir, hit := macroHeadlineBias([]string{"US CPI hotter than expected sparks selloff"}, macrocal.KindCPI)
	if dir >= 0 || hit == "" {
		t.Fatalf("hotter CPI → short, got dir=%d hit=%q", dir, hit)
	}
	dir2, _ := macroHeadlineBias([]string{"Cooler inflation boosts rate-cut bets"}, macrocal.KindCPI)
	if dir2 <= 0 {
		t.Fatalf("cooler CPI → long, got %d", dir2)
	}
}

func boolPtrFalse() *bool { f := false; return &f }
