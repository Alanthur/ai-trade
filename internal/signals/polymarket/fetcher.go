package polymarket

import "context"

// Fetcher abstracts live Gamma HTTP vs static smoke fixtures.
type Fetcher interface {
	FetchCryptoMarkets(ctx context.Context) ([]Market, error)
}

var _ Fetcher = (*Client)(nil)
var _ Fetcher = StaticClient{}
