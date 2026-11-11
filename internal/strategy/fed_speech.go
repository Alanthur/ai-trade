package strategy

import (
	"fmt"
	"strings"
	"time"

	"ai-trade/internal/signals/macrocal"
)

// detectFedChairSpeech scans steering top-news headlines for Fed Chair / Powell
// speech coverage and classifies hawkish (−1 short) vs dovish (+1 long).
//
// Returns ok=true only when a chair/speech mention is present. tone may still be 0
// (mentioned but no clear hawk/dove lexicon) — caller decides whether to skip.
// Honest limit: keyword heuristic on delayed news polls ≠ transcript NLP; no P&L claim.
func detectFedChairSpeech(headlines []string) (tone int, hit string, ok bool) {
	blob := strings.ToLower(strings.Join(headlines, " || "))
	if blob == "" {
		return 0, "", false
	}
	if !mentionsFedChairSpeech(blob) {
		return 0, "", false
	}
	tone, hit = classifyHawkDove(blob)
	return tone, hit, true
}

func mentionsFedChairSpeech(blob string) bool {
	chair := []string{
		"powell", "fed chair", "federal reserve chair", "chair powell",
		"jerome powell", "fed chief", "fomc chair",
	}
	speech := []string{
		"speech", "speaks", "speaking", "remarks", "remark", "testimony",
		"testifies", "press conference", "q&a", "qa ", "fireside", "address",
		"says ", "said ", "warned", "signals", "signaled", "comments",
	}
	hasChair := false
	for _, k := range chair {
		if strings.Contains(blob, k) {
			hasChair = true
			break
		}
	}
	if !hasChair {
		return false
	}
	for _, k := range speech {
		if strings.Contains(blob, k) {
			return true
		}
	}
	// Chair + hawkish/dovish adjective alone is enough (e.g. "Powell hawkish").
	if strings.Contains(blob, "hawkish") || strings.Contains(blob, "dovish") {
		return true
	}
	return false
}

func classifyHawkDove(blob string) (tone int, hit string) {
	hawk := []string{
		"hawkish", "higher for longer", "higher-for-longer", "restrictive",
		"further firming", "rate hike", "hikes rates", "raise rates", "raising rates",
		"not ready to cut", "too early to cut", "upside risks to inflation",
		"inflation still high", "sticky inflation", "remain vigilant",
		"keep rates elevated", "no rush to cut", "fighting inflation",
	}
	dove := []string{
		"dovish", "rate cut", "cuts rates", "cutting rates", "ease policy",
		"easing", "ready to cut", "progress on inflation", "inflation cooling",
		"inflation cooled", "labor cooling", "soft landing", "downside risks",
		"gradual cuts", "lower rates", "accommodative", "patient on hikes",
	}
	score := 0
	parts := make([]string, 0, 4)
	for _, w := range hawk {
		if strings.Contains(blob, w) {
			score--
			parts = append(parts, "hawk:"+w)
		}
	}
	for _, w := range dove {
		if strings.Contains(blob, w) {
			score++
			parts = append(parts, "dove:"+w)
		}
	}
	hit = strings.Join(parts, ",")
	if score > 0 {
		return 1, hit
	}
	if score < 0 {
		return -1, hit
	}
	return 0, hit
}

// synthesizeFedSpeechWindow builds a one-shot live event from news when no calendar
// FED_SPEECH row is active. Buckets by ET hour so a speech burst = one trade.
func synthesizeFedSpeechWindow(now time.Time, windowSec int, headlines []string) (macrocal.ActiveWindow, int, string, bool) {
	tone, hit, ok := detectFedChairSpeech(headlines)
	if !ok {
		return macrocal.ActiveWindow{}, 0, "", false
	}
	if windowSec <= 0 {
		windowSec = 1200
	}
	loc := nyLocOrEST()
	local := now.In(loc)
	bucket := time.Date(local.Year(), local.Month(), local.Day(), local.Hour(), 0, 0, 0, loc)
	end := bucket.Add(time.Duration(windowSec) * time.Second)
	// Allow spill a bit past the hour if speech news arrives mid-bucket.
	if now.After(end) {
		return macrocal.ActiveWindow{}, 0, "", false
	}
	ev := macrocal.Event{
		ID:       fmt.Sprintf("fed_speech-live-%s", bucket.Format("20060102-15")),
		Kind:     macrocal.KindFedSpeech,
		Title:    "Fed Chair speech (live news)",
		AtET:     bucket,
		AtETRaw:  bucket.Format("2006-01-02T15:04"),
		HourET:   bucket.Hour(),
		MinuteET: 0,
	}
	return macrocal.ActiveWindow{
		Event:     ev,
		ReleaseAt: bucket,
		WindowEnd: end,
		Elapsed:   now.Sub(bucket),
	}, tone, hit, true
}
