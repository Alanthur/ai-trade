package console

import (
	"fmt"
	"io"
	"os"
	"strings"

	"ai-trade/internal/exchange"

	"github.com/shopspring/decimal"
)

// TradeLine is one dedicated paper fill line for the console.
type TradeLine struct {
	Strategy    string
	Symbol      exchange.Symbol
	Side        exchange.Side
	Action      string // open | increase | reduce | close
	Qty         string
	Price       string
	RealizedPnL string // signed USDT; "0" on open
	Fee         string
}

// FromAck builds a TradeLine from a paper OrderAck.
func FromAck(strategy string, ack exchange.OrderAck) TradeLine {
	action := ack.Message
	if action == "" {
		action = "fill"
	}
	sym := ack.Symbol
	side := ack.Side
	pnl := ack.RealizedPnL
	if pnl == "" {
		pnl = "0"
	}
	fee := ack.Fee
	if fee == "" {
		fee = "0"
	}
	if strategy == "" {
		strategy = ack.StrategyID
	}
	return TradeLine{
		Strategy:    strategy,
		Symbol:      sym,
		Side:        side,
		Action:      action,
		Qty:         ack.FilledQty,
		Price:       ack.AvgPrice,
		RealizedPnL: pnl,
		Fee:         fee,
	}
}

// Format returns the plain (no ANSI) trade message.
func (t TradeLine) Format() string {
	pnl := formatSignedUSDT(t.RealizedPnL)
	fee := t.Fee
	if fee == "" {
		fee = "0"
	}
	strat := t.Strategy
	if strat == "" {
		strat = "-"
	}
	return fmt.Sprintf("TRADE %s %s %s %s qty=%s price=%s realized_pnl=%s USDT fee=%s",
		t.Action, strat, t.Symbol, t.Side, t.Qty, t.Price, pnl, fee)
}

// Colored returns Format() wrapped in A-share style colors when ANSI is on:
// open/increase → bold white; close/reduce profit → bold red; loss → bold green.
func (t TradeLine) Colored() string {
	msg := t.Format()
	switch strings.ToLower(t.Action) {
	case "open", "increase":
		return Bold(msg)
	case "close", "reduce":
		if isProfit(t.RealizedPnL) {
			return BoldRed(msg)
		}
		if isLoss(t.RealizedPnL) {
			return BoldGreen(msg)
		}
		return Bold(msg) // flat (fees only ≈ 0)
	default:
		return Bold(msg)
	}
}

// Print writes a colored trade line to stderr (or w).
func Print(t TradeLine, w io.Writer) {
	if w == nil {
		w = os.Stderr
	}
	EnableANSI()
	Fprintln(w, t.Colored())
}

// PrintAck is a convenience for daemon/paper callers.
func PrintAck(strategy string, ack exchange.OrderAck, w io.Writer) {
	Print(FromAck(strategy, ack), w)
}

func formatSignedUSDT(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "0"
	}
	d, err := decimal.NewFromString(s)
	if err != nil {
		return s
	}
	if d.IsPositive() {
		return "+" + d.StringFixed(8)
	}
	return d.StringFixed(8)
}

func isProfit(s string) bool {
	d, err := decimal.NewFromString(strings.TrimSpace(s))
	return err == nil && d.IsPositive()
}

func isLoss(s string) bool {
	d, err := decimal.NewFromString(strings.TrimSpace(s))
	return err == nil && d.IsNegative()
}
