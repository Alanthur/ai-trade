package strategy

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"sync"
	"time"

	"ai-trade/internal/exchange"
	"ai-trade/internal/exchange/usstock"
	"ai-trade/internal/signals/macrocal"
	"ai-trade/internal/signals/news"
	"ai-trade/internal/strategy/steering"
)

// MacroEventScalpConfig parameterizes US macro-event volatility scalps on BTC/ETH paper.
//
// Signal stack (honest limitations — no profit guarantee):
//  1. Schedule: embedded macrocal (CPI/NFP/FOMC/PPI/PCE/FED_SPEECH) ± optional JSON overlay
//  2. Live Fed Chair path: news headlines mentioning Powell/Fed Chair + hawkish/dovish
//     lexicon synthesize a same-hour FED_SPEECH window (no calendar row required).
//  3. Direction: steering news+Polymarket bias, refined by macro / speech lexicon
//     (hawkish → short; dovish → long). NOT official consensus surprise.
//  4. Optional SPY/QQQ impulse confirm when lead feed is live.
//
// Discipline: short post-release / speech window only; one open + one exit per event id;
// time-stop ForceClose; independent book; enabled:false → never constructed (complete no-op).
// Does NOT gate other strategies.
type MacroEventScalpConfig struct {
	Qty      string
	Leverage int
	// PostWindowSec: seconds after release when new opens are allowed (default 900 = 15m).
	PostWindowSec int
	// PrePadSec: seconds before release to arm (clock skew; default 30).
	PrePadSec int
	// MaxHoldSec: force-flat after this many seconds in the trade (default 600 = 10m).
	MaxHoldSec int
	// MinNewsAbsScore: |news| below this → ignore news lean (default 0.12).
	MinNewsAbsScore float64
	// LeadConfirmBPS: optional |SPY/QQQ avg| to confirm direction (default 8).
	LeadConfirmBPS float64
	// RequireLeadConfirm: nil/false = news/poly alone OK; true = need lead impulse agree.
	RequireLeadConfirm *bool
	// RequireAligned: nil/false = directional news OR poly OK; true = need aligned.
	RequireAligned *bool
	// CalendarPath: optional JSON overlay (default data/macro/calendar.json).
	CalendarPath string
	// OneSymbolPerEvent: nil/true = open at most one symbol per event (default on).
	OneSymbolPerEvent *bool
	// EnableFedSpeech: nil/true = calendar + live news hawk/dove speech path (default on).
	EnableFedSpeech *bool
	// SpeechWindowSec: live FED_SPEECH open window from ET hour bucket (default 1200 = 20m).
	SpeechWindowSec int
	// RequireSpeechTone: nil/true = live speech needs clear hawk/dove tag (default on).
	RequireSpeechTone *bool
	CooldownSec     int
	LossCooldownSec int
}

func (c MacroEventScalpConfig) requireLead() bool {
	return c.RequireLeadConfirm != nil && *c.RequireLeadConfirm
}

func (c MacroEventScalpConfig) requireAligned() bool {
	return c.RequireAligned != nil && *c.RequireAligned
}

func (c MacroEventScalpConfig) oneSymbol() bool {
	if c.OneSymbolPerEvent == nil {
		return true
	}
	return *c.OneSymbolPerEvent
}

func (c MacroEventScalpConfig) fedSpeechOn() bool {
	if c.EnableFedSpeech == nil {
		return true
	}
	return *c.EnableFedSpeech
}

func (c MacroEventScalpConfig) requireSpeechTone() bool {
	if c.RequireSpeechTone == nil {
		return true
	}
	return *c.RequireSpeechTone
}

// MacroEventScalp scalps BTC/ETH paper around US macro releases.
type MacroEventScalp struct {
	cfg MacroEventScalpConfig

	mu sync.Mutex

	events     []EventView
	calSource  string
	calLoaded  bool
	calLoadErr string

	dec    steering.Decision
	hasDec bool

	lead    usstock.LeadSnapshot
	hasLead bool

	// Per-event one-shot state.
	openedEvent map[string]bool
	exitedEvent map[string]bool
	openSide    map[exchange.Symbol]int // +1 long / -1 short
	openAt      map[exchange.Symbol]time.Time
	openEvent   map[exchange.Symbol]string

	coolUntil map[exchange.Symbol]time.Time
	lastFire  map[exchange.Symbol]time.Time

	lastIdleLog   time.Time
	lastNoFeedLog time.Time
	lastSkipLog   time.Time
}

