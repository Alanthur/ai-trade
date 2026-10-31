package usstock

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

const defaultYahooBase = "https://query1.finance.yahoo.com"

// YahooClient fetches free public chart quotes (no API key).
type YahooClient struct {
	BaseURL    string
	HTTP       *http.Client
	UserAgent  string
}

// NewYahooClient builds a client with sensible defaults.
func NewYahooClient() *YahooClient {
	return &YahooClient{
		BaseURL: defaultYahooBase,
		HTTP: &http.Client{
			Timeout: 12 * time.Second,
		},
		UserAgent: "Mozilla/5.0 (compatible; ai-trade-usstock/0.17; +paper; read-only)",
	}
}

// ChartBar is one 1m OHLC sample from Yahoo chart.
type ChartBar struct {
	Time  time.Time
	Close float64
}

// ChartSeries is a short intraday series for one ticker.
type ChartSeries struct {
	Symbol string
	Price  float64
	Bars   []ChartBar
	AsOf   time.Time
}

type yahooChartResp struct {
	Chart struct {
		Result []struct {
			Meta struct {
				Symbol             string  `json:"symbol"`
				RegularMarketPrice float64 `json:"regularMarketPrice"`
			} `json:"meta"`
			Timestamp  []int64 `json:"timestamp"`
			Indicators struct {
				Quote []struct {
					Close []*float64 `json:"close"`
				} `json:"quote"`
			} `json:"indicators"`
		} `json:"result"`
		Error *struct {
			Code        string `json:"code"`
			Description string `json:"description"`
		} `json:"error"`
	} `json:"chart"`
}

// FetchChart1m pulls today's 1m closes for symbol (range=1d).
func (c *YahooClient) FetchChart1m(ctx context.Context, symbol string) (ChartSeries, error) {
	if c == nil {
		return ChartSeries{}, fmt.Errorf("usstock: nil YahooClient")
	}
	base := c.BaseURL
	if base == "" {
		base = defaultYahooBase
	}
	u, err := url.Parse(fmt.Sprintf("%s/v8/finance/chart/%s", base, url.PathEscape(symbol)))
	if err != nil {
		return ChartSeries{}, err
	}
	q := u.Query()
	q.Set("interval", "1m")
	q.Set("range", "1d")
	q.Set("includePrePost", "false")
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return ChartSeries{}, err
	}
	ua := c.UserAgent
	if ua == "" {
		ua = "ai-trade-usstock/0.17"
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", "application/json")

	httpCli := c.HTTP
	if httpCli == nil {
		httpCli = http.DefaultClient
	}
	resp, err := httpCli.Do(req)
	if err != nil {
		return ChartSeries{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return ChartSeries{}, err
	}
	if resp.StatusCode >= 300 {
		return ChartSeries{}, fmt.Errorf("yahoo chart %s: status %d: %s", symbol, resp.StatusCode, truncate(string(body), 160))
	}
	var raw yahooChartResp
	if err := json.Unmarshal(body, &raw); err != nil {
		return ChartSeries{}, fmt.Errorf("yahoo decode %s: %w", symbol, err)
	}
	if raw.Chart.Error != nil {
		return ChartSeries{}, fmt.Errorf("yahoo chart %s: %s %s", symbol, raw.Chart.Error.Code, raw.Chart.Error.Description)
	}
	if len(raw.Chart.Result) == 0 {
		return ChartSeries{}, fmt.Errorf("yahoo chart %s: empty result", symbol)
	}
	res := raw.Chart.Result[0]
	var closes []*float64
	if len(res.Indicators.Quote) > 0 {
		closes = res.Indicators.Quote[0].Close
	}
	bars := make([]ChartBar, 0, len(res.Timestamp))
	for i, ts := range res.Timestamp {
		if i >= len(closes) || closes[i] == nil || *closes[i] <= 0 {
			continue
		}
		bars = append(bars, ChartBar{
			Time:  time.Unix(ts, 0).UTC(),
			Close: *closes[i],
		})
	}
	price := res.Meta.RegularMarketPrice
	if price <= 0 && len(bars) > 0 {
		price = bars[len(bars)-1].Close
	}
	asOf := time.Now().UTC()
	if len(bars) > 0 {
		asOf = bars[len(bars)-1].Time
	}
	sym := res.Meta.Symbol
	if sym == "" {
		sym = symbol
	}
	return ChartSeries{Symbol: sym, Price: price, Bars: bars, AsOf: asOf}, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
