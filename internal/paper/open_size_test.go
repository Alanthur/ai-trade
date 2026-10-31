package paper

import (
	"testing"

	"github.com/shopspring/decimal"
)

func TestPlanOpenForMinMoveSizesWithin100x(t *testing.T) {
	// 500U × 100x BTC @ 100k, 12 bps move, floor 10 USDT
	// qty_needed = 10 / (0.0012 * 100000) ≈ 0.08333
	// max_qty ≈ avail*lev/mark ≈ 0.5 (minus fee/slip) >> needed
	fees := DefaultFees()
	mark := decimal.NewFromInt(100000)
	avail := decimal.NewFromInt(500)
	frac := decimal.RequireFromString("0.0012") // 12 bps
	qtyDefault := decimal.RequireFromString("0.001")

	plan := PlanOpenForMinMove(qtyDefault, mark, avail, decimal.NewFromInt(10), frac, fees, 100, 100)
	if plan.Skip {
		t.Fatalf("should open, got skip: %s", plan.Reason)
	}
	if plan.QtyNeeded.LessThan(decimal.RequireFromString("0.083")) ||
		plan.QtyNeeded.GreaterThan(decimal.RequireFromString("0.084")) {
		t.Fatalf("qty_needed=%s want ~0.0833", plan.QtyNeeded)
	}
	if plan.QtyCapped.Sub(plan.QtyNeeded).Abs().GreaterThan(decimal.RequireFromString("1e-12")) {
		t.Fatalf("qty_capped=%s want qty_needed=%s", plan.QtyCapped, plan.QtyNeeded)
	}
	if plan.QtyCapped.LessThanOrEqual(qtyDefault) {
		t.Fatalf("expected size-up above default %s, got %s", qtyDefault, plan.QtyCapped)
	}
	if plan.MoveAtQty.LessThan(decimal.NewFromInt(10)) {
		t.Fatalf("move_at_qty=%s want >= 10", plan.MoveAtQty)
	}
	if plan.Leverage != 100 {
		t.Fatalf("leverage=%d", plan.Leverage)
	}
	if !plan.MarginUsed.GreaterThan(decimal.Zero) || plan.MarginUsed.GreaterThan(avail) {
		t.Fatalf("margin_used=%s avail=%s", plan.MarginUsed, avail)
	}
}

func TestPlanOpenForMinMoveSkipsWhenTooWeakAtFullMargin(t *testing.T) {
	// Tiny 0.1 bps move: even 500×100 ≈ 50k notional → move ≈ 0.5 USDT << 10
	fees := DefaultFees()
	plan := PlanOpenForMinMove(
		decimal.RequireFromString("0.001"),
		decimal.NewFromInt(100000),
		decimal.NewFromInt(500),
		decimal.NewFromInt(10),
		decimal.RequireFromString("0.00001"), // 0.1 bps
		fees, 100, 100,
	)
	if !plan.Skip {
		t.Fatalf("expected skip for tiny frac, move=%s max_qty=%s", plan.MoveAtQty, plan.MaxQty)
	}
	if !plan.MaxQty.GreaterThan(decimal.Zero) {
		t.Fatal("max_qty should be positive")
	}
	if plan.MoveAtQty.GreaterThanOrEqual(decimal.NewFromInt(10)) {
		t.Fatalf("move at full margin should be < 10, got %s", plan.MoveAtQty)
	}
}

func TestPlanOpenForMinMoveRespectsBookMarginNotShared(t *testing.T) {
	// 50U book at 5x cannot afford the same qty as 500U×100x
	fees := DefaultFees()
	mark := decimal.NewFromInt(100000)
	frac := decimal.RequireFromString("0.0012")
	qtyDefault := decimal.RequireFromString("0.001")

	small := PlanOpenForMinMove(qtyDefault, mark, decimal.NewFromInt(50), decimal.NewFromInt(10), frac, fees, 5, 100)
	big := PlanOpenForMinMove(qtyDefault, mark, decimal.NewFromInt(500), decimal.NewFromInt(10), frac, fees, 100, 100)
	if big.Skip {
		t.Fatalf("500U×100x should afford 12bps×10U gate: %s", big.Reason)
	}
	// 50U×5x max notional ~250 → max_qty ~0.0025; move at max ≈ 0.0012*100000*0.0025 = 0.3 << 10
	if !small.Skip {
		t.Fatalf("50U×5x should skip weak signal, move=%s max=%s", small.MoveAtQty, small.MaxQty)
	}
	if small.MaxQty.GreaterThanOrEqual(big.QtyCapped) {
		t.Fatalf("small book max_qty=%s should be << big qty_capped=%s", small.MaxQty, big.QtyCapped)
	}
}

