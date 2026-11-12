package binance

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"ai-trade/internal/exchange"

	"github.com/adshao/go-binance/v2/futures"
)

// Market IDs used in config.
const (
	MarketMainnetPublic = "binance_usdm_mainnet_public"
	MarketTestnetPublic = "binance_usdm_testnet_public"
)

const (
	minBackoff = time.Second
	maxBackoff = 30 * time.Second
)

// Config for the Binance USDT-M public market data adapter.
type Config struct {
	// Market selects endpoint set; default is mainnet public RO WS.
	Market string
	// UseTestnet forces testnet WS/REST hosts when true.
	UseTestnet bool
	// Logger defaults to slog.Default().
	Logger *slog.Logger
}

// Feed implements exchange.MarketDataFeed over Binance USDT-M public WebSockets.
type Feed struct {
	cfg    Config
	log    *slog.Logger
	mu     sync.Mutex
	closed bool
}

// NewFeed constructs a Binance public market-data feed.
func NewFeed(cfg Config) *Feed {
	if cfg.Market == "" {
		cfg.Market = MarketMainnetPublic
	}
	if cfg.Market == MarketTestnetPublic {
		cfg.UseTestnet = true
	}
	log := cfg.Logger
	if log == nil {
		log = slog.Default()
	}
	return &Feed{cfg: cfg, log: log}
}

// Market returns the configured market id.
func (f *Feed) Market() string { return f.cfg.Market }

// UseTestnet reports whether testnet hosts are selected.
func (f *Feed) UseTestnet() bool { return f.cfg.UseTestnet }

func (f *Feed) applyEndpointFlags() {
	futures.UseTestnet = f.cfg.UseTestnet
}

// SubscribeMarkPrice streams mark prices until ctx is cancelled.
func (f *Feed) SubscribeMarkPrice(ctx context.Context, symbols []exchange.Symbol, out chan<- exchange.MarkPrice) error {
	if err := f.guard(); err != nil {
		return err
	}
	if len(symbols) == 0 {
		return fmt.Errorf("binance: SubscribeMarkPrice requires at least one symbol")
	}
	f.applyEndpointFlags()

	var wg sync.WaitGroup
	errCh := make(chan error, len(symbols))
	for _, sym := range symbols {
		sym := sym
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := f.runReconnect(ctx, "markPrice:"+string(sym), func() (doneC, stopC chan struct{}, err error) {
				return futures.WsMarkPriceServe(string(sym), func(ev *futures.WsMarkPriceEvent) {
					mp := exchange.MarkPrice{
						Symbol:      exchange.Symbol(ev.Symbol),
						Price:       ev.MarkPrice,
						FundingRate: ev.FundingRate,
						EventTime:   msTime(ev.Time),
					}
					select {
					case out <- mp:
					case <-ctx.Done():
					}
				}, f.wsErrHandler("markPrice:"+string(sym)))
			})
			if err != nil && ctx.Err() == nil {
				errCh <- err
			}
		}()
	}

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-ctx.Done():
		<-done
		return ctx.Err()
	case err := <-errCh:
		return err
	case <-done:
		if err := ctx.Err(); err != nil {
			return err
		}
		return nil
	}
}

