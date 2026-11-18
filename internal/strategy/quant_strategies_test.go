package strategy

import (
	"context"
	"fmt"
	"testing"

	"ai-trade/internal/config"
	"ai-trade/internal/exchange"
)

func TestIndicatorsRSIEMABollMACD(t *testing.T) {
	closes := make([]float64, 40)
	for i := range closes {
		closes[i] = 100 + float64(i%5)*0.1
	}
	// Down stretch → RSI should be low-ish relative to flat.
	down := append([]float64{}, closes...)
	for i := 0; i < 10; i++ {
		down = append(down, 100-float64(i)*0.5)
	}
	rsi := rsiWilder(down, 14)
	if rsi <= 0 || rsi >= 100 {
		t.Fatalf("rsi out of range: %v", rsi)
	}

	ema := emaLast(closes, 10)
	if ema <= 0 {
		t.Fatal("ema warm expected")
	}

	mid, up, lo, bw := bollingerLast(closes, 20, 2)
	if mid <= 0 || up <= lo || bw <= 0 {
		t.Fatalf("bollinger mid=%v up=%v lo=%v bw=%v", mid, up, lo, bw)
	}

	macd, sig, hist := macdLast(closes, 12, 26, 9)
	if macd == 0 && sig == 0 && hist == 0 && len(closes) >= 35 {
		t.Fatal("macd should be warm")
	}
}

