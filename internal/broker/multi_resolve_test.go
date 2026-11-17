package broker

import (
	"testing"

	"ai-trade/internal/config"
)

func TestResolveMultiPaperBothVenues(t *testing.T) {
	ex := config.ExchangeConfig{
		Venues:             []string{"binance", "gate"},
		Mode:               "auto",
		LiveTradingEnabled: false,
	}
	res, err := ResolveMulti(ex, func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	if res.Mode != ModePaper {
		t.Fatalf("mode=%s", res.Mode)
	}
	if len(res.Venues) != 2 {
		t.Fatalf("venues=%v", res.Venues)
	}
	if len(res.LiveVenues) != 0 {
		t.Fatalf("live=%v", res.LiveVenues)
	}
}

func TestResolveMultiLegacyNameOnly(t *testing.T) {
	ex := config.ExchangeConfig{Name: "gate", Mode: "auto"}
	res, err := ResolveMulti(ex, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Venues) != 1 || res.Venues[0] != NameGate {
		t.Fatalf("venues=%v", res.Venues)
	}
	if res.Mode != ModePaper {
		t.Fatalf("mode=%s", res.Mode)
	}
}

func TestResolveMultiBothLiveWhenKeysAndLatch(t *testing.T) {
	ex := config.ExchangeConfig{
		Venues:             []string{"binance", "gate"},
		Mode:               "auto",
		LiveTradingEnabled: true,
		Binance:            config.BinanceKeysConfig{APIKeyEnv: "BINANCE_API_KEY", APISecretEnv: "BINANCE_API_SECRET"},
		Gate:               config.GateKeysConfig{APIKeyEnv: "GATE_API_KEY", APISecretEnv: "GATE_API_SECRET"},
	}
	res, err := ResolveMulti(ex, func(k string) (string, bool) {
		switch k {
		case "BINANCE_API_KEY", "BINANCE_API_SECRET", "GATE_API_KEY", "GATE_API_SECRET":
			return "x0123456789abcdef", true
		default:
			return "", false
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Mode != ModeLive {
		t.Fatalf("want LIVE overall, got %s", res.Mode)
	}
	if len(res.LiveVenues) != 2 {
		t.Fatalf("live=%v", res.LiveVenues)
	}
}

func TestResolveMultiGateOnlyLiveOK(t *testing.T) {
	ex := config.ExchangeConfig{
		Venues:             []string{"gate"},
		Mode:               "live",
		LiveTradingEnabled: true,
		Gate:               config.GateKeysConfig{APIKeyEnv: "GATE_API_KEY", APISecretEnv: "GATE_API_SECRET"},
	}
	res, err := ResolveMulti(ex, func(k string) (string, bool) {
		return "x0123456789abcdef", true
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Mode != ModeLive || len(res.LiveVenues) != 1 || res.LiveVenues[0] != NameGate {
		t.Fatalf("res=%+v", res)
	}
}

func TestResolveMultiGateDisabledExcluded(t *testing.T) {
	off := false
	ex := config.ExchangeConfig{
		Venues: []string{"binance", "gate"},
		Mode:   "auto",
		Gate:   config.GateKeysConfig{Enabled: &off},
	}
	res, err := ResolveMulti(ex, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Venues) != 1 || res.Venues[0] != NameBinance {
		t.Fatalf("venues=%v", res.Venues)
	}
}

func TestResolveMultiPerVenueMixedPaperLive(t *testing.T) {
	gateLive := true
	binancePaper := false
	ex := config.ExchangeConfig{
		Venues:             []string{"binance", "gate"},
		Mode:               "auto",
		LiveTradingEnabled: false, // global default PAPER
		Binance: config.BinanceKeysConfig{
			LiveTradingEnabled: &binancePaper,
			APIKeyEnv:          "BINANCE_API_KEY",
			APISecretEnv:       "BINANCE_API_SECRET",
		},
		Gate: config.GateKeysConfig{
			Mode:               "auto",
			LiveTradingEnabled: &gateLive,
			APIKeyEnv:          "GATE_API_KEY",
			APISecretEnv:       "GATE_API_SECRET",
		},
	}
	res, err := ResolveMulti(ex, func(k string) (string, bool) {
		switch k {
		case "GATE_API_KEY", "GATE_API_SECRET":
			return "x0123456789abcdef", true
		case "BINANCE_API_KEY", "BINANCE_API_SECRET":
			return "y0123456789abcdef", true
		default:
			return "", false
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Mode != ModeLive {
		t.Fatalf("overall want LIVE (gate), got %s", res.Mode)
	}
	if len(res.LiveVenues) != 1 || res.LiveVenues[0] != NameGate {
		t.Fatalf("live=%v want gate-only", res.LiveVenues)
	}
	by := map[string]Mode{}
	for _, p := range res.PerVenue {
		by[p.Name] = p.Mode
	}
	if by[NameBinance] != ModePaper {
		t.Fatalf("binance mode=%s", by[NameBinance])
	}
	if by[NameGate] != ModeLive {
		t.Fatalf("gate mode=%s", by[NameGate])
	}
}

func TestResolveMultiCryptoLiveUSIndexPaper(t *testing.T) {
	on := true
	off := false
	ex := config.ExchangeConfig{
		Venues: []string{"binance", "gate"},
		Mode:   "auto",
		Binance: config.BinanceKeysConfig{
			LiveTradingEnabled: &on,
			APIKeyEnv:          "BINANCE_API_KEY",
			APISecretEnv:       "BINANCE_API_SECRET",
		},
		Gate: config.GateKeysConfig{
			LiveTradingEnabled: &off,
			APIKeyEnv:          "GATE_API_KEY",
			APISecretEnv:       "GATE_API_SECRET",
		},
	}
	res, err := ResolveMulti(ex, func(k string) (string, bool) {
		return "x0123456789abcdef", true
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.LiveVenues) != 1 || res.LiveVenues[0] != NameBinance {
		t.Fatalf("live=%v want binance-only", res.LiveVenues)
	}
}