// SubscribeKline streams klines until ctx is cancelled.
func (f *Feed) SubscribeKline(ctx context.Context, symbols []exchange.Symbol, interval exchange.KlineInterval, out chan<- exchange.Kline) error {
	if err := f.guard(); err != nil {
		return err
	}
	if len(symbols) == 0 {
		return fmt.Errorf("binance: SubscribeKline requires at least one symbol")
	}
	iv := string(interval)
	if iv == "" {
		iv = string(exchange.Interval1m)
		interval = exchange.Interval1m
	}
	f.applyEndpointFlags()

	var wg sync.WaitGroup
	errCh := make(chan error, len(symbols))
	for _, sym := range symbols {
		sym := sym
		wg.Add(1)
		go func() {
			defer wg.Done()
			name := fmt.Sprintf("kline:%s:%s", sym, iv)
			err := f.runReconnect(ctx, name, func() (doneC, stopC chan struct{}, err error) {
				return futures.WsKlineServe(string(sym), iv, func(ev *futures.WsKlineEvent) {
					k := exchange.Kline{
						Symbol:    exchange.Symbol(ev.Symbol),
						Interval:  interval,
						OpenTime:  msTime(ev.Kline.StartTime),
						CloseTime: msTime(ev.Kline.EndTime),
						Open:      ev.Kline.Open,
						High:      ev.Kline.High,
						Low:       ev.Kline.Low,
						Close:     ev.Kline.Close,
						Volume:    ev.Kline.Volume,
						Closed:    ev.Kline.IsFinal,
					}
					select {
					case out <- k:
					case <-ctx.Done():
					}
				}, f.wsErrHandler(name))
			})
			if err != nil && ctx.Err() == nil {
				errCh <- err
			}
		}()
	}

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-ctx.Done():
		<-done
		return ctx.Err()
	case err := <-errCh:
		return err
	case <-done:
		if err := ctx.Err(); err != nil {
			return err
		}
		return nil
	}
}

// SubscribeTick streams aggregated trades until ctx is cancelled.
func (f *Feed) SubscribeTick(ctx context.Context, symbols []exchange.Symbol, out chan<- exchange.Tick) error {
	if err := f.guard(); err != nil {
		return err
	}
	if len(symbols) == 0 {
		return fmt.Errorf("binance: SubscribeTick requires at least one symbol")
	}
	f.applyEndpointFlags()

	var wg sync.WaitGroup
	errCh := make(chan error, len(symbols))
	for _, sym := range symbols {
		sym := sym
		wg.Add(1)
		go func() {
			defer wg.Done()
			name := "aggTrade:" + string(sym)
			err := f.runReconnect(ctx, name, func() (doneC, stopC chan struct{}, err error) {
				return futures.WsAggTradeServe(string(sym), func(ev *futures.WsAggTradeEvent) {
					t := exchange.Tick{
						Symbol:         exchange.Symbol(ev.Symbol),
						Price:          ev.Price,
						Qty:            ev.Quantity,
						EventTime:      msTime(ev.TradeTime),
						IsBuyerMaker:   ev.Maker, // Binance "m": buyer is maker → sell aggressor
						AggressorKnown: true,
					}
					select {
					case out <- t:
					case <-ctx.Done():
					}
				}, f.wsErrHandler(name))
			})
			if err != nil && ctx.Err() == nil {
				errCh <- err
			}
		}()
	}

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-ctx.Done():
		<-done
		return ctx.Err()
	case err := <-errCh:
		return err
	case <-done:
		if err := ctx.Err(); err != nil {
			return err
		}
		return nil
	}
}

// Close marks the feed closed. Active Subscribe* calls still honour their ctx.
func (f *Feed) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	return nil
}

func (f *Feed) guard() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return fmt.Errorf("binance: feed closed")
	}
	return nil
}

func (f *Feed) wsErrHandler(stream string) futures.ErrHandler {
	return func(err error) {
		f.log.Warn("websocket error", "stream", stream, "err", err)
	}
}

// runReconnect dials a stream and reconnects with exponential backoff until ctx ends.
func (f *Feed) runReconnect(ctx context.Context, name string, dial func() (doneC, stopC chan struct{}, err error)) error {
	backoff := minBackoff
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := f.guard(); err != nil {
			return err
		}

		f.applyEndpointFlags()
		doneC, stopC, err := dial()
		if err != nil {
			f.log.Warn("connect failed, backing off",
				"stream", name, "err", err, "backoff", backoff.String())
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(backoff):
				backoff = nextBackoff(backoff)
				continue
			}
		}

		f.log.Info("stream connected", "stream", name)
		backoff = minBackoff

		select {
		case <-ctx.Done():
			safeClose(stopC)
			<-doneC
			return ctx.Err()
		case <-doneC:
			f.log.Warn("stream ended, reconnecting", "stream", name)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(backoff):
				backoff = nextBackoff(backoff)
			}
		}
	}
}