func TestRSIReversionOversold(t *testing.T) {
	s := NewRSIReversion(RSIReversionConfig{
		Qty: "0.001", Leverage: 5, RSIPeriod: 5, Oversold: 40, Overbought: 80,
		CooldownSec: -1, LossCooldownSec: -1, DisableRegimeGate: true,
	})
	// Falling series → low RSI → buy
	seed := []float64{110, 108, 106, 104, 102, 100}
	s.SeedCloses("BTCUSDT", seed)
	ctx := context.Background()
	sigs, err := s.OnKline(ctx, exchange.Kline{
		Symbol: "BTCUSDT", Interval: exchange.Interval1m,
		Close: "98", Closed: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sigs) != 1 || sigs[0].Side != exchange.SideBuy {
		t.Fatalf("want RSI oversold buy, got %+v (rsi path)", sigs)
	}
}

func TestBollingerBounceLower(t *testing.T) {
	s := NewBollingerBounce(BollingerBounceConfig{
		Qty: "0.001", Leverage: 5, Period: 5, StdDev: 1.0, MinBandwidth: 0.001,
		CooldownSec: -1, LossCooldownSec: -1, DisableRegimeGate: true,
	})
	// Stable then spike down below lower band
	s.SeedCloses("ETHUSDT", []float64{100, 100, 100, 100})
	ctx := context.Background()
	sigs, err := s.OnKline(ctx, exchange.Kline{
		Symbol: "ETHUSDT", Interval: exchange.Interval1m,
		Close: "90", Closed: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sigs) != 1 || sigs[0].Side != exchange.SideBuy {
		t.Fatalf("want boll lower bounce buy, got %+v", sigs)
	}
}

func TestBollingerBounceSkipNarrowBand(t *testing.T) {
	s := NewBollingerBounce(BollingerBounceConfig{
		Qty: "0.001", Leverage: 5, Period: 5, StdDev: 2, MinBandwidth: 0.5, // absurdly wide floor
		CooldownSec: -1, LossCooldownSec: -1, DisableRegimeGate: true,
	})
	s.SeedCloses("ETHUSDT", []float64{100, 100.1, 99.9, 100})
	ctx := context.Background()
	sigs, err := s.OnKline(ctx, exchange.Kline{
		Symbol: "ETHUSDT", Interval: exchange.Interval1m,
		Close: "99", Closed: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sigs) != 0 {
		t.Fatalf("want skip on narrow bandwidth, got %+v", sigs)
	}
}

func TestEMACrossGolden(t *testing.T) {
	s := NewEMACross(EMACrossConfig{
		Qty: "0.001", Leverage: 5, FastPeriod: 3, SlowPeriod: 5,
		CooldownSec: -1, LossCooldownSec: -1, DisableRegimeGate: true,
	})
	s.SeedCloses("BTCUSDT", []float64{10, 9, 8, 7, 6})
	ctx := context.Background()
	var got []Signal
	for _, c := range []float64{8, 10, 12} {
		sigs, err := s.OnKline(ctx, exchange.Kline{
			Symbol: "BTCUSDT", Interval: exchange.Interval1m,
			Close: fmt.Sprintf("%.4f", c), Closed: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, sigs...)
	}
	if len(got) == 0 || got[0].Side != exchange.SideBuy {
		t.Fatalf("want ema golden buy, got %+v", got)
	}
}

func TestMACDCrossFlip(t *testing.T) {
	s := NewMACDCross(MACDCrossConfig{
		Qty: "0.001", Leverage: 5, FastPeriod: 3, SlowPeriod: 5, SignalPeriod: 3,
		RequireZeroSide: false,
		CooldownSec: -1, LossCooldownSec: -1, DisableRegimeGate: true,
	})
	ctx := context.Background()
	var got []Signal
	// Feed declining bars first (establish negative hist without SeedCloses),
	// then a sharp rally so hist flips negative → positive.
	for i := 0; i < 25; i++ {
		px := 120 - float64(i)*2
		sigs, err := s.OnKline(ctx, exchange.Kline{
			Symbol: "BTCUSDT", Interval: exchange.Interval1m,
			Close: fmt.Sprintf("%.4f", px), Closed: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, sigs...)
	}
	for i := 0; i < 20; i++ {
		px := 70 + float64(i)*5
		sigs, err := s.OnKline(ctx, exchange.Kline{
			Symbol: "BTCUSDT", Interval: exchange.Interval1m,
			Close: fmt.Sprintf("%.4f", px), Closed: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, sigs...)
	}
	if len(got) == 0 {
		t.Fatal("want at least one MACD cross signal")
	}
}

func TestDonchianBreakoutUp(t *testing.T) {
	s := NewDonchianBreakout(DonchianBreakoutConfig{
		Qty: "0.001", Leverage: 5, Period: 3, BreakoutBPS: 0,
		CooldownSec: -1, LossCooldownSec: -1, DisableRegimeGate: true,
	})
	s.SeedBars("BTCUSDT",
		[]float64{101, 102, 103},
		[]float64{99, 98, 97},
		[]float64{100, 100, 100},
	)
	ctx := context.Background()
	sigs, err := s.OnKline(ctx, exchange.Kline{
		Symbol: "BTCUSDT", Interval: exchange.Interval1m,
		High: "105", Low: "100", Close: "104", Closed: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sigs) != 1 || sigs[0].Side != exchange.SideBuy {
		t.Fatalf("want donchian breakout buy, got %+v", sigs)
	}
}

func TestDonchianMultiWindowVote(t *testing.T) {
	// Need 2 of 3 windows (3,5,8). Early spike elevates only the long window.
	s := NewDonchianBreakout(DonchianBreakoutConfig{
		Qty: "0.001", Leverage: 5, Period: 5,
		VotePeriods: []int{3, 5, 8}, VoteMin: 2, BreakoutBPS: 0,
		CooldownSec: -1, LossCooldownSec: -1, DisableRegimeGate: true,
	})
	highs := []float64{120, 100, 100, 100, 100, 100, 100, 100}
	lows := []float64{90, 90, 90, 90, 90, 90, 90, 90}
	closes := []float64{100, 100, 100, 100, 100, 100, 100, 100}
	s.SeedBars("BTCUSDT", highs, lows, closes)
	ctx := context.Background()
	// Close 101 breaks period 3+5 (chHi=100) but not 8 (chHi=120) → 2/3 → fire.
	sigs, err := s.OnKline(ctx, exchange.Kline{
		Symbol: "BTCUSDT", Interval: exchange.Interval1m,
		High: "101.5", Low: "100", Close: "101", Closed: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sigs) != 1 || sigs[0].Side != exchange.SideBuy {
		t.Fatalf("want multi-vote breakout buy, got %+v", sigs)
	}
	if sigs[0].PatternQuality < 0.5 {
		t.Fatalf("want quality from vote ratio, got %.2f", sigs[0].PatternQuality)
	}
}

func TestSuperTrendFlip(t *testing.T) {
	s := NewSuperTrend(SuperTrendConfig{
		Qty: "0.001", Leverage: 5, ATRPeriod: 3, Multiplier: 2,
		CooldownSec: -1, LossCooldownSec: -1, DisableRegimeGate: true,
	})
	// Build downtrend bars then reverse hard upward.
	n := 12
	highs := make([]float64, n)
	lows := make([]float64, n)
	closes := make([]float64, n)
	for i := 0; i < n; i++ {
		closes[i] = 100 - float64(i)
		highs[i] = closes[i] + 0.5
		lows[i] = closes[i] - 0.5
	}
	s.SeedBars("ETHUSDT", highs, lows, closes)
	ctx := context.Background()
	var got []Signal
	for i := 0; i < 10; i++ {
		px := 88 + float64(i)*2
		sigs, err := s.OnKline(ctx, exchange.Kline{
			Symbol: "ETHUSDT", Interval: exchange.Interval1m,
			High: fmt.Sprintf("%.4f", px+0.5), Low: fmt.Sprintf("%.4f", px-0.5),
			Close: fmt.Sprintf("%.4f", px), Closed: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, sigs...)
	}
	if len(got) == 0 {
		t.Fatal("want supertrend flip signal after reversal")
	}
}

func TestNewFromConfigQuantPack(t *testing.T) {
	names := []string{
		"rsi_reversion", "bollinger_bounce", "ema_cross",
		"macd_cross", "donchian_breakout", "supertrend",
	}
	for _, name := range names {
		s, err := NewFromConfig(config.StrategyConfig{Name: name, Qty: "0.001", Leverage: 100})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if s.Name() != name {
			t.Fatalf("got name %q want %q", s.Name(), name)
		}
	}
}