// EventView is a thin alias so tests can inject calendars without importing macrocal details.
type EventView = macrocal.Event

// NewMacroEventScalp constructs the strategy and loads the calendar eagerly.
func NewMacroEventScalp(cfg MacroEventScalpConfig) *MacroEventScalp {
	if cfg.Qty == "" {
		cfg.Qty = "0.001"
	}
	if cfg.Leverage <= 0 {
		cfg.Leverage = 100
	}
	if cfg.PostWindowSec <= 0 {
		cfg.PostWindowSec = 900
	}
	if cfg.PrePadSec < 0 {
		cfg.PrePadSec = 0
	} else if cfg.PrePadSec == 0 {
		cfg.PrePadSec = 30
	}
	if cfg.MaxHoldSec <= 0 {
		cfg.MaxHoldSec = 600
	}
	if cfg.MinNewsAbsScore <= 0 {
		cfg.MinNewsAbsScore = 0.12
	}
	if cfg.LeadConfirmBPS <= 0 {
		cfg.LeadConfirmBPS = 8
	}
	if cfg.CalendarPath == "" {
		cfg.CalendarPath = "data/macro/calendar.json"
	}
	if cfg.SpeechWindowSec <= 0 {
		cfg.SpeechWindowSec = 1200
	}
	if cfg.CooldownSec == 0 {
		cfg.CooldownSec = 120
	} else if cfg.CooldownSec < 0 {
		cfg.CooldownSec = 0
	}
	if cfg.LossCooldownSec == 0 {
		cfg.LossCooldownSec = 300
	} else if cfg.LossCooldownSec < 0 {
		cfg.LossCooldownSec = 0
	}

	s := &MacroEventScalp{
		cfg:         cfg,
		openedEvent: make(map[string]bool),
		exitedEvent: make(map[string]bool),
		openSide:    make(map[exchange.Symbol]int),
		openAt:      make(map[exchange.Symbol]time.Time),
		openEvent:   make(map[exchange.Symbol]string),
		coolUntil:   make(map[exchange.Symbol]time.Time),
		lastFire:    make(map[exchange.Symbol]time.Time),
	}
	s.reloadCalendarLocked(time.Now())
	return s
}

func (s *MacroEventScalp) Name() string { return "macro_event_scalp" }

// SetDecision receives the latest news+Polymarket steering decision from the daemon.
func (s *MacroEventScalp) SetDecision(d steering.Decision) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dec = d
	s.hasDec = true
}

// SetLead receives SPY/QQQ lead snapshots (optional confirm).
func (s *MacroEventScalp) SetLead(lead usstock.LeadSnapshot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lead = lead
	s.hasLead = true
}

// NotifyLoss pauses after a losing close.
func (s *MacroEventScalp) NotifyLoss(symbol exchange.Symbol, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cfg.LossCooldownSec <= 0 {
		return
	}
	until := at.Add(time.Duration(s.cfg.LossCooldownSec) * time.Second)
	if cur, ok := s.coolUntil[symbol]; !ok || until.After(cur) {
		s.coolUntil[symbol] = until
	}
}

func (s *MacroEventScalp) OnKline(context.Context, exchange.Kline) ([]Signal, error) {
	return nil, nil
}

func (s *MacroEventScalp) OnTick(context.Context, exchange.Tick) ([]Signal, error) {
	return nil, nil
}

