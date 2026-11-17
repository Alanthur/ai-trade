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
//   - each venue resolves independently with its own env/YAML keys AND optional
//     per-venue mode / live_trading_enabled (nil/empty inherit exchange.* defaults)
//   - overall LIVE only if ≥1 venue resolves LIVE (that venue's latch + keys)
//   - if any venue effective mode=live yields zero live venues → error
//   - mixed books are supported: e.g. binance PAPER + gate LIVE (or reverse)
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

	per := make([]ResolveResult, 0, len(venues))
	liveNames := make([]string, 0, len(venues))
	var warns []string
	var reasons []string
	anyForcedLive := false

	for _, name := range venues {
		yamlKey, yamlSecret, keyEnv, secretEnv := CredsForVenue(ex, name)
		venueMode := ConfigMode(strings.ToLower(strings.TrimSpace(ex.VenueMode(name))))
		if venueMode == "" {
			venueMode = ConfigModeAuto
		}
		if venueMode == ConfigModeLive {
			anyForcedLive = true
		}
		res, err := Resolve(ResolveInput{
			Name:               name,
			Mode:               venueMode,
			LiveTradingEnabled: ex.VenueLiveTradingEnabled(name),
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

	// Global or per-venue mode=live must produce at least one live venue.
	globalLive := ConfigMode(strings.ToLower(strings.TrimSpace(ex.Mode))) == ConfigModeLive
	if (globalLive || anyForcedLive) && len(liveNames) == 0 {
		return MultiResolveResult{}, fmt.Errorf(
			"broker: mode=live refused — no live-capable venue among %v (need per-venue or global latch + keys for at least one enabled venue)",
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
