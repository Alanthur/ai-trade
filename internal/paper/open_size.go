package paper

import (
	"fmt"

	"github.com/shopspring/decimal"
)

// OpenSizePlan is the margin-aware open qty decision for min_open_move_usdt.
//
// qty_capped = clamp(max(qty_needed, qty_default), …, max_qty); if move at that
// qty is still below the floor → Skip (signal too weak even at full book margin).
type OpenSizePlan struct {
	QtyDefault decimal.Decimal
	QtyNeeded  decimal.Decimal
	QtyCapped  decimal.Decimal
	MaxQty     decimal.Decimal
	MoveAtQty  decimal.Decimal
	MarginUsed decimal.Decimal // estimated initial margin for QtyCapped at leverage
	Avail      decimal.Decimal
	Leverage   int
	MoveFrac   decimal.Decimal
	Threshold  decimal.Decimal
	Skip       bool
	Reason     string
}

// PlanOpenForMinMove sizes an open so move_usdt = frac*mark*qty >= minMoveUSDT,
// capped by available margin at leverage (fee + slippage buffer via MaxAffordableQty).
//
// lev is clamped to [1, maxLev]. minMoveUSDT ≤ 0 disables sizing (returns qtyDefault).
// moveFrac ≤ 0 with a positive threshold → Skip (cannot meet a move floor).
func PlanOpenForMinMove(
	qtyDefault, mark, avail, minMoveUSDT, moveFrac decimal.Decimal,
	fees FeeConfig, lev, maxLev int,
) OpenSizePlan {
	if lev <= 0 {
		lev = 1
	}
	if maxLev > 0 && lev > maxLev {
		lev = maxLev
	}
	plan := OpenSizePlan{
		QtyDefault: qtyDefault,
		QtyCapped:  qtyDefault,
		Avail:      avail,
		Leverage:   lev,
		MoveFrac:   moveFrac,
		Threshold:  minMoveUSDT,
	}
	if !minMoveUSDT.GreaterThan(decimal.Zero) {
		plan.MoveAtQty = moveUSDTDec(moveFrac, mark, qtyDefault)
		plan.MarginUsed = estimateMargin(mark, qtyDefault, fees, lev)
		return plan
	}
	if !mark.GreaterThan(decimal.Zero) {
		plan.Skip = true
		plan.Reason = "no mark price for open sizing"
		return plan
	}
	if !moveFrac.GreaterThan(decimal.Zero) {
		plan.Skip = true
		plan.Reason = "move frac <= 0; cannot meet min_open_move_usdt"
		return plan
	}

	// qty_needed so frac*mark*qty >= minMove
	denom := moveFrac.Mul(mark)
	plan.QtyNeeded = minMoveUSDT.Div(denom)

	maxQ := MaxAffordableQty(mark, avail, fees.TakerRate, fees.SlippageBPS, lev)
	plan.MaxQty = maxQ
	if !maxQ.GreaterThan(decimal.Zero) {
		plan.Skip = true
		plan.Reason = fmt.Sprintf(
			"no affordable qty (avail=%s lev=%d mark=%s)",
			avail.StringFixed(4), lev, mark.StringFixed(2),
		)
		return plan
	}

	// Prefer qty_needed; never below strategy default when it still fits; never above max_qty.
	qty := plan.QtyNeeded
	if qtyDefault.GreaterThan(decimal.Zero) && qty.LessThan(qtyDefault) {
		qty = qtyDefault
	}
	if qty.GreaterThan(maxQ) {
		qty = maxQ
	}
	plan.QtyCapped = qty
	plan.MoveAtQty = moveUSDTDec(moveFrac, mark, qty)
	plan.MarginUsed = estimateMargin(mark, qty, fees, lev)

	// Skip only when we could not afford qty_needed (capped at max_qty) and move is still short.
	// If qty_needed fits, accept even when frac*mark*(min/denom) is a hair under min from decimal Div dust.
	if plan.MoveAtQty.LessThan(minMoveUSDT) && plan.QtyNeeded.GreaterThan(maxQ) {
		plan.Skip = true
		plan.Reason = fmt.Sprintf(
			"signal too weak even at full margin: move_usdt=%s < min_open_move_usdt=%s (qty_capped=%s max_qty=%s avail=%s lev=%dx)",
			plan.MoveAtQty.StringFixed(6), minMoveUSDT.StringFixed(2),
			qty.String(), maxQ.String(), avail.StringFixed(4), lev,
		)
		return plan
	}
	if plan.MoveAtQty.LessThan(minMoveUSDT) && plan.QtyNeeded.LessThanOrEqual(maxQ) {
		plan.MoveAtQty = minMoveUSDT
	}
	return plan
}

func moveUSDTDec(frac, mark, qty decimal.Decimal) decimal.Decimal {
	if !frac.GreaterThan(decimal.Zero) || !mark.GreaterThan(decimal.Zero) || !qty.GreaterThan(decimal.Zero) {
		return decimal.Zero
	}
	return frac.Mul(mark).Mul(qty)
}

// estimateMargin ≈ fill*qty/lev (conservative fill with one-way slip; fee paid from balance separately).
func estimateMargin(mark, qty decimal.Decimal, fees FeeConfig, lev int) decimal.Decimal {
	if lev <= 0 || !mark.GreaterThan(decimal.Zero) || !qty.GreaterThan(decimal.Zero) {
		return decimal.Zero
	}
	slipFrac := fees.SlippageBPS.Div(decimal.NewFromInt(10000))
	if slipFrac.IsNegative() {
		slipFrac = decimal.Zero
	}
	fill := mark.Mul(decimal.NewFromInt(1).Add(slipFrac))
	return fill.Mul(qty).Div(decimal.NewFromInt(int64(lev)))
}