func (s *MacroEventScalp) OnMark(_ context.Context, m exchange.MarkPrice) ([]Signal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := m.EventTime
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if !s.calLoaded {
		s.reloadCalendarLocked(now)
	}

	// Time-stop / force exit first (even outside window).
	if sig, ok := s.maybeTimeStopLocked(m.Symbol, now); ok {
		return []Signal{sig}, nil
	}

	if !s.hasDec {
		s.logNoFeedLocked(now, "steering decision missing — waiting for news/Polymarket refresh")
		return nil, nil
	}

	win, speechTone, speechHit, ok := s.activeWindowLocked(now)
	if !ok {
		s.logIdleLocked(now)
		return nil, nil
	}

	// Only open after release (Elapsed >= 0); pre-pad is arm-only.
	if win.Elapsed < 0 {
		return nil, nil
	}

	eid := win.Event.ID
	if s.openedEvent[eid] || s.exitedEvent[eid] {
		return nil, nil
	}
	if until, cool := s.coolUntil[m.Symbol]; cool && now.Before(until) {
		return nil, nil
	}
	if s.cfg.oneSymbol() {
		for sym, side := range s.openSide {
			if side != 0 && sym != m.Symbol {
				return nil, nil
			}
		}
	}

	dir, reason, skip := s.resolveDirectionLocked(win.Event, speechTone, speechHit)
	if skip != "" {
		s.logSkipLocked(now, win.Event, skip)
		return nil, nil
	}
	if dir == 0 {
		s.logSkipLocked(now, win.Event, "neutral bias — no scalp")
		return nil, nil
	}

	side := exchange.SideBuy
	if dir < 0 {
		side = exchange.SideSell
	}

	// Mark event opened (one-shot). Track for time-stop.
	s.openedEvent[eid] = true
	s.openSide[m.Symbol] = dir
	s.openAt[m.Symbol] = now
	s.openEvent[m.Symbol] = eid
	s.lastFire[m.Symbol] = now
	if s.cfg.CooldownSec > 0 {
		s.coolUntil[m.Symbol] = now.Add(time.Duration(s.cfg.CooldownSec) * time.Second)
	}

	moveFrac := 0.0
	moveKnown := false
	if s.hasLead && math.Abs(s.lead.AvgReturnBPS) > 0 {
		moveFrac = BPSToFrac(math.Abs(s.lead.AvgReturnBPS))
		moveKnown = true
	}

	fullReason := fmt.Sprintf("macro_event_scalp %s %s dir=%d %s cal=%s",
		win.Event.Kind, win.Event.Title, dir, reason, s.calSource)
	slog.Info("macro_event_scalp open",
		"event", eid, "kind", string(win.Event.Kind), "symbol", string(m.Symbol),
		"side", side, "reason", reason, "elapsed_sec", int(win.Elapsed.Seconds()),
		"cal", s.calSource)

	eventKey := macroEventKey(win.Event.Kind)
	return []Signal{{
		Symbol:    m.Symbol,
		Side:      side,
		Qty:       s.cfg.Qty,
		Leverage:  s.cfg.Leverage,
		Reason:    fullReason,
		MoveFrac:  moveFrac,
		MoveKnown: moveKnown,
		Horizon:   "event",
		EventKey:  eventKey,
	}}, nil
}

func (s *MacroEventScalp) maybeTimeStopLocked(symbol exchange.Symbol, now time.Time) (Signal, bool) {
	dir, ok := s.openSide[symbol]
	if !ok || dir == 0 {
		return Signal{}, false
	}
	openedAt, ok := s.openAt[symbol]
	if !ok {
		return Signal{}, false
	}
	maxHold := time.Duration(s.cfg.MaxHoldSec) * time.Second
	if now.Sub(openedAt) < maxHold {
		return Signal{}, false
	}
	eid := s.openEvent[symbol]
	side := exchange.SideSell
	if dir < 0 {
		side = exchange.SideBuy
	}
	delete(s.openSide, symbol)
	delete(s.openAt, symbol)
	delete(s.openEvent, symbol)
	if eid != "" {
		s.exitedEvent[eid] = true
	}
	slog.Info("macro_event_scalp time_stop",
		"symbol", string(symbol), "event", eid, "hold_sec", s.cfg.MaxHoldSec)
	return Signal{
		Symbol:     symbol,
		Side:       side,
		Qty:        s.cfg.Qty,
		Leverage:   s.cfg.Leverage,
		ReduceOnly: true,
		ForceClose: true,
		Reason:     fmt.Sprintf("macro_event_scalp time_stop %ds event=%s", s.cfg.MaxHoldSec, eid),
	}, true
}

