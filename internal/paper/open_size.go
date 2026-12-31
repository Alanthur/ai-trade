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

// PlanFixedRisk sizes from the stop first. The stop is already a NET loss in
// entry bps, so only the entry fill price is needed here, not a second fee buffer.
// A jump through the stop can still lose more than the budget.
func PlanFixedRisk(mark, avail, minMove, frac, capUSDT, budget, stopBPS decimal.Decimal, fees FeeConfig, buy bool, lev int) OpenSizePlan {
	p := OpenSizePlan{Avail: avail, Leverage: lev, MoveFrac: frac, Threshold: minMove}
	entry := fees.ApplySlippage(mark, buy)
	if !entry.IsPositive() || !mark.IsPositive() || !budget.IsPositive() || !stopBPS.IsPositive() || lev <= 0 {
		p.Skip, p.Reason = true, "invalid risk sizing inputs"
		return p
	}
	p.QtyDefault, _ = budget.Mul(decimal.NewFromInt(10000)).QuoRem(entry.Mul(stopBPS), 14)
	p.MaxQty = MaxAffordableQty(mark, avail, fees.TakerRate, fees.SlippageBPS, lev)
	if capUSDT.IsPositive() {
		limit, _ := capUSDT.QuoRem(decimal.Max(mark, entry), 14)
		p.MaxQty = decimal.Min(p.MaxQty, limit)
	}
	p.QtyCapped = decimal.Min(p.MaxQty, p.QtyDefault)
	p.MoveAtQty = moveUSDTDec(frac, mark, p.QtyCapped)
	p.MarginUsed = estimateMargin(mark, p.QtyCapped, fees, lev)
	if !p.QtyCapped.IsPositive() || p.MoveAtQty.LessThan(minMove) {
		p.Skip, p.Reason = true, "insufficient margin or move at fixed risk"
	}
	return p
}

// ApplyDiscount cannot re-expand an order to meet the economic floor.
func (p *OpenSizePlan) ApplyDiscount(factor decimal.Decimal) {
	if !factor.IsPositive() || factor.GreaterThan(decimal.NewFromInt(1)) {
		p.Skip, p.Reason = true, "invalid risk discount"
		return
	}
	p.QtyCapped = p.QtyCapped.Mul(factor)
	p.MoveAtQty = p.MoveAtQty.Mul(factor)
	p.MarginUsed = p.MarginUsed.Mul(factor)
	if p.MoveAtQty.LessThan(p.Threshold) {
		p.Skip, p.Reason = true, "risk-adjusted quantity below minimum move"
	}
}

// PlanOpenForMinMove sizes an open so move_usdt = frac*mark*qty >= minMoveUSDT,
// capped by available margin at leverage (fee + slippage buffer via MaxAffordableQty)
// and optional maxNotionalUSDT (mark*qty cap; 0 disables).
//
// lev is clamped to [1, maxLev]. minMoveUSDT ≤ 0 disables move sizing but still applies
// the notional cap when set. moveFrac ≤ 0 with a positive threshold → Skip.
func PlanOpenForMinMove(
	qtyDefault, mark, avail, minMoveUSDT, moveFrac decimal.Decimal,
	fees FeeConfig, lev, maxLev int,
	maxNotionalUSDT ...decimal.Decimal,
) OpenSizePlan {
	maxNotional := decimal.Zero
	if len(maxNotionalUSDT) > 0 {
		maxNotional = maxNotionalUSDT[0]
	}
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
		qty := qtyDefault
		if capped, ok := capQtyByNotional(qty, mark, maxNotional); ok {
			qty = capped
		}
		plan.QtyCapped = qty
		plan.MaxQty = qty
		plan.MoveAtQty = moveUSDTDec(moveFrac, mark, qty)
		plan.MarginUsed = estimateMargin(mark, qty, fees, lev)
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
	if capped, ok := capQtyByNotional(maxQ, mark, maxNotional); ok {
		maxQ = capped
	}
	plan.MaxQty = maxQ
	if !maxQ.GreaterThan(decimal.Zero) {
		plan.Skip = true
		plan.Reason = fmt.Sprintf(
			"no affordable qty (avail=%s lev=%d mark=%s max_notional=%s)",
			avail.StringFixed(4), lev, mark.StringFixed(2), maxNotional.StringFixed(2),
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

	// Skip when even at the (margin ∩ notional) cap, move is still short of the floor.
	if plan.MoveAtQty.LessThan(minMoveUSDT) && plan.QtyNeeded.GreaterThan(maxQ) {
		plan.Skip = true
		plan.Reason = fmt.Sprintf(
			"signal too weak even at size cap: move_usdt=%s < min_open_move_usdt=%s (qty_capped=%s max_qty=%s avail=%s lev=%dx max_notional=%s)",
			plan.MoveAtQty.StringFixed(6), minMoveUSDT.StringFixed(2),
			qty.String(), maxQ.String(), avail.StringFixed(4), lev, maxNotional.StringFixed(2),
		)
		return plan
	}
	if plan.MoveAtQty.LessThan(minMoveUSDT) && plan.QtyNeeded.LessThanOrEqual(maxQ) {
		plan.MoveAtQty = minMoveUSDT
	}
	return plan
}

// capQtyByNotional returns min(qty, maxNotional/mark) when maxNotional > 0.
func capQtyByNotional(qty, mark, maxNotional decimal.Decimal) (decimal.Decimal, bool) {
	if !maxNotional.GreaterThan(decimal.Zero) || !mark.GreaterThan(decimal.Zero) {
		return qty, false
	}
	lim := maxNotional.Div(mark)
	if !lim.GreaterThan(decimal.Zero) {
		return decimal.Zero, true
	}
	if qty.GreaterThan(lim) {
		return lim, true
	}
	return qty, true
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
