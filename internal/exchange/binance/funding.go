package binance

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"ai-trade/internal/exchange"
)

const defaultFAPI = "https://fapi.binance.com"

// PremiumIndex is the public /fapi/v1/premiumIndex payload (no API key).
type PremiumIndex struct {
	Symbol          string `json:"symbol"`
	MarkPrice       string `json:"markPrice"`
	IndexPrice      string `json:"indexPrice"`
	LastFundingRate string `json:"lastFundingRate"`
	NextFundingTime int64  `json:"nextFundingTime"`
	Time            int64  `json:"time"`
}

// FundingClient fetches last funding rates from Binance USDT-M public REST.
type FundingClient struct {
	BaseURL    string
	HTTPClient *http.Client
}

// NewFundingClient constructs a public funding client (no keys).
func NewFundingClient() *FundingClient {
	return &FundingClient{
		BaseURL: defaultFAPI,
		HTTPClient: &http.Client{
			Timeout: 8 * time.Second,
		},
	}
}

// FetchPremiumIndex returns mark/funding for one symbol.
func (c *FundingClient) FetchPremiumIndex(ctx context.Context, symbol exchange.Symbol) (PremiumIndex, error) {
	if c == nil {
		c = NewFundingClient()
	}
	base := strings.TrimRight(c.BaseURL, "/")
	if base == "" {
		base = defaultFAPI
	}
	url := fmt.Sprintf("%s/fapi/v1/premiumIndex?symbol=%s", base, string(symbol))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return PremiumIndex{}, err
	}
	cli := c.HTTPClient
	if cli == nil {
		cli = http.DefaultClient
	}
	res, err := cli.Do(req)
	if err != nil {
		return PremiumIndex{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return PremiumIndex{}, fmt.Errorf("binance premiumIndex: HTTP %d", res.StatusCode)
	}
	var out PremiumIndex
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		return PremiumIndex{}, err
	}
	return out, nil
}

// ParseFundingAbs returns |lastFundingRate| as a float, or 0 if missing.
func ParseFundingAbs(rate string) float64 {
	f, err := strconv.ParseFloat(strings.TrimSpace(rate), 64)
	if err != nil {
		return 0
	}
	if f < 0 {
		return -f
	}
	return f
}

// ParseFundingSigned returns lastFundingRate as float (0 if missing).
func ParseFundingSigned(rate string) float64 {
	f, err := strconv.ParseFloat(strings.TrimSpace(rate), 64)
	if err != nil {
		return 0
	}
	return f
}
