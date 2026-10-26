package news

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestScoreHeadline(t *testing.T) {
	score, tag := ScoreHeadline("Bitcoin surges to record high on ETF inflows")
	if score <= 0 || tag != Bullish {
		t.Fatalf("score=%v tag=%s", score, tag)
	}
	score, tag = ScoreHeadline("Exchange hack sparks Bitcoin plunge and liquidations")
	if score >= 0 || tag != Bearish {
		t.Fatalf("score=%v tag=%s", score, tag)
	}
}

func TestParseRSS(t *testing.T) {
	body := `<?xml version="1.0"?><rss version="2.0"><channel>
<title>TestFeed</title>
<item><title>BTC rally lifts markets</title><link>https://example.com/1</link>
<pubDate>Mon, 26 Oct 2026 12:00:00 +0000</pubDate></item>
</channel></rss>`
	items, err := parseRSS([]byte(body), "https://example.com/rss")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Sentiment != Bullish {
		t.Fatalf("%+v", items)
	}
	if items[0].Assets["BTC"] != Bullish {
		t.Fatalf("assets %+v", items[0].Assets)
	}
}

func TestRSSProviderHTTP(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(`<?xml version="1.0"?><rss version="2.0"><channel>
<title>Mock</title>
<item><title>Ethereum recovers after sell-off</title><link>https://x/y</link>
<pubDate>Mon, 26 Oct 2026 12:00:00 GMT</pubDate></item>
</channel></rss>`))
	}))
	defer srv.Close()

	p := &RSSProvider{Feeds: []string{srv.URL}, Client: srv.Client(), Limit: 5}
	items, err := p.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("got %d", len(items))
	}
	if items[0].PublishedAt.IsZero() {
		t.Fatal("missing published_at")
	}
	_ = time.Now()
}

func TestAggregateScore(t *testing.T) {
	if AggregateScore(nil) != 0 {
		t.Fatal("empty")
	}
	got := AggregateScore([]Item{{Score: 0.5}, {Score: -0.1}})
	if got < 0.19 || got > 0.21 {
		t.Fatalf("got %v", got)
	}
}
