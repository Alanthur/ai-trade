package gex

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"
)

const defaultCBOEBase = "https://cdn.cboe.com/api/global/delayed_quotes/options"

// CBOEClient fetches free delayed equity/index option chains (no API key).
type CBOEClient struct {
	BaseURL   string
	HTTP      *http.Client
	UserAgent string
}

// NewCBOEClient builds a client with paper-safe defaults.
func NewCBOEClient() *CBOEClient {
	return &CBOEClient{
		BaseURL: defaultCBOEBase,
		HTTP: &http.Client{
			Timeout: 45 * time.Second,
		},
		UserAgent: "Mozilla/5.0 (compatible; ai-trade-gex/0.36.1; +paper; read-only)",
	}
}

type cboeResp struct {
	Timestamp string `json:"timestamp"`
	Symbol    string `json:"symbol"`
	Data      struct {
		Symbol       string  `json:"symbol"`
		CurrentPrice float64 `json:"current_price"`
		Options      []struct {
			Option       string  `json:"option"`
			OpenInterest float64 `json:"open_interest"`
			Gamma        float64 `json:"gamma"`
			IV           float64 `json:"iv"`
		} `json:"options"`
	} `json:"data"`
}

// Chain is one underlying's delayed option chain.
type Chain struct {
	Symbol    string
	Spot      float64
	AsOf      time.Time
	Contracts []Contract
	RawCount  int
}

// FetchChain pulls delayed options for an equity ticker (SPY, QQQ).
func (c *CBOEClient) FetchChain(ctx context.Context, symbol string) (Chain, error) {
	if c == nil {
		return Chain{}, fmt.Errorf("gex: nil CBOEClient")
	}
	sym := strings.ToUpper(strings.TrimSpace(symbol))
	if sym == "" {
		return Chain{}, fmt.Errorf("gex: empty symbol")
	}
	base := c.BaseURL
	if base == "" {
		base = defaultCBOEBase
	}
	url := strings.TrimRight(base, "/") + "/" + sym + ".json"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return Chain{}, err
	}
	ua := c.UserAgent
	if ua == "" {
		ua = "ai-trade-gex/0.36"
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", "application/json")

	httpCli := c.HTTP
	if httpCli == nil {
		httpCli = http.DefaultClient
	}
	resp, err := httpCli.Do(req)
	if err != nil {
		return Chain{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return Chain{}, err
	}
	if resp.StatusCode >= 300 {
		return Chain{}, fmt.Errorf("cboe options %s: status %d: %s", sym, resp.StatusCode, truncate(string(body), 160))
	}
	var raw cboeResp
	if err := json.Unmarshal(body, &raw); err != nil {
		return Chain{}, fmt.Errorf("cboe decode %s: %w", sym, err)
	}
	spot := raw.Data.CurrentPrice
	asOf := time.Now().UTC()
	if raw.Timestamp != "" {
		if t, err := time.Parse("2006-01-02 15:04:05", raw.Timestamp); err == nil {
			// CBOE stamps Eastern wall time without zone; treat as America/New_York wall clock → UTC approx via FixedZone -5 is wrong for DST.
			// Keep as naive UTC date for DTE (calendar DTE); store stamp as parsed local-naive UTC.
			asOf = t.UTC()
		}
	}
	out := Chain{
		Symbol:   sym,
		Spot:     spot,
		AsOf:     asOf,
		RawCount: len(raw.Data.Options),
	}
	contracts := make([]Contract, 0, len(raw.Data.Options))
	for _, row := range raw.Data.Options {
		root, exp, isCall, strike, ok := ParseOCC(row.Option)
		if !ok || !strings.EqualFold(root, sym) {
			continue
		}
		g := row.Gamma
		if math.IsNaN(g) || math.IsInf(g, 0) {
			g = 0
		}
		contracts = append(contracts, Contract{
			Root:      root,
			Expiry:    exp,
			IsCall:    isCall,
			Strike:    strike,
			OI:        row.OpenInterest,
			Gamma:     math.Abs(g),
			IV:        row.IV,
			RawSymbol: row.Option,
		})
	}
	out.Contracts = contracts
	if out.Spot <= 0 {
		return out, fmt.Errorf("cboe options %s: missing spot", sym)
	}
	if len(out.Contracts) == 0 {
		return out, fmt.Errorf("cboe options %s: no parseable contracts", sym)
	}
	return out, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
