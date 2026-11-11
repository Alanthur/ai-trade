package broker

import "testing"

func TestResolveAutoEmptyKeysPaper(t *testing.T) {
	res, err := Resolve(ResolveInput{Mode: ConfigModeAuto})
	if err != nil {
		t.Fatal(err)
	}
	if res.Mode != ModePaper {
		t.Fatalf("mode=%s", res.Mode)
	}
	if res.Name != NameBinance {
		t.Fatalf("name=%s", res.Name)
	}
}

func TestResolveAutoKeysWithoutLatchStayPaper(t *testing.T) {
	res, err := Resolve(ResolveInput{
		Mode:               ConfigModeAuto,
		LiveTradingEnabled: false,
		LookupEnv: func(k string) (string, bool) {
			switch k {
			case "BINANCE_API_KEY":
				return "abcdef0123456789", true
			case "BINANCE_API_SECRET":
				return "secret0123456789", true
			default:
				return "", false
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Mode != ModePaper {
		t.Fatalf("want paper, got %s", res.Mode)
	}
	if res.Warn == "" {
		t.Fatal("expected warn about latch")
	}
}

func TestResolveAutoKeysWithLatchLive(t *testing.T) {
	res, err := Resolve(ResolveInput{
		Mode:               ConfigModeAuto,
		LiveTradingEnabled: true,
		LookupEnv: func(k string) (string, bool) {
			switch k {
			case "BINANCE_API_KEY":
				return "abcdef0123456789", true
			case "BINANCE_API_SECRET":
				return "secret0123456789", true
			default:
				return "", false
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Mode != ModeLive {
		t.Fatalf("want live, got %s", res.Mode)
	}
	if res.Credentials.Source != "env" {
		t.Fatalf("source=%s", res.Credentials.Source)
	}
}

func TestResolveLiveRefusesWithoutLatch(t *testing.T) {
	_, err := Resolve(ResolveInput{
		Mode: ConfigModeLive,
		LookupEnv: func(k string) (string, bool) {
			return "x", true
		},
	})
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestResolveLiveRefusesWithoutKeys(t *testing.T) {
	_, err := Resolve(ResolveInput{
		Mode:               ConfigModeLive,
		LiveTradingEnabled: true,
	})
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestResolveEnvPrefersOverYAML(t *testing.T) {
	res, err := Resolve(ResolveInput{
		Mode:               ConfigModeAuto,
		LiveTradingEnabled: true,
		YAMLKey:            "yaml-key-should-lose",
		YAMLSecret:         "yaml-secret-should-lose",
		LookupEnv: func(k string) (string, bool) {
			switch k {
			case "BINANCE_API_KEY":
				return "envkey0123456789", true
			case "BINANCE_API_SECRET":
				return "envsecret0123456", true
			default:
				return "", false
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Credentials.APIKey != "envkey0123456789" {
		t.Fatalf("key=%s", res.Credentials.APIKey)
	}
	if res.Credentials.Source != "env" {
		t.Fatalf("source=%s", res.Credentials.Source)
	}
}

func TestResolvePaperForcesPaper(t *testing.T) {
	res, err := Resolve(ResolveInput{
		Mode:               ConfigModePaper,
		LiveTradingEnabled: true,
		YAMLKey:            "k",
		YAMLSecret:         "s",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Mode != ModePaper {
		t.Fatalf("got %s", res.Mode)
	}
}

func TestResolveGateUsesGateEnv(t *testing.T) {
	res, err := Resolve(ResolveInput{
		Name:               NameGate,
		Mode:               ConfigModeAuto,
		LiveTradingEnabled: true,
		LookupEnv: func(k string) (string, bool) {
			switch k {
			case "GATE_API_KEY":
				return "gatekey012345678", true
			case "GATE_API_SECRET":
				return "gatesecret012345", true
			case "BINANCE_API_KEY", "BINANCE_API_SECRET":
				return "should-not-use", true
			default:
				return "", false
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Name != NameGate {
		t.Fatalf("name=%s", res.Name)
	}
	if res.Mode != ModeLive {
		t.Fatalf("mode=%s", res.Mode)
	}
	if res.Credentials.APIKey != "gatekey012345678" {
		t.Fatalf("key=%s", res.Credentials.APIKey)
	}
}

func TestResolveUnknownName(t *testing.T) {
	_, err := Resolve(ResolveInput{Name: "okx", Mode: ConfigModeAuto})
	if err == nil {
		t.Fatal("expected unknown name error")
	}
}

func TestMaskKey(t *testing.T) {
	if MaskKey("") != "(empty)" {
		t.Fatal(MaskKey(""))
	}
	m := MaskKey("abcdefghijklmnop")
	if m == "abcdefghijklmnop" || len(m) >= len("abcdefghijklmnop") {
		t.Fatalf("not masked: %s", m)
	}
}
