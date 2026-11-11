package broker

import (
	"fmt"
	"log/slog"

	"ai-trade/internal/config"
	"ai-trade/internal/exchange"
	"ai-trade/internal/exchange/binance"
	"ai-trade/internal/exchange/gate"
)

// VenueBuildInput is everything needed to construct a live TradingVenue.
type VenueBuildInput struct {
	Resolved ResolveResult
	Exchange config.ExchangeConfig
	Log      *slog.Logger
}

// NewTradingVenue builds the live adapter for resolved.Name.
// Call only when resolved.Mode == ModeLive.
//
// Gate: scaffold only — refuses LIVE until a full REST client is implemented.
func NewTradingVenue(in VenueBuildInput) (exchange.TradingVenue, error) {
	if in.Resolved.Mode != ModeLive {
		return nil, fmt.Errorf("broker: NewTradingVenue requires LIVE mode (got %s)", in.Resolved.Mode)
	}
	log := in.Log
	if log == nil {
		log = slog.Default()
	}
	name := NormalizeName(in.Resolved.Name)
	creds := in.Resolved.Credentials

	switch name {
	case NameBinance:
		rest, err := binance.NewREST(binance.RESTConfig{
			APIKey:     creds.APIKey,
			APISecret:  creds.APISecret,
			UseTestnet: in.Exchange.Binance.UseTestnet,
			Logger:     log,
		})
		if err != nil {
			return nil, fmt.Errorf("binance venue: %w", err)
		}
		return rest, nil

	case NameGate:
		// Scaffold: construct client for registration / future wiring, but refuse LIVE.
		_, err := gate.NewREST(gate.RESTConfig{
			APIKey:     creds.APIKey,
			APISecret:  creds.APISecret,
			Settle:     in.Exchange.Gate.Settle,
			UseTestnet: in.Exchange.Gate.UseTestnet,
			Logger:     log,
		})
		if err != nil {
			return nil, fmt.Errorf("gate venue: %w", err)
		}
		return nil, fmt.Errorf("broker: exchange.name=gate LIVE is scaffold-only — implement Gate REST trading before enabling live_trading_enabled (stay on paper or use name=binance)")

	default:
		return nil, fmt.Errorf("broker: no live adapter for exchange.name=%q", name)
	}
}

// CredsFromExchange picks YAML key/secret + env names for the selected venue.
func CredsFromExchange(ex config.ExchangeConfig) (yamlKey, yamlSecret, keyEnv, secretEnv string) {
	switch NormalizeName(ex.Name) {
	case NameGate:
		return ex.Gate.APIKey, ex.Gate.APISecret, ex.Gate.APIKeyEnv, ex.Gate.APISecretEnv
	default:
		return ex.Binance.APIKey, ex.Binance.APISecret, ex.Binance.APIKeyEnv, ex.Binance.APISecretEnv
	}
}
