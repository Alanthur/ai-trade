package binance

import (
	"context"
	"fmt"
	"sync"

	"ai-trade/internal/exchange"
)

// Market IDs used in config.
const (
	MarketMainnetPublic = "binance_usdm_mainnet_public"
	MarketTestnetPublic = "binance_usdm_testnet_public"
)

// Config for the Binance USDT-M public market data adapter.
type Config struct {
	// Market selects endpoint set; default is mainnet public RO WS.
	Market string
	// UseTestnet forces testnet WS/REST hosts when true.
	UseTestnet bool
}

// Feed is a stub MarketDataFeed for Binance USDT-M.
// TODO: wire adshao/go-binance futures WsMarkPriceServe / WsKlineServe with reconnect.
type Feed struct {
	cfg    Config
	mu     sync.Mutex
	closed bool
}

// NewFeed constructs a Binance feed stub. Default market is mainnet public RO.
func NewFeed(cfg Config) *Feed {
	if cfg.Market == "" {
		cfg.Market = MarketMainnetPublic
	}
	if cfg.Market == MarketTestnetPublic {
		cfg.UseTestnet = true
	}
	return &Feed{cfg: cfg}
}

// Market returns the configured market id.
func (f *Feed) Market() string { return f.cfg.Market }

// UseTestnet reports whether testnet hosts are selected.
func (f *Feed) UseTestnet() bool { return f.cfg.UseTestnet }

// SubscribeMarkPrice is not yet connected to live WS.
func (f *Feed) SubscribeMarkPrice(ctx context.Context, symbols []exchange.Symbol, out chan<- exchange.MarkPrice) error {
	_ = ctx
	_ = symbols
	_ = out
	if err := f.guard(); err != nil {
		return err
	}
	// TODO: futures.WsMarkPriceServe / multi-symbol combined stream on mainnet public WS.
	return fmt.Errorf("binance: SubscribeMarkPrice not implemented (live WS is next task)")
}

// SubscribeKline is not yet connected to live WS.
func (f *Feed) SubscribeKline(ctx context.Context, symbols []exchange.Symbol, interval exchange.KlineInterval, out chan<- exchange.Kline) error {
	_ = ctx
	_ = symbols
	_ = interval
	_ = out
	if err := f.guard(); err != nil {
		return err
	}
	// TODO: futures.WsKlineServe for 1m/5m on BTCUSDT/ETHUSDT.
	return fmt.Errorf("binance: SubscribeKline not implemented (live WS is next task)")
}

// SubscribeTick is optional; stub returns not implemented.
func (f *Feed) SubscribeTick(ctx context.Context, symbols []exchange.Symbol, out chan<- exchange.Tick) error {
	_ = ctx
	_ = symbols
	_ = out
	if err := f.guard(); err != nil {
		return err
	}
	// TODO: optional aggTrade / bookTicker stream.
	return fmt.Errorf("binance: SubscribeTick not implemented (live WS is next task)")
}

// Close marks the feed closed.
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

// Ensure Feed implements exchange.MarketDataFeed.
var _ exchange.MarketDataFeed = (*Feed)(nil)

// DefaultSpecs returns Phase-1 BTC/ETH USDT-M instrument stubs.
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
	}
}
