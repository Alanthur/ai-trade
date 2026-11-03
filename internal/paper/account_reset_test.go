package paper

import (
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

func TestOtherOpenSymbol(t *testing.T) {
	a := NewAccount(decimal.NewFromInt(500))
	if _, ok := a.OtherOpenSymbol("BTCUSDT"); ok {
		t.Fatal("empty book should have no other open")
	}
	a.Positions["BTCUSDT"] = &Position{
		Symbol: "BTCUSDT", Side: PosLong, Qty: decimal.NewFromFloat(0.01),
		EntryPrice: decimal.NewFromInt(70000), Leverage: 100,
		Margin: decimal.NewFromInt(7), OpenedAt: time.Now(),
	}
	if other, ok := a.OtherOpenSymbol("BTCUSDT"); ok {
		t.Fatalf("same symbol should not count as other, got %s", other)
	}
	other, ok := a.OtherOpenSymbol("ETHUSDT")
	if !ok || other != "BTCUSDT" {
		t.Fatalf("want BTCUSDT other-open, got %s ok=%v", other, ok)
	}
}

func TestAccountResetAndRestore(t *testing.T) {
	a := NewAccount(decimal.NewFromInt(500))
	a.Balance = decimal.NewFromInt(238)
	a.PeakEquity = decimal.NewFromInt(579)
	a.RealizedPnL = decimal.NewFromInt(-200)
	a.Positions["BTCUSDT"] = &Position{
		Symbol: "BTCUSDT", Side: PosLong, Qty: decimal.NewFromFloat(0.01),
		EntryPrice: decimal.NewFromInt(70000), Leverage: 100,
		Margin: decimal.NewFromInt(7), OpenedAt: time.Now(),
	}

	snap := a.Snapshot()
	a.ResetToInitial(decimal.NewFromInt(500))
	if !a.Balance.Equal(decimal.NewFromInt(500)) || len(a.Positions) != 0 {
		t.Fatalf("reset balance=%s positions=%d", a.Balance, len(a.Positions))
	}

	b := NewAccount(decimal.NewFromInt(500))
	if err := b.RestoreSnapshot(snap); err != nil {
		t.Fatal(err)
	}
	if !b.Balance.Equal(decimal.NewFromInt(238)) {
		t.Fatalf("restored balance=%s", b.Balance)
	}
	if _, ok := b.Positions["BTCUSDT"]; !ok {
		t.Fatal("want restored position")
	}
}
