package broker

import (
	"strings"
	"testing"

	"ai-trade/internal/config"
)

func TestNewTradingVenueGateScaffoldRefusesLive(t *testing.T) {
	_, err := NewTradingVenue(VenueBuildInput{
		Resolved: ResolveResult{
			Mode: ModeLive,
			Name: NameGate,
			Credentials: Credentials{
				APIKey:    "gatekey012345678",
				APISecret: "gatesecret012345",
				Source:    "env",
			},
		},
		Exchange: config.ExchangeConfig{
			Name: NameGate,
			Gate: config.GateKeysConfig{Settle: "usdt"},
		},
	})
	if err == nil {
		t.Fatal("expected gate LIVE scaffold refuse")
	}
	if !strings.Contains(err.Error(), "scaffold") {
		t.Fatalf("err=%v", err)
	}
}

func TestCredsFromExchange(t *testing.T) {
	ex := config.ExchangeConfig{
		Name: NameGate,
		Gate: config.GateKeysConfig{
			APIKeyEnv:    "GATE_API_KEY",
			APISecretEnv: "GATE_API_SECRET",
		},
		Binance: config.BinanceKeysConfig{
			APIKeyEnv:    "BINANCE_API_KEY",
			APISecretEnv: "BINANCE_API_SECRET",
		},
	}
	_, _, k, s := CredsFromExchange(ex)
	if k != "GATE_API_KEY" || s != "GATE_API_SECRET" {
		t.Fatalf("gate envs %s %s", k, s)
	}
	ex.Name = NameBinance
	_, _, k, s = CredsFromExchange(ex)
	if k != "BINANCE_API_KEY" || s != "BINANCE_API_SECRET" {
		t.Fatalf("binance envs %s %s", k, s)
	}
}
