package strategy

import (
	"context"
	"testing"
	"time"

	"ai-trade/internal/config"
	"ai-trade/internal/exchange"
	"ai-trade/internal/exchange/usstock"
)

func TestUSSessionTrackIdleOutsideSession(t *testing.T) {
	s := NewUSSessionTrack(USSessionTrackConfig{Qty: "0.001", Leverage: 100, CooldownSec: -1, LossCooldownSec: -1})
	s.SetLead(usstock.LeadSnapshot{
		SessionOpen:  false,
		Bias:         usstock.BiasLong,
		AvgReturnBPS: 20,
	})
	sigs, err := s.OnMark(context.Background(), exchange.MarkPrice{
		Symbol: "BTCUSDT", Price: "100000", EventTime: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sigs) != 0 {
		t.Fatalf("want idle outside RTH, got %+v", sigs)
	}
}

func TestUSSessionTrackLongLead(t *testing.T) {
	s := NewUSSessionTrack(USSessionTrackConfig{Qty: "0.002", Leverage: 50, CooldownSec: -1, LossCooldownSec: -1})
	s.SetLead(usstock.LeadSnapshot{
		SessionOpen:  true,
		SessionLabel: "rth",
		Bias:         usstock.BiasLong,
		AvgReturnBPS: 18.5,
		Symbols: []usstock.SymbolMove{
			{Symbol: "SPY", Price: 500, ReturnBPS: 20},
			{Symbol: "QQQ", Price: 400, ReturnBPS: 17},
		},
	})
	sigs, err := s.OnMark(context.Background(), exchange.MarkPrice{
		Symbol: "BTCUSDT", Price: "100000", EventTime: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sigs) != 1 {
		t.Fatalf("want 1 signal, got %d", len(sigs))
	}
	if sigs[0].Side != exchange.SideBuy {
		t.Fatalf("side=%s", sigs[0].Side)
	}
	if !sigs[0].MoveKnown || sigs[0].MoveFrac <= 0 {
		t.Fatalf("moveFrac=%v known=%v", sigs[0].MoveFrac, sigs[0].MoveKnown)
	}
	if sigs[0].Qty != "0.002" || sigs[0].Leverage != 50 {
		t.Fatalf("qty/lev %+v", sigs[0])
	}
	// Same bias again → no re-fire.
	sigs2, _ := s.OnMark(context.Background(), exchange.MarkPrice{
		Symbol: "BTCUSDT", Price: "100000", EventTime: time.Now().Add(time.Second),
	})
	if len(sigs2) != 0 {
		t.Fatal("expected no re-fire same bias")
	}
}

func TestUSSessionTrackShortLead(t *testing.T) {
	s := NewUSSessionTrack(USSessionTrackConfig{CooldownSec: -1, LossCooldownSec: -1})
	s.SetLead(usstock.LeadSnapshot{
		SessionOpen: true, Bias: usstock.BiasShort, AvgReturnBPS: -22,
		Symbols: []usstock.SymbolMove{{Symbol: "SPY", ReturnBPS: -22}},
	})
	sigs, err := s.OnMark(context.Background(), exchange.MarkPrice{
		Symbol: "ETHUSDT", Price: "3500", EventTime: time.Now(),
	})
	if err != nil || len(sigs) != 1 || sigs[0].Side != exchange.SideSell {
		t.Fatalf("sigs=%+v err=%v", sigs, err)
	}
}

func TestNewFromConfigUSSessionTrack(t *testing.T) {
	s, err := NewFromConfig(config.StrategyConfig{Name: "us_session_track", Qty: "0.001", Leverage: 100})
	if err != nil {
		t.Fatal(err)
	}
	if s.Name() != "us_session_track" {
		t.Fatalf("name=%s", s.Name())
	}
}
