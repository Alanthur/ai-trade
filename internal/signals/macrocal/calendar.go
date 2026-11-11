// Package macrocal provides a lightweight US macro-event calendar for paper scalp windows.
//
// Primary schedule is embedded (NFP rule + CPI/FOMC/PPI/PCE dates). Optional JSON overlay
// at data/macro/calendar.json can append or override. There is no paid economic-calendar
// API in Phase-1 — surprise direction comes from news/Polymarket heuristics, not official
// consensus prints. Document limitations in strategy docs.
package macrocal

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
)

// Kind classifies a high-impact US release.
type Kind string

const (
	KindCPI       Kind = "CPI"
	KindNFP       Kind = "NFP"
	KindFOMC      Kind = "FOMC"
	KindPPI       Kind = "PPI"
	KindPCE       Kind = "PCE"
	KindFedSpeech Kind = "FED_SPEECH" // Fed Chair / Powell remarks, testimony, Q&A
	KindOther     Kind = "OTHER"
)

// Event is one scheduled US macro release in America/New_York wall time.
type Event struct {
	ID        string    `json:"id"`
	Kind      Kind      `json:"kind"`
	Title     string    `json:"title"`
	AtET      time.Time `json:"-"`
	AtETRaw   string    `json:"at_et"` // "2006-01-02T15:04" America/New_York
	HourET    int       `json:"hour_et,omitempty"`
	MinuteET  int       `json:"minute_et,omitempty"`
}

// ActiveWindow is an event plus the post-release trade window.
type ActiveWindow struct {
	Event     Event
	ReleaseAt time.Time
	WindowEnd time.Time
	Elapsed   time.Duration
}

// LoadDefault returns the embedded 2026–2027 high-impact calendar plus generated NFP Fridays.
func LoadDefault(loc *time.Location) []Event {
	if loc == nil {
		loc = time.FixedZone("EST", -5*3600)
	}
	out := make([]Event, 0, 80)
	out = append(out, embeddedFixed(loc)...)
	out = append(out, generateNFP(loc, 2026, 2027)...)
	return dedupe(out)
}

// LoadWithOptionalFile merges embedded events with JSON at path (if present).
// Missing file is not an error — callers treat embedded as sufficient feed.
func LoadWithOptionalFile(path string, loc *time.Location) ([]Event, string, error) {
	base := LoadDefault(loc)
	if strings.TrimSpace(path) == "" {
		return base, "embedded", nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return base, "embedded(no_overlay)", nil
		}
		return base, "embedded", fmt.Errorf("macrocal: read %s: %w", path, err)
	}
	// Strip UTF-8 BOM (Windows editors / PowerShell Set-Content often add it).
	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return base, "embedded(empty_overlay)", nil
	}
	var overlay []Event
	if err := json.Unmarshal(raw, &overlay); err != nil {
		return base, "embedded", fmt.Errorf("macrocal: parse %s: %w", path, err)
	}
	parsed := make([]Event, 0, len(overlay))
	for _, e := range overlay {
		if e.AtETRaw == "" {
			continue
		}
		t, err := time.ParseInLocation("2006-01-02T15:04", e.AtETRaw, loc)
		if err != nil {
			t, err = time.ParseInLocation("2006-01-02 15:04", e.AtETRaw, loc)
			if err != nil {
				continue
			}
		}
		e.AtET = t
		if e.ID == "" {
			e.ID = fmt.Sprintf("%s-%s", strings.ToLower(string(e.Kind)), t.Format("20060102-1504"))
		}
		if e.Title == "" {
			e.Title = string(e.Kind)
		}
		parsed = append(parsed, e)
	}
	return dedupe(append(base, parsed...)), "embedded+overlay", nil
}

// ActiveAt returns the first event whose post-release window contains now.
// postWindow is typically 10–15 minutes; prePad allows slight clock skew before release.
func ActiveAt(events []Event, now time.Time, postWindow, prePad time.Duration) (ActiveWindow, bool) {
	if postWindow <= 0 {
		postWindow = 15 * time.Minute
	}
	if prePad < 0 {
		prePad = 0
	}
	for _, e := range events {
		rel := e.AtET
		if rel.IsZero() {
			continue
		}
		start := rel.Add(-prePad)
		end := rel.Add(postWindow)
		if (now.Equal(start) || now.After(start)) && now.Before(end) {
			return ActiveWindow{
				Event:     e,
				ReleaseAt: rel,
				WindowEnd: end,
				Elapsed:   now.Sub(rel),
			}, true
		}
	}
	return ActiveWindow{}, false
}

