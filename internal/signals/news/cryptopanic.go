package news

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const cryptoPanicURL = "https://cryptopanic.com/api/developer/v2/posts/"

// CryptoPanicProvider uses CryptoPanic developer API when an auth token is set.
// Without a token it returns an error so callers can fall back to RSS.
type CryptoPanicProvider struct {
	AuthToken string // or env named by AuthTokenEnv
	AuthTokenEnv string
	Client    *http.Client
	Currencies string // e.g. "BTC,ETH"
	Limit     int
}

func (p *CryptoPanicProvider) Name() string { return "cryptopanic" }

func (p *CryptoPanicProvider) token() string {
	if strings.TrimSpace(p.AuthToken) != "" {
		return strings.TrimSpace(p.AuthToken)
	}
	env := p.AuthTokenEnv
	if env == "" {
		env = "CRYPTOPANIC_AUTH_TOKEN"
	}
	return strings.TrimSpace(os.Getenv(env))
}

func (p *CryptoPanicProvider) client() *http.Client {
	if p.Client != nil {
		return p.Client
	}
	return &http.Client{Timeout: 20 * time.Second}
}

// Fetch requires a CryptoPanic auth token (free developer key).
func (p *CryptoPanicProvider) Fetch(ctx context.Context) ([]Item, error) {
	tok := p.token()
	if tok == "" {
		return nil, fmt.Errorf("cryptopanic: missing auth token (set %s)", firstNonEmpty(p.AuthTokenEnv, "CRYPTOPANIC_AUTH_TOKEN"))
	}
	curr := p.Currencies
	if curr == "" {
		curr = "BTC,ETH"
	}
	q := url.Values{}
	q.Set("auth_token", tok)
	q.Set("currencies", curr)
	q.Set("public", "true")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cryptoPanicURL+"?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "ai-trade-news/0.1")
	resp, err := p.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("cryptopanic: status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var raw cryptoPanicResp
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("cryptopanic decode: %w", err)
	}
	limit := p.Limit
	if limit <= 0 {
		limit = 30
	}
	out := make([]Item, 0, len(raw.Results))
	for i, r := range raw.Results {
		if i >= limit {
			break
		}
		title := strings.TrimSpace(r.Title)
		if title == "" {
			continue
		}
		score, sent := mapCryptoPanicVotes(r.Votes, title)
		assets := map[string]Sentiment{}
		for _, c := range r.Currencies {
			code := strings.ToUpper(strings.TrimSpace(c.Code))
			if code == "BTC" || code == "ETH" {
				assets[code] = sent
			}
		}
		if len(assets) == 0 {
			assets = AssetTags(title, sent)
		}
		pub := time.Now().UTC()
		if t, err := time.Parse(time.RFC3339, r.PublishedAt); err == nil {
			pub = t.UTC()
		}
		out = append(out, Item{
			Headline:    title,
			Source:      firstNonEmpty(r.Source.Title, "CryptoPanic"),
			URL:         r.URL,
			Sentiment:   sent,
			Score:       score,
			Assets:      assets,
			PublishedAt: pub,
			Provider:    "cryptopanic",
		})
	}
	return out, nil
}

type cryptoPanicResp struct {
	Results []cryptoPanicPost `json:"results"`
}

type cryptoPanicPost struct {
	Title       string `json:"title"`
	URL         string `json:"url"`
	PublishedAt string `json:"published_at"`
	Votes       cryptoPanicVotes `json:"votes"`
	Currencies  []struct {
		Code string `json:"code"`
	} `json:"currencies"`
	Source struct {
		Title string `json:"title"`
	} `json:"source"`
}

type cryptoPanicVotes struct {
	Positive  int `json:"positive"`
	Negative  int `json:"negative"`
	Important int `json:"important"`
	Liked     int `json:"liked"`
	Disliked  int `json:"disliked"`
	Lol       int `json:"lol"`
	Toxic     int `json:"toxic"`
	Saved     int `json:"saved"`
	Comments  int `json:"comments"`
}

func mapCryptoPanicVotes(v cryptoPanicVotes, title string) (float64, Sentiment) {
	pos := v.Positive + v.Liked
	neg := v.Negative + v.Disliked + v.Toxic
	total := pos + neg
	if total == 0 {
		return ScoreHeadline(title)
	}
	score := float64(pos-neg) / float64(total)
	return score, TagFromScore(score)
}

func firstNonEmpty(xs ...string) string {
	for _, s := range xs {
		if strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

var _ Provider = (*CryptoPanicProvider)(nil)
