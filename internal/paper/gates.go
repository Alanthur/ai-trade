package paper

import (
	"fmt"

	"ai-trade/internal/exchange"

	"github.com/shopspring/decimal"
)

// SkipCloseError is returned when a reduce/close would realize |PnL| below the configured floor.
// The position is left unchanged (hold).
type SkipCloseError struct {
	Symbol     exchange.Symbol
	AbsPnL     decimal.Decimal
	MinAbs     decimal.Decimal
	Unrealized decimal.Decimal
	Action     string // "close" or "reduce"
}

func (e *SkipCloseError) Error() string {
	return fmt.Sprintf(
		"paper: skip %s %s: abs realized %s USDT < min %s (unrealized %s); holding",
		e.Action, e.Symbol, e.AbsPnL.StringFixed(8), e.MinAbs.StringFixed(2), e.Unrealized.StringFixed(8),
	)
}

// MinOpenQty returns the smallest qty such that:
//
//	qty * mark * (edgeBPS / 1e4) >= targetPnLUSDT
//
// Returns zero when any input is non-positive (caller keeps the requested qty).
func MinOpenQty(mark, targetPnLUSDT, edgeBPS decimal.Decimal) decimal.Decimal {
	if !mark.GreaterThan(decimal.Zero) ||
		!targetPnLUSDT.GreaterThan(decimal.Zero) ||
		!edgeBPS.GreaterThan(decimal.Zero) {
		return decimal.Zero
	}
	edgeFrac := edgeBPS.Div(decimal.NewFromInt(10000))
	denom := mark.Mul(edgeFrac)
	if !denom.GreaterThan(decimal.Zero) {
		return decimal.Zero
	}
	return targetPnLUSDT.Div(denom)
}

// ScaleOpenQty bumps qty up to MinOpenQty when the open-target gate is enabled.
// If the gate is disabled (target or edge ≤ 0), qty is returned unchanged.
func ScaleOpenQty(qty, mark, targetPnLUSDT, edgeBPS decimal.Decimal) decimal.Decimal {
	minQ := MinOpenQty(mark, targetPnLUSDT, edgeBPS)
	if minQ.GreaterThan(qty) {
		return minQ
	}
	return qty
}

// ProjectedRoundTripFees estimates taker fee × 2 on notional (open+close), ignoring slippage.
// Documented expectation: this should stay well below min_open_target_pnl_usdt for the sized qty.
func ProjectedRoundTripFees(fees FeeConfig, mark, qty decimal.Decimal) decimal.Decimal {
	notional := mark.Mul(qty).Abs()
	return fees.FeeOnNotional(notional).Mul(decimal.NewFromInt(2))
}
