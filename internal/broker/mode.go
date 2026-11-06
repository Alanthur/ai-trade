// Package broker abstracts paper vs Binance USDT-M live execution.
package broker

import (
	"fmt"
	"os"
	"strings"
)

// Mode is the resolved execution venue.
type Mode string

const (
	ModePaper Mode = "paper"
	ModeLive  Mode = "live"
)

// ConfigMode is the YAML exchange.mode value.
type ConfigMode string

const (
	ConfigModeAuto  ConfigMode = "auto"
	ConfigModePaper ConfigMode = "paper"
	ConfigModeLive  ConfigMode = "live"
)

// Credentials holds Binance API key material (never log raw values).
type Credentials struct {
	APIKey    string
	APISecret string
	Source    string // "env" | "yaml" | "none"
}

// ResolveInput is everything needed to pick paper vs live.
type ResolveInput struct {
	// Mode from YAML: auto | paper | live (empty → auto).
	Mode ConfigMode
	// LiveTradingEnabled is the hard safety latch (must be true for live).
	LiveTradingEnabled bool
	// YAML key/secret (empty by default); env wins when set.
	YAMLKey    string
	YAMLSecret string
	// EnvKeyName / EnvSecretName default to BINANCE_API_KEY / BINANCE_API_SECRET.
	EnvKeyName    string
	EnvSecretName string
	// LookupEnv injectable for tests; nil → os.LookupEnv.
	LookupEnv func(string) (string, bool)
}

// ResolveResult is the startup decision (+ banner fields).
type ResolveResult struct {
	Mode        Mode
	Credentials Credentials
	// Reason explains why paper/live was chosen (safe for logs).
	Reason string
	// Warn is an optional non-fatal warning (e.g. keys present but latch off).
	Warn string
}

// Resolve picks paper or live. Conservative defaults: empty keys → paper.
//
// Safety:
//   - live requires live_trading_enabled=true AND non-empty key+secret
//   - keys alone without the latch → paper (+ warn)
//   - mode=live without latch or keys → error
//   - mode=paper always paper (even if latch+keys set)
func Resolve(in ResolveInput) (ResolveResult, error) {
	lookup := in.LookupEnv
	if lookup == nil {
		lookup = os.LookupEnv
	}
	keyEnv := strings.TrimSpace(in.EnvKeyName)
	if keyEnv == "" {
		keyEnv = "BINANCE_API_KEY"
	}
	secEnv := strings.TrimSpace(in.EnvSecretName)
	if secEnv == "" {
		secEnv = "BINANCE_API_SECRET"
	}

	creds := Credentials{Source: "none"}
	if v, ok := lookup(keyEnv); ok && strings.TrimSpace(v) != "" {
		creds.APIKey = strings.TrimSpace(v)
		creds.Source = "env"
	} else if strings.TrimSpace(in.YAMLKey) != "" {
		creds.APIKey = strings.TrimSpace(in.YAMLKey)
		creds.Source = "yaml"
	}
	if v, ok := lookup(secEnv); ok && strings.TrimSpace(v) != "" {
		creds.APISecret = strings.TrimSpace(v)
		if creds.Source == "none" {
			creds.Source = "env"
		}
	} else if strings.TrimSpace(in.YAMLSecret) != "" {
		creds.APISecret = strings.TrimSpace(in.YAMLSecret)
		if creds.Source == "none" {
			creds.Source = "yaml"
		}
	}
	// Prefer env label when either half came from env.
	if _, ok := lookup(keyEnv); ok && strings.TrimSpace(creds.APIKey) != "" {
		if _, ok2 := lookup(secEnv); ok2 && strings.TrimSpace(creds.APISecret) != "" {
			creds.Source = "env"
		}
	}

	keysOK := creds.APIKey != "" && creds.APISecret != ""
	mode := ConfigMode(strings.ToLower(strings.TrimSpace(string(in.Mode))))
	if mode == "" {
		mode = ConfigModeAuto
	}

	switch mode {
	case ConfigModePaper:
		res := ResolveResult{
			Mode:        ModePaper,
			Credentials: creds,
			Reason:      "exchange.mode=paper",
		}
		if keysOK && in.LiveTradingEnabled {
			res.Warn = "keys+live_trading_enabled set but mode=paper -> staying PAPER"
		}
		return res, nil

	case ConfigModeLive:
		if !in.LiveTradingEnabled {
			return ResolveResult{}, fmt.Errorf("broker: exchange.mode=live refused — set live_trading_enabled: true (keys alone are not enough)")
		}
		if !keysOK {
			return ResolveResult{}, fmt.Errorf("broker: exchange.mode=live refused — Binance API key/secret empty (set BINANCE_API_KEY/BINANCE_API_SECRET or YAML)")
		}
		return ResolveResult{
			Mode:        ModeLive,
			Credentials: creds,
			Reason:      "exchange.mode=live + live_trading_enabled + keys from " + creds.Source,
		}, nil

	case ConfigModeAuto:
		if in.LiveTradingEnabled && keysOK {
			return ResolveResult{
				Mode:        ModeLive,
				Credentials: creds,
				Reason:      "exchange.mode=auto -> LIVE (live_trading_enabled + keys from " + creds.Source + ")",
			}, nil
		}
		res := ResolveResult{
			Mode:        ModePaper,
			Credentials: creds,
			Reason:      "exchange.mode=auto -> PAPER",
		}
		if keysOK && !in.LiveTradingEnabled {
			res.Reason = "exchange.mode=auto -> PAPER (keys present but live_trading_enabled=false)"
			res.Warn = "Binance keys detected but live_trading_enabled is false — refusing LIVE; staying PAPER"
		} else if !keysOK {
			res.Reason = "exchange.mode=auto -> PAPER (no API keys)"
		} else if !in.LiveTradingEnabled {
			res.Reason = "exchange.mode=auto -> PAPER (live_trading_enabled=false)"
		}
		return res, nil

	default:
		return ResolveResult{}, fmt.Errorf("broker: unknown exchange.mode %q (want auto|paper|live)", in.Mode)
	}
}

// MaskKey returns a log-safe key preview (empty → "(empty)").
func MaskKey(key string) string {
	k := strings.TrimSpace(key)
	if k == "" {
		return "(empty)"
	}
	if len(k) <= 8 {
		return k[:2] + "…" + strings.Repeat("*", max(1, len(k)-2))
	}
	return k[:4] + "…" + k[len(k)-4:]
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