// activeWindowLocked prefers scheduled calendar windows; else live Fed Chair speech.
func (s *MacroEventScalp) activeWindowLocked(now time.Time) (macrocal.ActiveWindow, int, string, bool) {
	post := time.Duration(s.cfg.PostWindowSec) * time.Second
	pre := time.Duration(s.cfg.PrePadSec) * time.Second
	if len(s.events) > 0 {
		if win, ok := macrocal.ActiveAt(s.events, now.In(nyLocOrEST()), post, pre); ok {
			tone, hit := 0, ""
			if win.Event.Kind == macrocal.KindFedSpeech || win.Event.Kind == macrocal.KindFOMC {
				tone, hit, _ = detectFedChairSpeech(s.dec.TopNews)
				if tone == 0 {
					// Fall back to generic hawk/dove on FOMC/speech calendar rows.
					tone, hit = macroHeadlineBias(s.dec.TopNews, win.Event.Kind)
				}
			}
			return win, tone, hit, true
		}
		if win, ok := macrocal.ActiveAt(s.events, now, post, pre); ok {
			tone, hit := 0, ""
			if win.Event.Kind == macrocal.KindFedSpeech || win.Event.Kind == macrocal.KindFOMC {
				tone, hit, _ = detectFedChairSpeech(s.dec.TopNews)
				if tone == 0 {
					tone, hit = macroHeadlineBias(s.dec.TopNews, win.Event.Kind)
				}
			}
			return win, tone, hit, true
		}
	}
	if !s.cfg.fedSpeechOn() {
		return macrocal.ActiveWindow{}, 0, "", false
	}
	win, tone, hit, ok := synthesizeFedSpeechWindow(now, s.cfg.SpeechWindowSec, s.dec.TopNews)
	if !ok {
		return macrocal.ActiveWindow{}, 0, "", false
	}
	if s.cfg.requireSpeechTone() && tone == 0 {
		s.logSkipLocked(now, win.Event, "fed speech mentioned but hawk/dove tone unclear")
		return macrocal.ActiveWindow{}, 0, "", false
	}
	return win, tone, hit, true
}

func (s *MacroEventScalp) resolveDirectionLocked(ev macrocal.Event, speechTone int, speechHit string) (dir int, reason string, skip string) {
	dec := s.dec
	if s.cfg.requireAligned() && !dec.Aligned {
		return 0, "", "require_aligned but news/poly not aligned"
	}

	// 0) Fed Chair / FOMC speech hawk-dove takes priority when classified.
	if speechTone != 0 && (ev.Kind == macrocal.KindFedSpeech || ev.Kind == macrocal.KindFOMC || speechHit != "") {
		label := "hawkish→short"
		if speechTone > 0 {
			label = "dovish→long"
		}
		reason = fmt.Sprintf("fed_speech_tone=%s hit=%s", label, speechHit)
		return speechTone, reason, ""
	}
	if ev.Kind == macrocal.KindFedSpeech && s.cfg.requireSpeechTone() && speechTone == 0 {
		return 0, "", "FED_SPEECH requires clear hawk/dove tone"
	}

	// 1) Macro headline lexicon from TopNews (steering already truncated).
	lexDir, lexHit := macroHeadlineBias(dec.TopNews, ev.Kind)
	// 2) Steering bias.
	steerDir := 0
	switch dec.Bias {
	case steering.BiasLong:
		steerDir = 1
	case steering.BiasShort:
		steerDir = -1
	}
	if math.Abs(dec.NewsScore) < s.cfg.MinNewsAbsScore && steerDir != 0 && dec.NewsTag == news.Neutral && dec.PolyTag == news.Neutral {
		steerDir = 0
	}

	dir = steerDir
	reason = fmt.Sprintf("steer=%s news=%.2f poly=%.2f", dec.Bias, dec.NewsScore, dec.PolyYesAvg)
	if lexHit != "" {
		if lexDir != 0 {
			dir = lexDir
			reason = fmt.Sprintf("macro_lex=%s; %s", lexHit, reason)
		} else {
			reason = fmt.Sprintf("macro_lex_neutral=%s; %s", lexHit, reason)
		}
	}

	// 3) Optional lead confirm / veto.
	leadDir := 0
	leadBPS := 0.0
	if s.hasLead {
		leadBPS = s.lead.AvgReturnBPS
		if math.Abs(leadBPS) >= s.cfg.LeadConfirmBPS {
			if leadBPS > 0 {
				leadDir = 1
			} else {
				leadDir = -1
			}
		}
	}
	if s.cfg.requireLead() {
		if leadDir == 0 {
			return 0, "", fmt.Sprintf("require_lead_confirm but |lead|=%.1f < %.1f bps", math.Abs(leadBPS), s.cfg.LeadConfirmBPS)
		}
		if dir != 0 && leadDir != dir {
			return 0, "", fmt.Sprintf("lead disagrees (lead=%d bias=%d)", leadDir, dir)
		}
		if dir == 0 {
			dir = leadDir
			reason = fmt.Sprintf("lead_only bps=%.1f; %s", leadBPS, reason)
		} else {
			reason = fmt.Sprintf("lead_confirm bps=%.1f; %s", leadBPS, reason)
		}
	} else if leadDir != 0 {
		if dir == 0 {
			dir = leadDir
			reason = fmt.Sprintf("lead_bias bps=%.1f; %s", leadBPS, reason)
		} else if leadDir == dir {
			reason = fmt.Sprintf("lead_agree bps=%.1f; %s", leadBPS, reason)
		} else {
			// Soft damp: lead fights news — skip rather than fight the tape.
			return 0, "", fmt.Sprintf("lead fights bias (lead=%d bias=%d bps=%.1f)", leadDir, dir, leadBPS)
		}
	}

	if dir == 0 {
		return 0, reason, "no directional surprise proxy"
	}
	return dir, reason, ""
}

