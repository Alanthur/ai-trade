package paper

import "github.com/shopspring/decimal"

// FeeConfig holds Phase-1 conservative fee and slippage assumptions.
type FeeConfig struct {
	// TakerRate is the taker fee as a fraction of notional (default 0.0004 = 0.04%).
	TakerRate decimal.Decimal
	// SlippageBPS is one-way slippage in basis points (default 4 = 0.04%).
	SlippageBPS decimal.Decimal
}

// DefaultFees returns plan defaults: 0.04% taker + 4 bps slippage.
func DefaultFees() FeeConfig {
	return FeeConfig{
		TakerRate:   decimal.NewFromFloat(0.0004),
		SlippageBPS: decimal.NewFromInt(4),
	}
}

// ApplySlippage adjusts mark for a market fill.
// Buy / cover short: mark * (1 + slip); Sell / open short: mark * (1 - slip).
func (f FeeConfig) ApplySlippage(mark decimal.Decimal, buy bool) decimal.Decimal {
	slip := f.SlippageBPS.Div(decimal.NewFromInt(10000))
	if buy {
		return mark.Mul(decimal.NewFromInt(1).Add(slip))
	}
	return mark.Mul(decimal.NewFromInt(1).Sub(slip))
}

// ProjectedNet includes entry and exit fees. EntryPrice already includes entry slippage.
func (f FeeConfig) ProjectedNet(pos Position, qty decimal.Decimal) decimal.Decimal {
	exit := f.ApplySlippage(pos.MarkPrice, pos.Side == PosShort)
	gross := exit.Sub(pos.EntryPrice).Mul(qty).Mul(decimal.NewFromInt(pos.Direction()))
	return gross.Sub(f.FeeOnNotional(exit.Mul(qty))).Sub(f.FeeOnNotional(pos.EntryPrice.Mul(qty)))
}

// FeeOnNotional returns taker fee for the given notional.
func (f FeeConfig) FeeOnNotional(notional decimal.Decimal) decimal.Decimal {
	return notional.Mul(f.TakerRate).Abs()
}
