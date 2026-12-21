package steering

import (
	"testing"

	"ai-trade/internal/exchange"
	"ai-trade/internal/signals/news"
	"ai-trade/internal/signals/polymarket"
)

func TestConflictsOpen(t *testing.T) {
	cases := []struct {
		bias Bias
		side exchange.Side
		want bool
	}{
		{BiasShort, exchange.SideBuy, true},
		{BiasShort, exchange.SideSell, false},
		{BiasLong, exchange.SideSell, true},
		{BiasLong, exchange.SideBuy, false},
		{BiasNeutral, exchange.SideBuy, false},
		{BiasNeutral, exchange.SideSell, false},
		{"", exchange.SideBuy, false},
	}
	for _, tc := range cases {
		if got := ConflictsOpen(tc.bias, tc.side); got != tc.want {
			t.Fatalf("ConflictsOpen(%q,%q)=%v want %v", tc.bias, tc.side, got, tc.want)
		}
	}
}

func TestEvaluateAlignedBullish(t *testing.T) {
	p := Policy{Cfg: DefaultConfig()}
	items := []news.Item{
		{Headline: "Bitcoin surges on ETF inflows", Score: 0.5, Sentiment: news.Bullish},
		{Headline: "BTC rally continues", Score: 0.4, Sentiment: news.Bullish},
	}
	markets := []polymarket.Market{
		{ID: "1", Title: "Bitcoin above $100k?", YesPrice: 0.7, Volume: 1e6},
	}
	d := p.Evaluate(items, markets)
	if d.Bias != BiasLong || !d.Aligned {
		t.Fatalf("%+v", d)
	}
	if !d.Enabled["poly_news"] || d.Weights["poly_news"] <= 0 {
		t.Fatalf("poly_news not enabled: %+v", d)
	}
	if d.SizeMultiplier < 1 {
		t.Fatalf("size %v", d.SizeMultiplier)
	}
}

func TestEvaluateNeutral(t *testing.T) {
	p := Policy{Cfg: DefaultConfig()}
	d := p.Evaluate(nil, nil)
	if d.Bias != BiasNeutral {
		t.Fatalf("%+v", d)
	}
	if d.Enabled["poly_news"] {
		t.Fatal("poly_news should be off when neutral")
	}
}

func TestEvaluateConflictDampens(t *testing.T) {
	p := Policy{Cfg: DefaultConfig()}
	items := []news.Item{
		{Headline: "Bitcoin surges", Score: 0.5, Sentiment: news.Bullish},
	}
	markets := []polymarket.Market{
		{ID: "1", Title: "Bitcoin crash below 10k?", YesPrice: 0.2, Volume: 2e6},
	}
	d := p.Evaluate(items, markets)
	if !d.Conflict {
		t.Fatalf("want conflict, got %+v", d)
	}
	if d.Bias != BiasNeutral {
		t.Fatalf("conflict should force neutral bias, got %+v", d)
	}
	if d.Enabled["poly_news"] {
		t.Fatal("poly_news should be off on conflict")
	}
	if d.SizeMultiplier > p.Cfg.SizeMultMin+0.01 && d.SizeMultiplier > 0.8 {
		// dampened toward min; allow some room above min
		if d.SizeMultiplier >= 1.0 {
			t.Fatalf("size should be dampened, got %v", d.SizeMultiplier)
		}
	}
}

func TestObserveOnlyOdds(t *testing.T) {
	cfg := DefaultConfig()
	cfg.PolyObserveOnly = true
	p := Policy{Cfg: cfg}
	markets := []polymarket.Market{{Title: "Bitcoin dip to 40000?", YesPrice: .02}, {Title: "Bitcoin reach 250000?", YesPrice: .01}}
	d := p.Evaluate(nil, markets)
	if d.Bias != BiasNeutral || d.PolyTag != news.Neutral || d.PolyObservedTag != news.Bearish || d.PolyYesAvg >= .03 || d.SizeMultiplier != 1 || d.Enabled["poly_news"] {
		t.Fatalf("unexpected odds policy: %+v", d)
	}
	items := []news.Item{{Score: .5, Sentiment: news.Bullish}}
	with, without := p.Evaluate(items, markets), p.Evaluate(items, nil)
	if with.Bias != BiasLong || with.Conflict || with.SizeMultiplier != without.SizeMultiplier {
		t.Fatal("observed odds affected news")
	}
}