// NextAfter returns the next event strictly after now (for logging / idle banners).
func NextAfter(events []Event, now time.Time) (Event, bool) {
	var best Event
	found := false
	for _, e := range events {
		if e.AtET.IsZero() || !e.AtET.After(now) {
			continue
		}
		if !found || e.AtET.Before(best.AtET) {
			best = e
			found = true
		}
	}
	return best, found
}

func embeddedFixed(loc *time.Location) []Event {
	// Approximate / published BLS + Fed decision times (ET). FOMC = decision day 14:00.
	// CPI/PPI/PCE ≈ 08:30. Dates are best-effort for paper; overlay JSON can correct.
	type row struct {
		kind  Kind
		title string
		at    string // 2006-01-02T15:04
	}
	rows := []row{
		// --- late 2026 CPI / PPI / PCE (mid-month pattern; verify via BLS if trading live) ---
		{KindCPI, "CPI Nov 2026", "2026-11-13T08:30"},
		{KindPPI, "PPI Nov 2026", "2026-11-14T08:30"},
		{KindPCE, "Core PCE Oct 2026", "2026-11-26T08:30"},
		{KindCPI, "CPI Dec 2026", "2026-12-11T08:30"},
		{KindPPI, "PPI Dec 2026", "2026-12-12T08:30"},
		{KindPCE, "Core PCE Nov 2026", "2026-12-23T08:30"},
		// --- 2027 Q1 samples ---
		{KindCPI, "CPI Jan 2027", "2027-01-14T08:30"},
		{KindPPI, "PPI Jan 2027", "2027-01-15T08:30"},
		{KindCPI, "CPI Feb 2027", "2027-02-11T08:30"},
		{KindCPI, "CPI Mar 2027", "2027-03-12T08:30"},
		// --- 2026 FOMC decision days 14:00 ET (2nd day of meeting) ---
		{KindFOMC, "FOMC Jan 2026", "2026-01-28T14:00"},
		{KindFOMC, "FOMC Mar 2026", "2026-03-18T14:00"},
		{KindFOMC, "FOMC Apr 2026", "2026-04-29T14:00"},
		{KindFOMC, "FOMC Jun 2026", "2026-06-17T14:00"},
		{KindFOMC, "FOMC Jul 2026", "2026-07-29T14:00"},
		{KindFOMC, "FOMC Sep 2026", "2026-09-16T14:00"},
		{KindFOMC, "FOMC Oct 2026", "2026-10-28T14:00"},
		{KindFOMC, "FOMC Dec 2026", "2026-12-09T14:00"},
		// --- 2027 FOMC (tentative) ---
		{KindFOMC, "FOMC Jan 2027", "2027-01-27T14:00"},
		{KindFOMC, "FOMC Mar 2027", "2027-03-17T14:00"},
		// --- Fed Chair speeches / testimony (sample; overlay JSON for ad-hoc) ---
		// Live path also synthesizes FED_SPEECH windows from news hawk/dove tags.
		{KindFedSpeech, "Powell speech sample Nov 2026", "2026-11-12T10:00"},
		{KindFedSpeech, "Powell speech sample Dec 2026", "2026-12-01T12:30"},
	}
	out := make([]Event, 0, len(rows))
	for _, r := range rows {
		t, err := time.ParseInLocation("2006-01-02T15:04", r.at, loc)
		if err != nil {
			continue
		}
		out = append(out, Event{
			ID:       fmt.Sprintf("%s-%s", strings.ToLower(string(r.kind)), t.Format("20060102-1504")),
			Kind:     r.kind,
			Title:    r.title,
			AtET:     t,
			AtETRaw:  r.at,
			HourET:   t.Hour(),
			MinuteET: t.Minute(),
		})
	}
	return out
}

func generateNFP(loc *time.Location, years ...int) []Event {
	out := make([]Event, 0, 24)
	for _, y := range years {
		for m := time.January; m <= time.December; m++ {
			// First Friday of month.
			d := time.Date(y, m, 1, 8, 30, 0, 0, loc)
			for d.Weekday() != time.Friday {
				d = d.AddDate(0, 0, 1)
			}
			d = time.Date(y, m, d.Day(), 8, 30, 0, 0, loc)
			out = append(out, Event{
				ID:       fmt.Sprintf("nfp-%s", d.Format("20060102-1504")),
				Kind:     KindNFP,
				Title:    fmt.Sprintf("NFP %s", d.Format("Jan 2006")),
				AtET:     d,
				AtETRaw:  d.Format("2006-01-02T15:04"),
				HourET:   8,
				MinuteET: 30,
			})
		}
	}
	return out
}

func dedupe(in []Event) []Event {
	seen := map[string]struct{}{}
	out := make([]Event, 0, len(in))
	for _, e := range in {
		id := e.ID
		if id == "" {
			id = e.AtETRaw + "|" + string(e.Kind)
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, e)
	}
	return out
}
