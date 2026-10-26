// Package polymarket fetches public Gamma market data (no trading / no auth).
package polymarket

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const defaultGammaBase = "https://gamma-api.polymarket.com"

// Market is a simplified Polymarket snapshot for steering.
type Market struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Slug      string    `json:"slug"`
	YesPrice  float64   `json:"yes_price"` // implied YES probability / mid
	NoPrice   float64   `json:"no_price,omitempty"`
	Volume    float64   `json:"volume"`
	Closed    bool      `json:"closed"`
	EndDate   time.Time `json:"end_date,omitempty"`
	Keyword   string    `json:"keyword,omitempty"`
	FetchedAt time.Time `json:"fetched_at"`
}

// Client talks to Polymarket Gamma public HTTP APIs.
type Client struct {
	BaseURL  string
	HTTP     *http.Client
	Keywords []string
	Limit    int // max markets returned after filter
}

// Config for constructing a Client.
type Config struct {
	BaseURL  string
	Keywords []string
	Limit    int
	HTTP     *http.Client
}

// NewClient builds a Gamma client with defaults.
func NewClient(cfg Config) *Client {
	c := &Client{
		BaseURL:  strings.TrimRight(cfg.BaseURL, "/"),
		HTTP:     cfg.HTTP,
		Keywords: cfg.Keywords,
		Limit:    cfg.Limit,
	}
	if c.BaseURL == "" {
		c.BaseURL = defaultGammaBase
	}
	if c.HTTP == nil {
		c.HTTP = &http.Client{Timeout: 25 * time.Second}
	}
	if len(c.Keywords) == 0 {
		c.Keywords = []string{"bitcoin", "ethereum", "BTC", "ETH", "crypto"}
	}
	if c.Limit <= 0 {
		c.Limit = 25
	}
	return c
}

// FetchCryptoMarkets searches Gamma for keyword-related open markets.
func (c *Client) FetchCryptoMarkets(ctx context.Context) ([]Market, error) {
	seen := map[string]Market{}
	var lastErr error
	now := time.Now().UTC()
	for _, kw := range c.Keywords {
		markets, err := c.search(ctx, kw)
		if err != nil {
			lastErr = err
			continue
		}
		for _, m := range markets {
			if m.Closed {
				continue
			}
			if m.ID == "" {
				continue
			}
			m.Keyword = kw
			m.FetchedAt = now
			prev, ok := seen[m.ID]
			if !ok || m.Volume > prev.Volume {
				seen[m.ID] = m
			}
		}
	}
	if len(seen) == 0 && lastErr != nil {
		return nil, lastErr
	}
	out := make([]Market, 0, len(seen))
	for _, m := range seen {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Volume > out[j].Volume
	})
	if len(out) > c.Limit {
		out = out[:c.Limit]
	}
	return out, nil
}

func (c *Client) search(ctx context.Context, q string) ([]Market, error) {
	u, err := url.Parse(c.BaseURL + "/public-search")
	if err != nil {
		return nil, err
	}
	qs := u.Query()
	qs.Set("q", q)
	qs.Set("limit_per_type", "10")
	u.RawQuery = qs.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "ai-trade-polymarket/0.1 (+paper; read-only)")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("polymarket search %q: status %d: %s", q, resp.StatusCode, truncate(string(body), 200))
	}
	var raw searchResp
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("polymarket decode: %w", err)
	}
	var out []Market
	for _, ev := range raw.Events {
		for _, gm := range ev.Markets {
			m, ok := mapGammaMarket(gm)
			if !ok {
				continue
			}
			if m.Title == "" {
				m.Title = firstNonEmpty(ev.Title, gm.Question)
			}
			out = append(out, m)
		}
	}
	return out, nil
}

type searchResp struct {
	Events []searchEvent `json:"events"`
}

type searchEvent struct {
	Title   string         `json:"title"`
	Closed  bool           `json:"closed"`
	Markets []gammaMarket  `json:"markets"`
}

type gammaMarket struct {
	ID            string `json:"id"`
	Question      string `json:"question"`
	Slug          string `json:"slug"`
	Outcomes      string `json:"outcomes"`      // JSON-encoded array string
	OutcomePrices string `json:"outcomePrices"` // JSON-encoded array string
	Volume        string `json:"volume"`
	VolumeNum     float64 `json:"volumeNum"`
	Closed        bool   `json:"closed"`
	Active        bool   `json:"active"`
	EndDate       string `json:"endDate"`
	BestBid       float64 `json:"bestBid"`
	BestAsk       float64 `json:"bestAsk"`
	LastTradePrice float64 `json:"lastTradePrice"`
}

func mapGammaMarket(g gammaMarket) (Market, bool) {
	yes, no, ok := parseYesNo(g.OutcomePrices)
	if !ok {
		// mid from book if present
		if g.BestBid > 0 && g.BestAsk > 0 {
			yes = (g.BestBid + g.BestAsk) / 2
			no = 1 - yes
			ok = true
		} else if g.LastTradePrice > 0 {
			yes = g.LastTradePrice
			no = 1 - yes
			ok = true
		}
	}
	if !ok {
		return Market{}, false
	}
	vol := g.VolumeNum
	if vol == 0 {
		vol, _ = strconv.ParseFloat(g.Volume, 64)
	}
	var end time.Time
	if g.EndDate != "" {
		if t, err := time.Parse(time.RFC3339, g.EndDate); err == nil {
			end = t.UTC()
		}
	}
	return Market{
		ID:       g.ID,
		Title:    strings.TrimSpace(g.Question),
		Slug:     g.Slug,
		YesPrice: yes,
		NoPrice:  no,
		Volume:   vol,
		Closed:   g.Closed,
		EndDate:  end,
	}, true
}

func parseYesNo(outcomePrices string) (yes, no float64, ok bool) {
	outcomePrices = strings.TrimSpace(outcomePrices)
	if outcomePrices == "" {
		return 0, 0, false
	}
	var prices []string
	if err := json.Unmarshal([]byte(outcomePrices), &prices); err != nil {
		// sometimes already numeric JSON array
		var nums []float64
		if err2 := json.Unmarshal([]byte(outcomePrices), &nums); err2 != nil || len(nums) < 1 {
			return 0, 0, false
		}
		yes = nums[0]
		if len(nums) > 1 {
			no = nums[1]
		} else {
			no = 1 - yes
		}
		return yes, no, true
	}
	if len(prices) < 1 {
		return 0, 0, false
	}
	yes, err := strconv.ParseFloat(prices[0], 64)
	if err != nil {
		return 0, 0, false
	}
	if len(prices) > 1 {
		no, _ = strconv.ParseFloat(prices[1], 64)
	} else {
		no = 1 - yes
	}
	return yes, no, true
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func firstNonEmpty(xs ...string) string {
	for _, s := range xs {
		if strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

// StaticClient returns fixed markets (smoke / offline).
type StaticClient struct {
	Markets []Market
}

func (s StaticClient) FetchCryptoMarkets(context.Context) ([]Market, error) {
	out := make([]Market, len(s.Markets))
	copy(out, s.Markets)
	return out, nil
}
