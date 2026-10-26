package exchange

// InstrumentSpec describes contract/share constraints for a symbol.
type InstrumentSpec struct {
	Symbol         Symbol
	AssetClass     AssetClass
	QuoteCurrency  string // e.g. USDT or USD
	PriceTickSize  string // minimum price increment (decimal string)
	QtyStepSize    string // minimum quantity increment
	QtyPrecision   int
	PricePrecision int
	MaxLeverage    int
	// IntegerShares: US equity hook — require whole shares when true (Phase 2+).
	IntegerShares bool
	// AllowFractional: US equity hook — optional fractional shares (Phase 2+).
	AllowFractional bool
}

// SpecLookup resolves InstrumentSpec by symbol. Venue adapters may implement this.
type SpecLookup interface {
	Spec(symbol Symbol) (InstrumentSpec, bool)
}
