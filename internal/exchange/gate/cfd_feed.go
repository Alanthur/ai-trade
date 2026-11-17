package gate

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"ai-trade/internal/exchange"
)

// CFDFeed polls public Gate TradFi/CFD tickers and emits mark/tick/1m kline updates.
// Used for symbols Binance cannot mark (notably DIAUSDT→US30); no API key required.
type CFDFeed struct {
	BaseURL  string
	HTTP     *http.Client
	Interval time.Duration

	mu     sync.Mutex
	closed bool
}

// CFDFeedConfig wires optional HTTP / poll interval.
type CFDFeedConfig struct {
	BaseURL  string
	HTTP     *http.Client
	Interval time.Duration
}

// NewCFDFeed builds a public CFD ticker poller.
func NewCFDFeed(cfg CFDFeedConfig) *CFDFeed {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		base = mainnetREST
	}
	cli := cfg.HTTP
	if cli == nil {
		cli = &http.Client{Timeout: 10 * time.Second}
	}
	iv := cfg.Interval
	if iv <= 0 {
		iv = 2 * time.Second
	}
	return &CFDFeed{BaseURL: base, HTTP: cli, Interval: iv}
}

// Close marks the feed closed; in-flight Run* calls still honour ctx.
func (f *CFDFeed) Close() {
	if f == nil {
		return
	}
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
}

func (f *CFDFeed) guard() error {
	if f == nil {
		return fmt.Errorf("gate cfd feed: nil")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return fmt.Errorf("gate cfd feed: closed")
	}
	return nil
}

type barState struct {
	openTime time.Time
	open     string
	high     float64
	low      float64
	close    string
}

// RunAll polls CFD last prices and fans out mark + synthetic tick + 1m kline bars.
func (f *CFDFeed) RunAll(
	ctx context.Context,
	symbols []exchange.Symbol,
	marks chan<- exchange.MarkPrice,
	klines chan<- exchange.Kline,
	ticks chan<- exchange.Tick,
) error {
	if err := f.guard(); err != nil {
		return err
	}
	pairs := cfdCanonicalPairs(symbols)
	if len(pairs) == 0 {
		return fmt.Errorf("gate cfd feed: no CFD symbols in %v", symbols)
	}

	bars := make(map[exchange.Symbol]*barState)
	emit := func(canon exchange.Symbol, px string, at time.Time) {
		if marks != nil {
			select {
			case marks <- exchange.MarkPrice{Symbol: canon, Price: px, EventTime: at}:
			case <-ctx.Done():
				return
			}
		}
		if ticks != nil {
			select {
			case ticks <- exchange.Tick{Symbol: canon, Price: px, Qty: "0", EventTime: at}:
			case <-ctx.Done():
				return
			}
		}
		if klines == nil {
			return
		}
		pxF, err := strconv.ParseFloat(px, 64)
		if err != nil || pxF <= 0 {
			return
		}
		openTime := at.UTC().Truncate(time.Minute)
		st := bars[canon]
		if st == nil || !st.openTime.Equal(openTime) {
			if st != nil {
				select {
				case klines <- exchange.Kline{
					Symbol:    canon,
					Interval:  exchange.Interval1m,
					OpenTime:  st.openTime,
					CloseTime: st.openTime.Add(time.Minute),
					Open:      st.open,
					High:      formatPx(st.high),
					Low:       formatPx(st.low),
					Close:     st.close,
					Volume:    "0",
					Closed:    true,
				}:
				case <-ctx.Done():
					return
				}
			}
			bars[canon] = &barState{openTime: openTime, open: px, high: pxF, low: pxF, close: px}
			return
		}
		if pxF > st.high {
			st.high = pxF
		}
		if pxF < st.low {
			st.low = pxF
		}
		st.close = px
	}

	ticker := time.NewTicker(f.Interval)
	defer ticker.Stop()
	poll := func() {
		now := time.Now().UTC()
		for _, p := range pairs {
			px, err := f.fetchLastPrice(ctx, p.native)
			if err != nil || px == "" {
				continue
			}
			emit(p.canon, px, now)
		}
	}
	poll()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if err := f.guard(); err != nil {
				return err
			}
			poll()
		}
	}
}

type cfdPair struct {
	canon  exchange.Symbol
	native string
}

func cfdCanonicalPairs(symbols []exchange.Symbol) []cfdPair {
	out := make([]cfdPair, 0, len(symbols))
	seen := map[string]struct{}{}
	for _, s := range symbols {
		if !IsCFDSymbol(s) {
			continue
		}
		native, err := MapSymbol(s)
		if err != nil {
			continue
		}
		canon := exchange.Symbol(CanonicalSymbol(native))
		key := string(canon)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, cfdPair{canon: canon, native: native})
	}
	return out
}

type tradfiTickerResp struct {
	Data *struct {
		LastPrice string `json:"last_price"`
		BidPrice  string `json:"bid_price"`
		AskPrice  string `json:"ask_price"`
	} `json:"data"`
	Label   string `json:"label"`
	Message string `json:"message"`
}

func (f *CFDFeed) fetchLastPrice(ctx context.Context, native string) (string, error) {
	url := f.BaseURL + tradfiPrefix + "/symbols/" + native + "/tickers"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := f.HTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("gate cfd ticker %s: HTTP %d", native, resp.StatusCode)
	}
	var raw tradfiTickerResp
	if err := json.Unmarshal(body, &raw); err != nil {
		return "", err
	}
	if raw.Label != "" {
		return "", fmt.Errorf("gate cfd ticker %s: %s %s", native, raw.Label, raw.Message)
	}
	if raw.Data == nil {
		return "", fmt.Errorf("gate cfd ticker %s: empty data", native)
	}
	px := strings.TrimSpace(raw.Data.LastPrice)
	if px == "" {
		px = strings.TrimSpace(raw.Data.BidPrice)
	}
	if px == "" {
		px = strings.TrimSpace(raw.Data.AskPrice)
	}
	if px == "" {
		return "", fmt.Errorf("gate cfd ticker %s: no price", native)
	}
	return px, nil
}

func formatPx(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// PartitionMarketSymbols splits subscribe lists: Binance WS (crypto) vs Gate CFD poll (US index).
// 2026-11-17: SPY/QQQ/DIA all mark via Gate CFD (US500/NAS100/US30); Binance feeds BTC/ETH only.
func PartitionMarketSymbols(symbols []exchange.Symbol) (binanceSyms, gateCFDSyms []exchange.Symbol) {
	seenCFD := map[exchange.Symbol]struct{}{}
	for _, s := range symbols {
		up := strings.ToUpper(strings.TrimSpace(string(s)))
		if IsCFDSymbol(exchange.Symbol(up)) || isUSIndexAlias(up) {
			native, err := MapSymbol(exchange.Symbol(up))
			if err != nil {
				continue
			}
			canon := exchange.Symbol(CanonicalSymbol(native))
			if _, ok := seenCFD[canon]; ok {
				continue
			}
			seenCFD[canon] = struct{}{}
			gateCFDSyms = append(gateCFDSyms, canon)
			continue
		}
		binanceSyms = append(binanceSyms, s)
	}
	return binanceSyms, gateCFDSyms
}

func isUSIndexAlias(up string) bool {
	switch up {
	case "SPYUSDT", "SPY", "QQQUSDT", "QQQ", "DIAUSDT", "DIA",
		"US500", "US500USDT", "NAS100", "NAS100USDT", "US30", "US30USDT":
		return true
	default:
		return false
	}
}
