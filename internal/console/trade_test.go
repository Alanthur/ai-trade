package console

import (
	"strings"
	"testing"

	"ai-trade/internal/exchange"
)

func TestTradeLineColors(t *testing.T) {
	SetColorEnabled(true)
	t.Cleanup(func() { SetColorEnabled(false) })

	open := TradeLine{
		Strategy: "ma_crossover", Symbol: "BTCUSDT", Side: exchange.SideBuy,
		Action: "open", Qty: "0.001", Price: "100000", RealizedPnL: "0", Fee: "0.04",
	}
	got := open.Colored()
	if !strings.Contains(got, ansiBoldWhite) || !strings.Contains(got, "realized_pnl=0.00000000") {
		t.Fatalf("open color/format: %q", got)
	}

	profit := TradeLine{
		Strategy: "ma_crossover", Symbol: "BTCUSDT", Side: exchange.SideSell,
		Action: "close", Qty: "0.001", Price: "100100", RealizedPnL: "0.05", Fee: "0.04",
	}
	got = profit.Colored()
	if !strings.Contains(got, ansiBoldRed) || !strings.Contains(got, "realized_pnl=+0.05000000") {
		t.Fatalf("profit close: %q", got)
	}

	loss := TradeLine{
		Strategy: "tick_momentum", Symbol: "ETHUSDT", Side: exchange.SideBuy,
		Action: "close", Qty: "0.01", Price: "3000", RealizedPnL: "-0.12", Fee: "0.01",
	}
	got = loss.Colored()
	if !strings.Contains(got, ansiBoldGreen) || !strings.Contains(got, "realized_pnl=-0.12000000") {
		t.Fatalf("loss close: %q", got)
	}
}

func TestTradeLinePlainFallback(t *testing.T) {
	SetColorEnabled(false)
	line := FromAck("manual", exchange.OrderAck{
		Message: "open", Symbol: "BTCUSDT", Side: exchange.SideBuy,
		FilledQty: "0.001", AvgPrice: "1", Fee: "0.1", RealizedPnL: "0",
	})
	got := line.Colored()
	if strings.Contains(got, "\033") {
		t.Fatalf("expected plain text, got %q", got)
	}
	if !strings.HasPrefix(got, "TRADE open manual BTCUSDT buy") {
		t.Fatalf("format: %q", got)
	}
}
