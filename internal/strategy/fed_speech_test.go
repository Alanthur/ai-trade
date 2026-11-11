package strategy

import (
	"context"
	"strings"
	"testing"
	"time"

	"ai-trade/internal/exchange"
	"ai-trade/internal/strategy/steering"
)

func TestDetectFedChairSpeechHawkDove(t *testing.T) {
	tone, hit, ok := detectFedChairSpeech([]string{
		"Powell speaks: Fed chair sounds hawkish on sticky inflation [bearish]",
	})
	if !ok || tone >= 0 || hit == "" {
		t.Fatalf("want hawkish short, ok=%v tone=%d hit=%q", ok, tone, hit)
	}
	tone2, _, ok2 := detectFedChairSpeech([]string{
		"Powell remarks signal dovish rate-cut path after inflation cooling",
	})
	if !ok2 || tone2 <= 0 {
		t.Fatalf("want dovish long, ok=%v tone=%d", ok2, tone2)
	}
	_, _, ok3 := detectFedChairSpeech([]string{"Bitcoin ETF inflows surge"})
	if ok3 {
		t.Fatal("non-Fed headline must not trigger")
	}
}

func TestMacroEventScalpLiveFedSpeech(t *testing.T) {
	loc := time.FixedZone("EST", -5*3600)
	now := time.Date(2026, 11, 11, 10, 15, 0, 0, loc)
	s := NewMacroEventScalp(MacroEventScalpConfig{
		PostWindowSec: 900, MaxHoldSec: 600, SpeechWindowSec: 1200,
		EnableFedSpeech: boolPtrTrue(), RequireSpeechTone: boolPtrTrue(),
	})
	s.SeedCalendar(nil, "empty") // force live path
	s.SetDecision(steering.Decision{
		Bias:    steering.BiasNeutral,
		TopNews: []string{"Fed Chair Powell speaks, sounds hawkish on rates [bearish]"},
	})
	sigs, err := s.OnMark(context.Background(), exchange.MarkPrice{
		Symbol: exchange.Symbol("BTCUSDT"), Price: "100000", EventTime: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sigs) != 1 || sigs[0].Side != exchange.SideSell {
		t.Fatalf("want short on hawkish Powell speech, got %+v", sigs)
	}
	if !strings.Contains(sigs[0].Reason, "FED_SPEECH") && !strings.Contains(sigs[0].Reason, "fed_speech") {
		t.Fatalf("reason should cite fed speech: %s", sigs[0].Reason)
	}
}

func boolPtrTrue() *bool { v := true; return &v }
