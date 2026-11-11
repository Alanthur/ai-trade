// Package broker abstracts paper vs live execution across pluggable exchange venues.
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

// Credentials holds API key material for the selected venue (never log raw values).
type Credentials struct {
	APIKey    string
	APISecret string
	Source    string // "env" | "yaml" | "none"
}

// ResolveInput is everything needed to pick paper vs live for one exchange.name.
type ResolveInput struct {
	// Name is exchange.name: binance | gate (empty → binance).
	Name string
	// Mode from YAML: auto | paper | live (empty → auto).
	Mode ConfigMode
	// LiveTradingEnabled is the hard safety latch (must be true for live).
	LiveTradingEnabled bool
	// YAML key/secret (empty by default); env wins when set.
	YAMLKey    string
	YAMLSecret string
	// EnvKeyName / EnvSecretName — defaults depend on Name (BINANCE_* or GATE_*).
	EnvKeyName    string
	EnvSecretName string
	// LookupEnv injectable for tests; nil → os.LookupEnv.
	LookupEnv func(string) (string, bool)
}

// ResolveResult is the startup decision (+ banner fields).
type ResolveResult struct {
	Mode        Mode
	Name        string // normalized exchange.name
	Credentials Credentials
	// Reason explains why paper/live was chosen (safe for logs).
	Reason string
	// Warn is an optional non-fatal warning (e.g. keys present but latch off).
	Warn string
}

// DefaultEnvNames returns preferred credential env var names for a venue.
func DefaultEnvNames(name string) (keyEnv, secretEnv string) {
	switch NormalizeName(name) {
	case NameGate:
		return "GATE_API_KEY", "GATE_API_SECRET"
	default:
		return "BINANCE_API_KEY", "BINANCE_API_SECRET"
	}
}

// Resolve picks paper or live. Conservative defaults: empty keys → paper.
//
// Safety:
//   - live requires live_trading_enabled=true AND non-empty key+secret
//   - keys alone without the latch → paper (+ warn)
//   - mode=live without latch or keys → error
//   - mode=paper always paper (even if latch+keys set)
//   - unknown exchange.name → error
func Resolve(in ResolveInput) (ResolveResult, error) {
	name := NormalizeName(in.Name)
	if !KnownName(name) {
		return ResolveResult{}, fmt.Errorf("broker: unknown exchange.name %q (want binance|gate)", in.Name)
	}

	lookup := in.LookupEnv
	if lookup == nil {
		lookup = os.LookupEnv
	}
	defKey, defSec := DefaultEnvNames(name)
	keyEnv := strings.TrimSpace(in.EnvKeyName)
	if keyEnv == "" {
		keyEnv = defKey
	}
	secEnv := strings.TrimSpace(in.EnvSecretName)
	if secEnv == "" {
		secEnv = defSec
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
	// Prefer env label when both halves came from env.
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

	label := name
	switch mode {
	case ConfigModePaper:
		res := ResolveResult{
			Mode:        ModePaper,
			Name:        name,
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
			return ResolveResult{}, fmt.Errorf("broker: exchange.mode=live refused — %s API key/secret empty (set %s/%s or YAML)", label, keyEnv, secEnv)
		}
		return ResolveResult{
			Mode:        ModeLive,
			Name:        name,
			Credentials: creds,
			Reason:      fmt.Sprintf("exchange.mode=live + live_trading_enabled + %s keys from %s", label, creds.Source),
		}, nil

	case ConfigModeAuto:
		if in.LiveTradingEnabled && keysOK {
			return ResolveResult{
				Mode:        ModeLive,
				Name:        name,
				Credentials: creds,
				Reason:      fmt.Sprintf("exchange.mode=auto -> LIVE (%s, live_trading_enabled + keys from %s)", label, creds.Source),
			}, nil
		}
		res := ResolveResult{
			Mode:        ModePaper,
			Name:        name,
			Credentials: creds,
			Reason:      "exchange.mode=auto -> PAPER",
		}
		if keysOK && !in.LiveTradingEnabled {
			res.Reason = fmt.Sprintf("exchange.mode=auto -> PAPER (%s keys present but live_trading_enabled=false)", label)
			res.Warn = fmt.Sprintf("%s keys detected but live_trading_enabled is false — refusing LIVE; staying PAPER", label)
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
