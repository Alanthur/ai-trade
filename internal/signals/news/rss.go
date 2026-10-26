package news

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// DefaultRSSFeeds are free public crypto news feeds (no API key).
var DefaultRSSFeeds = []string{
	"https://www.coindesk.com/arc/outboundfeeds/rss/",
	"https://cointelegraph.com/rss",
}

// RSSProvider pulls headlines from RSS/Atom-ish feeds and scores them locally.
type RSSProvider struct {
	Feeds  []string
	Client *http.Client
	Limit  int // max items across feeds
}

func (p *RSSProvider) Name() string { return "rss" }

func (p *RSSProvider) client() *http.Client {
	if p.Client != nil {
		return p.Client
	}
	return &http.Client{Timeout: 20 * time.Second}
}

func (p *RSSProvider) feeds() []string {
	if len(p.Feeds) > 0 {
		return p.Feeds
	}
	return DefaultRSSFeeds
}

func (p *RSSProvider) limit() int {
	if p.Limit > 0 {
		return p.Limit
	}
	return 40
}

// Fetch downloads configured RSS feeds and returns scored items.
func (p *RSSProvider) Fetch(ctx context.Context) ([]Item, error) {
	var out []Item
	var lastErr error
	for _, feed := range p.feeds() {
		items, err := p.fetchOne(ctx, feed)
		if err != nil {
			lastErr = err
			continue
		}
		out = append(out, items...)
		if len(out) >= p.limit() {
			break
		}
	}
	if len(out) == 0 && lastErr != nil {
		return nil, lastErr
	}
	if len(out) > p.limit() {
		out = out[:p.limit()]
	}
	return out, nil
}

func (p *RSSProvider) fetchOne(ctx context.Context, url string) ([]Item, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "ai-trade-news/0.1 (+paper-trading; local)")
	resp, err := p.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("rss %s: status %d: %s", url, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, err
	}
	return parseRSS(data, url)
}

type rssDoc struct {
	Channel rssChannel `xml:"channel"`
}

type rssChannel struct {
	Title string    `xml:"title"`
	Items []rssItem `xml:"item"`
}

type rssItem struct {
	Title       string `xml:"title"`
	Link        string `xml:"link"`
	PubDate     string `xml:"pubDate"`
	Description string `xml:"description"`
}

func parseRSS(data []byte, feedURL string) ([]Item, error) {
	var doc rssDoc
	if err := xml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse rss: %w", err)
	}
	source := strings.TrimSpace(doc.Channel.Title)
	if source == "" {
		source = feedURL
	}
	out := make([]Item, 0, len(doc.Channel.Items))
	for _, it := range doc.Channel.Items {
		title := strings.TrimSpace(it.Title)
		if title == "" {
			continue
		}
		score, sent := ScoreHeadline(title + " " + stripTags(it.Description))
		pub := parseRSSTime(it.PubDate)
		out = append(out, Item{
			Headline:    title,
			Source:      source,
			URL:         strings.TrimSpace(it.Link),
			Sentiment:   sent,
			Score:       score,
			Assets:      AssetTags(title, sent),
			PublishedAt: pub,
			Provider:    "rss",
		})
	}
	return out, nil
}

func parseRSSTime(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Now().UTC()
	}
	layouts := []string{
		time.RFC1123Z,
		time.RFC1123,
		time.RFC822Z,
		time.RFC822,
		"Mon, 02 Jan 2006 15:04:05 MST",
		time.RFC3339,
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	return time.Now().UTC()
}

func stripTags(s string) string {
	var b strings.Builder
	in := false
	for _, r := range s {
		switch {
		case r == '<':
			in = true
		case r == '>':
			in = false
		case !in:
			b.WriteRune(r)
		}
	}
	return b.String()
}

var _ Provider = (*RSSProvider)(nil)
