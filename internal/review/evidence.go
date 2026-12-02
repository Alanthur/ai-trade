package review

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ai-trade/internal/stratscore"
)

// Evidence is the readonly day-end fingerprint block appended to review JSON.
// Used by research writers to compare rule versions across days without reading YAML by eye.
type Evidence struct {
	ConfigHash     string             `json:"config_hash"`
	Version        string             `json:"version"`
	GEX            *GEXSummary        `json:"gex,omitempty"`
	StrategyScores StrategyScoresRef  `json:"strategy_scores"`
}

// GEXSummary is the end-of-day (or segment) GEX / flip-band state for evidence.
type GEXSummary struct {
	Flip          float64   `json:"flip,omitempty"`
	FlipOK        bool      `json:"flip_ok"`
	InFlipBand    bool      `json:"in_flip_band"`
	BandHold      bool      `json:"band_hold"`
	Sign          int       `json:"sign"`
	Regime        string    `json:"regime,omitempty"`
	Spot          float64   `json:"spot,omitempty"`
	DistToFlipPct float64   `json:"dist_to_flip_pct,omitempty"`
	At            time.Time `json:"at,omitempty"`
	Source        string    `json:"source,omitempty"` // live | latest.json | missing
}

// StrategyScoresRef points at the persisted strategy_scores snapshot (bookkeeping only).
type StrategyScoresRef struct {
	Path string `json:"path"`
}

// BuildEvidence assembles the evidence block from optional inputs.
// Missing GEX is recorded as source=missing rather than omitting the whole block.
func BuildEvidence(version, configHash, scoresPath string, gex *GEXSummary) Evidence {
	ev := Evidence{
		ConfigHash: strings.TrimSpace(configHash),
		Version:    strings.TrimSpace(version),
		StrategyScores: StrategyScoresRef{
			Path: defaultScoresPath(scoresPath),
		},
	}
	if gex != nil {
		cp := *gex
		ev.GEX = &cp
	} else {
		ev.GEX = &GEXSummary{Source: "missing"}
	}
	return ev
}

func defaultScoresPath(path string) string {
	path = strings.TrimSpace(path)
	if path != "" {
		return path
	}
	return filepath.ToSlash(filepath.Join("data", "paper", stratscore.FileName()))
}

// DefaultStrategyScoresPath returns the conventional pointer under paperDir (slash-normalized).
func DefaultStrategyScoresPath(paperDir string) string {
	paperDir = strings.TrimSpace(paperDir)
	if paperDir == "" {
		paperDir = "data/paper"
	}
	return filepath.ToSlash(filepath.Join(paperDir, stratscore.FileName()))
}

// LoadGEXSummary reads data/gex/latest.json (or PersistDir/latest.json) into a GEXSummary.
// Returns a source=missing summary when the file is absent or corrupt (never errors for missing).
func LoadGEXSummary(persistDir string) *GEXSummary {
	persistDir = strings.TrimSpace(persistDir)
	if persistDir == "" {
		persistDir = "data/gex"
	}
	path := filepath.Join(persistDir, "latest.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		return &GEXSummary{Source: "missing"}
	}
	var snap gexLatestFile
	if err := json.Unmarshal(raw, &snap); err != nil {
		return &GEXSummary{Source: "missing"}
	}
	regime := strings.TrimSpace(snap.CommittedRegime)
	if regime == "" {
		regime = strings.TrimSpace(snap.RegimeHint)
	}
	return &GEXSummary{
		Flip:          snap.Flip,
		FlipOK:        snap.FlipOK,
		InFlipBand:    snap.InFlipBand,
		BandHold:      snap.BandHold,
		Sign:          snap.Sign,
		Regime:        regime,
		Spot:          snap.Spot,
		DistToFlipPct: snap.DistToFlipPct,
		At:            snap.At,
		Source:        "latest.json",
	}
}

// gexLatestFile mirrors the persisted gex.Snapshot JSON fields we care about.
type gexLatestFile struct {
	At              time.Time `json:"At"`
	Sign            int       `json:"Sign"`
	RegimeHint      string    `json:"RegimeHint"`
	Spot            float64   `json:"Spot"`
	Flip            float64   `json:"Flip"`
	FlipOK          bool      `json:"FlipOK"`
	DistToFlipPct   float64   `json:"DistToFlipPct"`
	InFlipBand      bool      `json:"InFlipBand"`
	BandHold        bool      `json:"BandHold"`
	CommittedRegime string    `json:"CommittedRegime"`
}

// FormatEvidenceMarkdown renders a short evidence section for review Markdown.
func FormatEvidenceMarkdown(ev Evidence) string {
	var b strings.Builder
	b.WriteString("## 证据包（只读指纹）\n\n")
	b.WriteString("多日研究对照用；改规则后 `config_hash` 应变，下单路径不读此块。\n\n")
	fmt.Fprintf(&b, "| 字段 | 值 |\n|------|----|\n")
	fmt.Fprintf(&b, "| version | %s |\n", emptyDash(ev.Version))
	fmt.Fprintf(&b, "| config_hash | `%s` |\n", emptyDash(ev.ConfigHash))
	fmt.Fprintf(&b, "| strategy_scores.path | `%s` |\n", emptyDash(ev.StrategyScores.Path))
	if ev.GEX == nil {
		b.WriteString("| gex | — |\n\n")
		return b.String()
	}
	g := ev.GEX
	fmt.Fprintf(&b, "| gex.source | %s |\n", emptyDash(g.Source))
	fmt.Fprintf(&b, "| gex.regime | %s |\n", emptyDash(g.Regime))
	fmt.Fprintf(&b, "| gex.sign | %d |\n", g.Sign)
	fmt.Fprintf(&b, "| gex.flip | %s |\n", formatOptionalFloat(g.Flip, g.FlipOK))
	fmt.Fprintf(&b, "| gex.in_flip_band | %v |\n", g.InFlipBand)
	fmt.Fprintf(&b, "| gex.band_hold | %v |\n", g.BandHold)
	b.WriteString("\n")
	return b.String()
}

func formatOptionalFloat(v float64, ok bool) string {
	if !ok {
		return "—"
	}
	return fmt.Sprintf("%.4f", v)
}
