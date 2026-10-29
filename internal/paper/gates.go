package paper

import (
	"fmt"
	"time"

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

// SkipMinHoldError is returned when a reduce/close is blocked until min_hold_sec elapses.
// Choice (AT-19): NO closes at all before min_hold — signal/TP/scratch/stop all blocked.
// Optional hard liquidation is not implemented in Phase-1 paper; document only.
type SkipMinHoldError struct {
	Symbol  exchange.Symbol
	Held    time.Duration
	MinHold time.Duration
	Action  string
}

func (e *SkipMinHoldError) Error() string {
	return fmt.Sprintf(
		"paper: skip %s %s: held %s < min_hold %s; holding",
		e.Action, e.Symbol, e.Held.Truncate(time.Millisecond), e.MinHold,
	)
}

// PnLBPS returns pnl / (entry*qty) in basis points. Zero when notional ≤ 0.
func PnLBPS(entry, qty, pnl decimal.Decimal) decimal.Decimal {
	notional := entry.Mul(qty).Abs()
	if !notional.GreaterThan(decimal.Zero) {
		return decimal.Zero
	}
	return pnl.Div(notional).Mul(decimal.NewFromInt(10000))
}

// MinOpenQty returns the smallest qty such that:
//
//	qty * mark * (edgeBPS / 1e4) >= targetPnLUSDT
//
// Returns zero when any input is non-positive (caller keeps the requested qty).
// Prefer the strategy-level min_open_move_usdt gate; this helper is only used for
// optional soft size-up when min_open_target_pnl_usdt > 0.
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

// MaxAffordableQty is the largest qty that fits in available margin at the given leverage,
// using a conservative fill (mark + one-way slippage) plus taker fee. Returns zero when
// inputs are non-positive.
func MaxAffordableQty(mark, avail, feeRate, slipBPS decimal.Decimal, lev int) decimal.Decimal {
	if !mark.GreaterThan(decimal.Zero) || !avail.GreaterThan(decimal.Zero) || lev <= 0 {
		return decimal.Zero
	}
	slipFrac := slipBPS.Div(decimal.NewFromInt(10000))
	if slipFrac.IsNegative() {
		slipFrac = decimal.Zero
	}
	fill := mark.Mul(decimal.NewFromInt(1).Add(slipFrac))
	// need = fill*qty/lev + feeRate*fill*qty
	perUnit := fill.Div(decimal.NewFromInt(int64(lev))).Add(fill.Mul(feeRate))
	if !perUnit.GreaterThan(decimal.Zero) {
		return decimal.Zero
	}
	return avail.Div(perUnit)
}

// SoftScaleOpenQty sizes up toward the min-open-target when enabled, but never past
// MaxAffordableQty. If even the requested qty is unaffordable, the request qty is
// returned unchanged (openLocked will reject on margin).
func SoftScaleOpenQty(qty, mark, targetPnLUSDT, edgeBPS, avail decimal.Decimal, fees FeeConfig, lev int) decimal.Decimal {
	sized := ScaleOpenQty(qty, mark, targetPnLUSDT, edgeBPS)
	if !sized.GreaterThan(qty) {
		return qty
	}
	maxQ := MaxAffordableQty(mark, avail, fees.TakerRate, fees.SlippageBPS, lev)
	if !maxQ.GreaterThan(decimal.Zero) {
		return qty
	}
	if sized.GreaterThan(maxQ) {
		if maxQ.LessThan(qty) {
			return qty
		}
		return maxQ
	}
	return sized
}

// ProjectedRoundTripFees estimates taker fee × 2 on notional (open+close), ignoring slippage.
// Documented expectation: this should stay well below any soft open-target for the sized qty.
func ProjectedRoundTripFees(fees FeeConfig, mark, qty decimal.Decimal) decimal.Decimal {
	notional := mark.Mul(qty).Abs()
	return fees.FeeOnNotional(notional).Mul(decimal.NewFromInt(2))
}
