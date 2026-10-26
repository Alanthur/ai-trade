package paper

import (
	"ai-trade/internal/exchange"
	"ai-trade/internal/market"

	"github.com/shopspring/decimal"
)

// CacheMarks adapts market.Cache to MarkSource.
type CacheMarks struct {
	Cache *market.Cache
}

// Mark implements MarkSource.
func (c CacheMarks) Mark(symbol exchange.Symbol) (decimal.Decimal, bool) {
	if c.Cache == nil {
		return decimal.Zero, false
	}
	m, ok := c.Cache.Mark(symbol)
	if !ok || m.Price == "" {
		return decimal.Zero, false
	}
	d, err := decimal.NewFromString(m.Price)
	if err != nil {
		return decimal.Zero, false
	}
	return d, true
}
