package broker

import (
	"fmt"
	"strings"

	"ai-trade/internal/config"
)

// MultiResolveResult is the startup decision for one or more configured venues.
type MultiResolveResult struct {
	Mode   Mode
	Venues []string // enabled configured venues (normalized)
	// LiveVenues are venues that should get a live TradingVenue adapter.
	LiveVenues []string
	PerVenue   []ResolveResult
	Reason     string
	Warn       string
	// Primary credentials (first live venue, else first configured) for banner masking.
	Credentials Credentials
	PrimaryName string
}

// ResolveMulti resolves paper/live per enabled venue and aggregates an overall mode.
//
// Rules:
//   - exchange.venues (or legacy name) lists concurrent venues (filtered by
//     exchange.<venue>.enabled)
//   - each venue resolves independently with its own env/YAML keys
//   - overall LIVE only if ≥1 venue resolves LIVE (keys + live_trading_enabled)
//   - mode=live with zero live-capable venues → error
func ResolveMulti(ex config.ExchangeConfig, lookup func(string) (string, bool)) (MultiResolveResult, error) {
	venues := ex.EnabledVenues()
	if len(venues) == 0 {
		venues = []string{NameBinance}
	}
	for _, v := range venues {
		if !KnownName(v) {
			return MultiResolveResult{}, fmt.Errorf("broker: unknown exchange venue %q (want binance|gate)", v)
		}
	}

	cfgMode := ConfigMode(strings.ToLower(strings.TrimSpace(ex.Mode)))
	if cfgMode == "" {
		cfgMode = ConfigModeAuto
	}

	per := make([]ResolveResult, 0, len(venues))
	liveNames := make([]string, 0, len(venues))
	var warns []string
	var reasons []string

	for _, name := range venues {
		yamlKey, yamlSecret, keyEnv, secretEnv := CredsForVenue(ex, name)
		res, err := Resolve(ResolveInput{
			Name:               name,
			Mode:               cfgMode,
			LiveTradingEnabled: ex.LiveTradingEnabled,
			YAMLKey:            yamlKey,
			YAMLSecret:         yamlSecret,
			EnvKeyName:         keyEnv,
			EnvSecretName:      secretEnv,
			LookupEnv:          lookup,
		})
		if err != nil {
			return MultiResolveResult{}, fmt.Errorf("venue %s: %w", name, err)
		}
		if res.Warn != "" {
			warns = append(warns, fmt.Sprintf("%s: %s", name, res.Warn))
		}
		if res.Mode == ModeLive {
			liveNames = append(liveNames, name)
		}
		reasons = append(reasons, fmt.Sprintf("%s:%s", name, res.Reason))
		per = append(per, res)
	}

	overall := ModePaper
	if len(liveNames) > 0 {
		overall = ModeLive
	}

	// mode=live must produce at least one live venue.
	if cfgMode == ConfigModeLive && len(liveNames) == 0 {
		return MultiResolveResult{}, fmt.Errorf(
			"broker: exchange.mode=live refused — no live-capable venue among %v (need keys + live_trading_enabled for at least one enabled venue)",
			venues,
		)
	}

	creds := Credentials{Source: "none"}
	primary := venues[0]
	if len(liveNames) > 0 {
		primary = liveNames[0]
	}
	for _, r := range per {
		if r.Name == primary {
			creds = r.Credentials
			break
		}
	}

	reason := fmt.Sprintf("venues=%s overall=%s [%s]",
		strings.Join(venues, ","), strings.ToUpper(string(overall)), strings.Join(reasons, "; "))

	return MultiResolveResult{
		Mode:        overall,
		Venues:      venues,
		LiveVenues:  liveNames,
		PerVenue:    per,
		Reason:      reason,
		Warn:        strings.Join(warns, " | "),
		Credentials: creds,
		PrimaryName: primary,
	}, nil
}
