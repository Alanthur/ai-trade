package paper

import (
	"testing"

	"github.com/shopspring/decimal"
)

func TestFixedRiskAtNetStop(t *testing.T) {
	n := decimal.NewFromInt
	fees := DefaultFees()
	for _, buy := range []bool{true, false} {
		plan := func(frac, cap, margin decimal.Decimal) OpenSizePlan {
			return PlanFixedRisk(n(100), margin, n(5), frac, cap, n(4), n(40), fees, buy, 10)
		}
		p := plan(decimal.NewFromFloat(.01), n(2000), n(500))
		risk := p.QtyCapped.Mul(fees.ApplySlippage(n(100), buy)).Mul(n(40)).Div(n(10000))
		if p.Skip || risk.GreaterThan(n(4)) || risk.LessThan(decimal.NewFromFloat(3.99999)) {
			t.Fatalf("buy=%v planned risk=%s", buy, risk)
		}
		weak := plan(decimal.NewFromFloat(.004), n(2000), n(500))
		if !weak.Skip || !weak.QtyCapped.Equal(p.QtyCapped) {
			t.Fatal("inflated weak trade")
		}
		capped := plan(decimal.NewFromFloat(.02), n(400), n(500))
		if capped.Skip || capped.QtyCapped.GreaterThan(n(4)) {
			t.Fatal("notional cap")
		}
		capped.ApplyDiscount(decimal.NewFromFloat(.5))
		if !capped.Skip {
			t.Fatal("risk discount ignored economic floor")
		}
		if !plan(decimal.NewFromFloat(.02), n(2000), n(1)).Skip {
			t.Fatal("margin cap")
		}
		if !PlanFixedRisk(n(100), n(500), n(5), n(1), n(0), n(4), n(0), fees, buy, 10).Skip {
			t.Fatal("missing stop")
		}
	}
}