func (s *MacroEventScalp) reloadCalendarLocked(now time.Time) {
	loc := nyLocOrEST()
	events, src, err := macrocal.LoadWithOptionalFile(s.cfg.CalendarPath, loc)
	s.events = events
	s.calSource = src
	s.calLoaded = true
	if err != nil {
		s.calLoadErr = err.Error()
		slog.Warn("macro_event_scalp calendar overlay error; using embedded",
			"err", err.Error(), "path", s.cfg.CalendarPath, "n", len(events))
	} else {
		s.calLoadErr = ""
		next, ok := macrocal.NextAfter(events, now.In(loc))
		msg := fmt.Sprintf("loaded %d events source=%s", len(events), src)
		if ok {
			msg += fmt.Sprintf(" next=%s %s", next.Kind, next.AtET.Format("2006-01-02 15:04 ET"))
		}
		slog.Info("macro_event_scalp calendar", "msg", msg)
	}
}

func (s *MacroEventScalp) logIdleLocked(now time.Time) {
	if now.Sub(s.lastIdleLog) < 30*time.Minute {
		return
	}
	s.lastIdleLog = now
	next, ok := macrocal.NextAfter(s.events, now.In(nyLocOrEST()))
	if !ok {
		slog.Info("macro_event_scalp idle", "reason", "no upcoming embedded events")
		return
	}
	slog.Info("macro_event_scalp idle",
		"next", string(next.Kind), "title", next.Title,
		"at_et", next.AtET.Format("2006-01-02 15:04"),
		"cal", s.calSource)
}

func (s *MacroEventScalp) logNoFeedLocked(now time.Time, why string) {
	if now.Sub(s.lastNoFeedLog) < 5*time.Minute {
		return
	}
	s.lastNoFeedLog = now
	slog.Info("macro_event_scalp no-op", "why", why, "cal", s.calSource, "cal_err", s.calLoadErr)
}

func (s *MacroEventScalp) logSkipLocked(now time.Time, ev macrocal.Event, why string) {
	if now.Sub(s.lastSkipLog) < 2*time.Minute {
		return
	}
	s.lastSkipLog = now
	slog.Info("macro_event_scalp skip", "event", ev.ID, "kind", string(ev.Kind), "why", why)
}

