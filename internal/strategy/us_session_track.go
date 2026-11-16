package strategy

import (
	"context"
	"fmt"
	"math"
	"sync"
	"time"

	"ai-trade/internal/exchange"
	"ai-trade/internal/exchange/usstock"
)

// USSessionTrackConfig parameterizes crypto paper trades led by US equity RTH.
type USSessionTrackConfig struct {
	Qty             string
	Leverage        int
	CooldownSec     int
	LossCooldownSec int
}

// USSessionTrack opens BTC/ETH paper perps only during US RTH, following a
// short-horizon SPY/QQQ (Yahoo) risk-on/off lead. Outside RTH it is idle.
type USSessionTrack struct {
	cfg USSessionTrackConfig

	mu        sync.Mutex
	lead      usstock.LeadSnapshot
	hasLead   bool
	fired     map[exchange.Symbol]usstock.Bias
	lastFire  map[exchange.Symbol]time.Time
	coolUntil map[exchange.Symbol]time.Time
	lastLogAt time.Time
}

// NewUSSessionTrack constructs the strategy.
func NewUSSessionTrack(cfg USSessionTrackConfig) *USSessionTrack {
	if cfg.Qty == "" {
		cfg.Qty = "0.001"
	}
	if cfg.Leverage <= 0 {
		cfg.Leverage = 100
	}
	if cfg.CooldownSec == 0 {
		cfg.CooldownSec = 180
	} else if cfg.CooldownSec < 0 {
		cfg.CooldownSec = 0
	}
	if cfg.LossCooldownSec == 0 {
		cfg.LossCooldownSec = 300
	} else if cfg.LossCooldownSec < 0 {
		cfg.LossCooldownSec = 0
	}
	return &USSessionTrack{
		cfg:       cfg,
		fired:     make(map[exchange.Symbol]usstock.Bias),
		lastFire:  make(map[exchange.Symbol]time.Time),
		coolUntil: make(map[exchange.Symbol]time.Time),
	}
}

func (s *USSessionTrack) Name() string { return "us_session_track" }

// SetLead is called by the daemon after each US equity poll.
func (s *USSessionTrack) SetLead(lead usstock.LeadSnapshot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lead = lead
	s.hasLead = true
	if !lead.SessionOpen {
		// Clear fire memory so next RTH can re-enter on fresh bias.
		s.fired = make(map[exchange.Symbol]usstock.Bias)
	}
}

// LatestLead returns the last lead snapshot (for tests / logging helpers).
func (s *USSessionTrack) LatestLead() (usstock.LeadSnapshot, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lead, s.hasLead
}

func (s *USSessionTrack) NotifyLoss(symbol exchange.Symbol, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	until := at.Add(time.Duration(s.cfg.LossCooldownSec) * time.Second)
	if until.After(s.coolUntil[symbol]) {
		s.coolUntil[symbol] = until
	}
}

func (s *USSessionTrack) OnKline(context.Context, exchange.Kline) ([]Signal, error) {
	return nil, nil
}

func (s *USSessionTrack) OnTick(context.Context, exchange.Tick) ([]Signal, error) {
	return nil, nil
}

func (s *USSessionTrack) OnMark(_ context.Context, m exchange.MarkPrice) ([]Signal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.hasLead || !s.lead.SessionOpen {
		return nil, nil
	}
	bias := s.lead.Bias
	if bias != usstock.BiasLong && bias != usstock.BiasShort {
		return nil, nil
	}

	now := m.EventTime
	if now.IsZero() {
		now = time.Now()
	}
	if until, ok := s.coolUntil[m.Symbol]; ok && now.Before(until) {
		return nil, nil
	}
	if last, ok := s.lastFire[m.Symbol]; ok && s.cfg.CooldownSec > 0 {
		if now.Sub(last) < time.Duration(s.cfg.CooldownSec)*time.Second {
			return nil, nil
		}
	}
	if prev, ok := s.fired[m.Symbol]; ok && prev == bias {
		return nil, nil
	}
	// Same-session same-bias stack guard: only one crypto symbol may arm per bias.
	// Daemon one_symbol_open still enforces while a position is actually open.
	for sym, prev := range s.fired {
		if sym != m.Symbol && prev == bias {
			return nil, nil
		}
	}

	side := exchange.SideBuy
	eventKey := "us_session.rth_lead_long"
	if bias == usstock.BiasShort {
		side = exchange.SideSell
		eventKey = "us_session.rth_lead_short"
	}
	absBPS := math.Abs(s.lead.AvgReturnBPS)
	moveFrac := absBPS / 10000
	if moveFrac <= 0 {
		moveFrac = 0.0012 // floor ~12 bps so sizing can still clear min_open_move
	}

	s.fired[m.Symbol] = bias
	s.lastFire[m.Symbol] = now

	parts := make([]string, 0, len(s.lead.Symbols))
	for _, sm := range s.lead.Symbols {
		parts = append(parts, fmt.Sprintf("%s=%+.1fbps", sm.Symbol, sm.ReturnBPS))
	}
	leadDesc := fmt.Sprintf("avg=%+.1fbps", s.lead.AvgReturnBPS)
	if len(parts) > 0 {
		leadDesc = fmt.Sprintf("%s [%s]", leadDesc, joinComma(parts))
	}
	reason := fmt.Sprintf("us_session_track RTH lead %s → crypto %s %s",
		leadDesc, m.Symbol, side)

	return []Signal{{
		Symbol:    m.Symbol,
		Side:      side,
		Qty:       s.cfg.Qty,
		Leverage:  s.cfg.Leverage,
		Reason:    reason,
		MoveFrac:  moveFrac,
		MoveKnown: true,
		Horizon:   "15m",
		EventKey:  eventKey,
	}}, nil
}

func joinComma(xs []string) string {
	if len(xs) == 0 {
		return ""
	}
	out := xs[0]
	for i := 1; i < len(xs); i++ {
		out += ", " + xs[i]
	}
	return out
}

var _ Strategy = (*USSessionTrack)(nil)
var _ LossNotifier = (*USSessionTrack)(nil)
