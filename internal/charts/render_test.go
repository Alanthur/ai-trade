package charts

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"ai-trade/internal/exchange"
)

func TestRenderCandlesPNG(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "BTCUSDT-5m-test.png")
	base := time.Date(2026, 10, 27, 12, 0, 0, 0, time.UTC)
	bars := make([]exchange.Kline, 0, 24)
	px := 100000.0
	for i := 0; i < 24; i++ {
		o := px
		c := px + float64((i%5)-2)*50
		h := o
		if c > h {
			h = c
		}
		l := o
		if c < l {
			l = c
		}
		bars = append(bars, exchange.Kline{
			Symbol:   "BTCUSDT",
			Interval: exchange.Interval5m,
			OpenTime: base.Add(time.Duration(i) * 5 * time.Minute),
			Open:     formatPrice(o),
			High:     formatPrice(h + 20),
			Low:      formatPrice(l - 20),
			Close:    formatPrice(c),
			Volume:   "1",
			Closed:   true,
		})
		px = c
	}
	winStart := base
	winEnd := base.Add(2 * time.Hour)
	if err := RenderCandles(path, bars, RenderOptions{
		Title:       "BTCUSDT 5m (A-share: up=red down=green)",
		Loc:         time.UTC,
		WindowStart: winStart,
		WindowEnd:   winEnd,
		BarInterval: 5 * time.Minute,
	}); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Size() < 500 {
		t.Fatalf("png too small: %d", st.Size())
	}
}

func TestChartFileName(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	start := time.Date(2026, 10, 27, 15, 0, 0, 0, loc)
	end := time.Date(2026, 10, 27, 17, 0, 0, 0, loc)
	got := ChartFileName("BTCUSDT", exchange.Interval5m, start, end, loc)
	if got != "BTCUSDT-5m-20261027-1500-1700.png" {
		t.Fatalf("got %s", got)
	}
}
