package risk

import (
	"testing"

	"github.com/shopspring/decimal"
)

type fakeBook struct {
	eq, peak decimal.Decimal
}

func (f fakeBook) Equity() decimal.Decimal { return f.eq }
func (f fakeBook) Peak() decimal.Decimal   { return f.peak }

func TestPoolGuardBlocksOnGlobalDD(t *testing.T) {
	g := NewPoolGuard(Config{
		MaxDrawdownPct: decimal.NewFromInt(20),
		MaxLeverage:    100,
	})
	g.Add("a", fakeBook{eq: decimal.NewFromInt(400), peak: decimal.NewFromInt(500)})
	g.Add("b", fakeBook{eq: decimal.NewFromInt(400), peak: decimal.NewFromInt(500)})
	// pool eq=800; first AllowOpen sets poolPeak=800
	if err := g.AllowOpen(decimal.Zero, decimal.Zero, 5, "BTCUSDT"); err != nil {
		t.Fatalf("unexpected block at flat: %v", err)
	}
	// Simulate drawdown: books now at 600 total vs peak 800 = 25%
	g = NewPoolGuard(Config{MaxDrawdownPct: decimal.NewFromInt(20), MaxLeverage: 100})
	g.Add("a", fakeBook{eq: decimal.NewFromInt(300), peak: decimal.NewFromInt(500)})
	g.Add("b", fakeBook{eq: decimal.NewFromInt(300), peak: decimal.NewFromInt(500)})
	// Force peak higher than current equity
	g.mu.Lock()
	g.poolPeak = decimal.NewFromInt(800)
	g.mu.Unlock()
	err := g.AllowOpen(decimal.Zero, decimal.Zero, 5, "BTCUSDT")
	if err == nil {
		t.Fatal("want pool DD block")
	}
	if !IsPoolDrawdown(err) {
		t.Fatalf("want PoolDrawdownError, got %T %v", err, err)
	}
}

func TestPoolGuardRecalibrateAndResetPeak(t *testing.T) {
	g := NewPoolGuard(Config{MaxDrawdownPct: decimal.NewFromInt(20), MaxLeverage: 100})
	g.Add("a", fakeBook{eq: decimal.NewFromInt(400), peak: decimal.NewFromInt(500)})
	g.Add("b", fakeBook{eq: decimal.NewFromInt(400), peak: decimal.NewFromInt(500)})
	g.RecalibratePeak()
	if !g.PoolPeak().Equal(decimal.NewFromInt(1000)) {
		t.Fatalf("peak=%s want 1000", g.PoolPeak())
	}
	// Simulate equity drop without updating peaks on fakes — Breached via forced peak.
	g.mu.Lock()
	g.poolPeak = decimal.NewFromInt(1000)
	g.sources[0].src = fakeBook{eq: decimal.NewFromInt(300), peak: decimal.NewFromInt(500)}
	g.sources[1].src = fakeBook{eq: decimal.NewFromInt(300), peak: decimal.NewFromInt(500)}
	g.mu.Unlock()
	if !g.Breached() {
		t.Fatal("want breached at 40% DD")
	}
	g.ResetPeak()
	if g.Breached() {
		t.Fatal("after ResetPeak should not breach")
	}
}
