package polymarket

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestParseYesNo(t *testing.T) {
	yes, no, ok := parseYesNo(`["0.62","0.38"]`)
	if !ok || yes != 0.62 || no != 0.38 {
		t.Fatalf("yes=%v no=%v ok=%v", yes, no, ok)
	}
}

func TestClientSearch(t *testing.T) {
	body := `{
  "events":[{
    "title":"Bitcoin above $100k?",
    "closed":false,
    "markets":[{
      "id":"1",
      "question":"Will BTC be above $100k by Dec?",
      "slug":"btc-100k",
      "outcomePrices":"[\"0.55\",\"0.45\"]",
      "volume":"12345.5",
      "volumeNum":12345.5,
      "closed":false,
      "active":true
    }]
  }]
}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/public-search" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	c := NewClient(Config{
		BaseURL:  srv.URL,
		HTTP:     srv.Client(),
		Keywords: []string{"bitcoin"},
		Limit:    10,
	})
	markets, err := c.FetchCryptoMarkets(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(markets) != 1 || markets[0].YesPrice != 0.55 {
		t.Fatalf("%+v", markets)
	}
	if markets[0].Slug != "btc-100k" {
		t.Fatalf("slug %s", markets[0].Slug)
	}
}

func TestSkipsClosed(t *testing.T) {
	body := `{"events":[{"title":"x","closed":true,"markets":[{
      "id":"9","question":"old","slug":"old","outcomePrices":"[\"1\",\"0\"]",
      "volumeNum":1,"closed":true
    }]}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	c := NewClient(Config{BaseURL: srv.URL, HTTP: srv.Client(), Keywords: []string{"btc"}})
	markets, err := c.FetchCryptoMarkets(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(markets) != 0 {
		t.Fatalf("want 0 open, got %+v", markets)
	}
}