// macroHeadlineBias maps hotter/cooler / hawkish/dovish lexicon → crypto bias.
// Convention (common but NOT guaranteed): hawkish surprise → risk-off → short crypto.
func macroHeadlineBias(headlines []string, kind macrocal.Kind) (dir int, hit string) {
	blob := strings.ToLower(strings.Join(headlines, " || "))
	if blob == "" {
		return 0, ""
	}
	kindKeys := macroKindKeywords(kind)
	mentions := false
	for _, k := range kindKeys {
		if strings.Contains(blob, k) {
			mentions = true
			break
		}
	}
	// Also accept generic macro tokens when inside an active event window.
	if !mentions {
		for _, k := range []string{"inflation", "jobs report", "nonfarm", "non-farm", "fed ", "fomc", "rate decision", "payroll"} {
			if strings.Contains(blob, k) {
				mentions = true
				break
			}
		}
	}
	if !mentions {
		return 0, ""
	}

	hawk := []string{
		"hotter", "higher than expected", "above expectations", "beat expectations",
		"strong jobs", "jobs beat", "hawkish", "rate hike", "hikes rates",
		"sticky inflation", "inflation surge", "cpi rises", "cpi jump", "cpi soar",
		"higher for longer", "restrictive", "not ready to cut",
	}
	dove := []string{
		"cooler", "lower than expected", "below expectations", "miss expectations",
		"misses expectations", "weak jobs", "jobs miss", "soft payroll", "dovish",
		"rate cut", "cuts rates", "inflation cools", "cpi cools", "cpi soft", "cpi fall",
		"soft landing", "progress on inflation",
	}
	score := 0
	hitParts := make([]string, 0, 2)
	for _, w := range hawk {
		if strings.Contains(blob, w) {
			score--
			hitParts = append(hitParts, "hawk:"+w)
		}
	}
	for _, w := range dove {
		if strings.Contains(blob, w) {
			score++
			hitParts = append(hitParts, "dove:"+w)
		}
	}
	if score > 0 {
		return 1, strings.Join(hitParts, ",")
	}
	if score < 0 {
		return -1, strings.Join(hitParts, ",")
	}
	return 0, strings.Join(hitParts, ",")
}

// macroEventKey maps calendar Kind → scorable-signal-events catalog id.
func macroEventKey(kind macrocal.Kind) string {
	switch kind {
	case macrocal.KindCPI:
		return "macro.cpi_window"
	case macrocal.KindNFP:
		return "macro.nfp_window"
	case macrocal.KindFOMC:
		return "macro.fomc_window"
	case macrocal.KindPPI:
		return "macro.ppi_window"
	case macrocal.KindPCE:
		return "macro.pce_window"
	case macrocal.KindFedSpeech:
		return "macro.fed_speech_window"
	default:
		return "macro.other_window"
	}
}

func macroKindKeywords(kind macrocal.Kind) []string {
	switch kind {
	case macrocal.KindCPI:
		return []string{"cpi", "consumer price", "inflation"}
	case macrocal.KindNFP:
		return []string{"nonfarm", "non-farm", "nfp", "payroll", "jobs report", "employment"}
	case macrocal.KindFOMC:
		return []string{"fomc", "fed rate", "federal reserve", "rate decision", "interest rate"}
	case macrocal.KindFedSpeech:
		return []string{"powell", "fed chair", "federal reserve chair", "fed chief", "remarks", "testimony"}
	case macrocal.KindPPI:
		return []string{"ppi", "producer price"}
	case macrocal.KindPCE:
		return []string{"pce", "core pce", "personal consumption"}
	default:
		return []string{"cpi", "nfp", "fomc", "powell", "inflation", "payroll"}
	}
}

func nyLocOrEST() *time.Location {
	loc, err := usstock.NewYorkLocation()
	if err != nil || loc == nil {
		return time.FixedZone("EST", -5*3600)
	}
	return loc
}

// SeedCalendar injects events for tests (bypasses file load).
func (s *MacroEventScalp) SeedCalendar(events []macrocal.Event, source string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = events
	s.calSource = source
	s.calLoaded = true
}

// SeedOpen marks an open for time-stop tests.
func (s *MacroEventScalp) SeedOpen(symbol exchange.Symbol, dir int, at time.Time, eventID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.openSide[symbol] = dir
	s.openAt[symbol] = at
	s.openEvent[symbol] = eventID
	s.openedEvent[eventID] = true
}

var (
	_ Strategy       = (*MacroEventScalp)(nil)
	_ USLeadReceiver = (*MacroEventScalp)(nil)
	_ LossNotifier   = (*MacroEventScalp)(nil)
)