func nextBackoff(cur time.Duration) time.Duration {
	next := cur * 2
	if next > maxBackoff {
		return maxBackoff
	}
	if next < minBackoff {
		return minBackoff
	}
	return next
}

func safeClose(ch chan struct{}) {
	defer func() { _ = recover() }()
	close(ch)
}

func msTime(ms int64) time.Time {
	if ms <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms)
}

// Ensure Feed implements exchange.MarketDataFeed.
var _ exchange.MarketDataFeed = (*Feed)(nil)

// DefaultSpecs returns Phase-1 USDT-M instrument stubs (crypto + US equity TradFi).
// Index specs match Binance fapi LOT_SIZE for SPY/QQQ TradFi perpetuals (step 0.01).
// DIAUSDT is Gate CFD only (no Binance equity Dow); stub kept for paper qty/precision.
// IWMUSDT stub kept for optional manual use; default us_index is SPY+QQQ+DIA.
func DefaultSpecs() map[exchange.Symbol]exchange.InstrumentSpec {
	return map[exchange.Symbol]exchange.InstrumentSpec{
		"BTCUSDT": {
			Symbol:         "BTCUSDT",
			AssetClass:     exchange.AssetClassCryptoPerp,
			QuoteCurrency:  "USDT",
			PriceTickSize:  "0.10",
			QtyStepSize:    "0.001",
			QtyPrecision:   3,
			PricePrecision: 2,
			MaxLeverage:    100,
		},
		"ETHUSDT": {
			Symbol:         "ETHUSDT",
			AssetClass:     exchange.AssetClassCryptoPerp,
			QuoteCurrency:  "USDT",
			PriceTickSize:  "0.01",
			QtyStepSize:    "0.001",
			QtyPrecision:   3,
			PricePrecision: 2,
			MaxLeverage:    100,
		},
		"SPYUSDT": {
			Symbol:         "SPYUSDT",
			AssetClass:     exchange.AssetClassUSEquity,
			QuoteCurrency:  "USDT",
			PriceTickSize:  "0.01",
			QtyStepSize:    "0.01",
			QtyPrecision:   2,
			PricePrecision: 5,
			MaxLeverage:    20,
		},
		"QQQUSDT": {
			Symbol:         "QQQUSDT",
			AssetClass:     exchange.AssetClassUSEquity,
			QuoteCurrency:  "USDT",
			PriceTickSize:  "0.01",
			QtyStepSize:    "0.01",
			QtyPrecision:   2,
			PricePrecision: 5,
			MaxLeverage:    20,
		},
		"DIAUSDT": {
			Symbol:         "DIAUSDT",
			AssetClass:     exchange.AssetClassUSEquity,
			QuoteCurrency:  "USDT",
			PriceTickSize:  "0.01",
			QtyStepSize:    "0.01",
			QtyPrecision:   2,
			PricePrecision: 2,
			MaxLeverage:    20,
		},
		"IWMUSDT": {
			Symbol:         "IWMUSDT",
			AssetClass:     exchange.AssetClassUSEquity,
			QuoteCurrency:  "USDT",
			PriceTickSize:  "0.01",
			QtyStepSize:    "0.01",
			QtyPrecision:   2,
			PricePrecision: 5,
			MaxLeverage:    20,
		},
	}
}

// ParseSymbols converts config strings to exchange.Symbol (uppercased).
func ParseSymbols(raw []string) []exchange.Symbol {
	out := make([]exchange.Symbol, 0, len(raw))
	for _, s := range raw {
		s = strings.TrimSpace(strings.ToUpper(s))
		if s == "" {
			continue
		}
		out = append(out, exchange.Symbol(s))
	}
	return out
}