func TestPlanOpenForMinMoveKeepsDefaultWhenAlreadyEnough(t *testing.T) {
	fees := DefaultFees()
	// Large default qty already clears the gate
	plan := PlanOpenForMinMove(
		decimal.RequireFromString("0.1"),
		decimal.NewFromInt(100000),
		decimal.NewFromInt(5000),
		decimal.NewFromInt(10),
		decimal.RequireFromString("0.0012"),
		fees, 5, 100,
	)
	if plan.Skip {
		t.Fatalf("skip: %s", plan.Reason)
	}
	if !plan.QtyCapped.Equal(decimal.RequireFromString("0.1")) {
		t.Fatalf("should keep default 0.1 when already enough, got %s (needed %s)", plan.QtyCapped, plan.QtyNeeded)
	}
}

func TestPlanOpenForMinMoveDisabledThreshold(t *testing.T) {
	fees := DefaultFees()
	plan := PlanOpenForMinMove(
		decimal.RequireFromString("0.001"),
		decimal.NewFromInt(100000),
		decimal.NewFromInt(500),
		decimal.Zero,
		decimal.RequireFromString("0.0012"),
		fees, 100, 100,
	)
	if plan.Skip {
		t.Fatal("threshold 0 should not skip")
	}
	if !plan.QtyCapped.Equal(decimal.RequireFromString("0.001")) {
		t.Fatalf("qty=%s", plan.QtyCapped)
	}
}

func TestPlanOpenClampsLeverageToMax(t *testing.T) {
	fees := DefaultFees()
	plan := PlanOpenForMinMove(
		decimal.RequireFromString("0.001"),
		decimal.NewFromInt(100000),
		decimal.NewFromInt(500),
		decimal.NewFromInt(10),
		decimal.RequireFromString("0.0012"),
		fees, 200, 100, // request 200x, cap 100
	)
	if plan.Leverage != 100 {
		t.Fatalf("lev=%d want 100", plan.Leverage)
	}
}

func TestPlanOpenForMinMoveRespectsMaxNotional(t *testing.T) {
	// Without notional cap, 12bps×10U needs ~0.083 BTC (~8330 notional) on 500×100.
	// With max_notional=6000, max qty=0.06 → move≈7.2 < 10 → skip (fee-aware).
	fees := DefaultFees()
	mark := decimal.NewFromInt(100000)
	frac := decimal.RequireFromString("0.0012")
	plan := PlanOpenForMinMove(
		decimal.RequireFromString("0.001"),
		mark,
		decimal.NewFromInt(500),
		decimal.NewFromInt(10),
		frac,
		fees, 100, 100,
		decimal.NewFromInt(6000),
	)
	if !plan.Skip {
		t.Fatalf("expected skip under 6k notional cap, qty=%s move=%s", plan.QtyCapped, plan.MoveAtQty)
	}
	maxNotional := plan.MaxQty.Mul(mark)
	if maxNotional.GreaterThan(decimal.NewFromInt(6000).Add(decimal.NewFromFloat(0.01))) {
		t.Fatalf("max_qty notional=%s want <=6000", maxNotional)
	}

	// Stronger frac (25bps) fits 10U inside 6k: qty_needed=10/(0.0025*100000)=0.04 → notional 4000.
	ok := PlanOpenForMinMove(
		decimal.RequireFromString("0.001"),
		mark,
		decimal.NewFromInt(500),
		decimal.NewFromInt(10),
		decimal.RequireFromString("0.0025"),
		fees, 100, 100,
		decimal.NewFromInt(6000),
	)
	if ok.Skip {
		t.Fatalf("25bps should open under 6k cap: %s", ok.Reason)
	}
	if ok.QtyCapped.Mul(mark).GreaterThan(decimal.NewFromInt(6000)) {
		t.Fatalf("qty notional=%s > 6000", ok.QtyCapped.Mul(mark))
	}
}
