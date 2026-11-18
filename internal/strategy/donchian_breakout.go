package strategy

import (
	"context"
	"fmt"
	"math"
	"sort"
	"sync"
	"time"

	"ai-trade/internal/exchange"
)

// DonchianBreakoutConfig parameterizes Donchian channel breakout on closed 1m bars.
type DonchianBreakoutConfig struct {
	Qty               string
	Leverage          int
	Period            int // primary channel lookback excluding current bar
	// VotePeriods (#3): multi-lookback vote into one signal. Empty → single Period.
	VotePeriods       []int
	// VoteMin minimum agreeing windows (0 → majority of VotePeriods / Period).
	VoteMin           int
	BreakoutBPS       float64
	CooldownSec        int
	LossCooldownSec   int
	Regime            RegimeConfig
	DisableRegimeGate bool
}

// DonchianBreakout goes with closes beyond the prior N-bar high/low (trend-preferring).
type DonchianBreakout struct {
	cfg    DonchianBreakoutConfig
	regime *RegimeTracker

	mu        sync.Mutex
	highs     map[exchange.Symbol][]float64
	lows      map[exchange.Symbol][]float64
	closes    map[exchange.Symbol][]float64
	last      map[exchange.Symbol]int
	lastFire  map[exchange.Symbol]time.Time
	coolUntil map[exchange.Symbol]time.Time
}

// NewDonchianBreakout constructs a Donchian breakout strategy.
func NewDonchianBreakout(cfg DonchianBreakoutConfig) *DonchianBreakout {
	if cfg.Qty == "" {
		cfg.Qty = "0.001"
	}
	if cfg.Leverage <= 0 {
		cfg.Leverage = 100
	}
	if cfg.Period <= 1 {
		cfg.Period = 20
	}
	cfg.VotePeriods = normalizeVotePeriods(cfg.VotePeriods, cfg.Period)
	if cfg.VoteMin <= 0 {
		cfg.VoteMin = (len(cfg.VotePeriods) + 1) / 2
		if cfg.VoteMin < 1 {
			cfg.VoteMin = 1
		}
	}
	if cfg.BreakoutBPS < 0 {
		cfg.BreakoutBPS = 5
	}
	if cfg.CooldownSec == 0 {
		cfg.CooldownSec = 120
	} else if cfg.CooldownSec < 0 {
		cfg.CooldownSec = 0
	}
	if cfg.LossCooldownSec == 0 {
		cfg.LossCooldownSec = 180
	} else if cfg.LossCooldownSec < 0 {
		cfg.LossCooldownSec = 0
	}
	return &DonchianBreakout{
		cfg:       cfg,
		regime:    NewRegimeTracker(cfg.Regime),
		highs:     make(map[exchange.Symbol][]float64),
		lows:      make(map[exchange.Symbol][]float64),
		closes:    make(map[exchange.Symbol][]float64),
		last:      make(map[exchange.Symbol]int),
		lastFire:  make(map[exchange.Symbol]time.Time),
		coolUntil: make(map[exchange.Symbol]time.Time),
	}
}

func normalizeVotePeriods(periods []int, primary int) []int {
	seen := map[int]bool{}
	out := make([]int, 0, len(periods)+1)
	add := func(n int) {
		if n <= 1 || seen[n] {
			return
		}
		seen[n] = true
		out = append(out, n)
	}
	for _, n := range periods {
		add(n)
	}
	if len(out) == 0 {
		add(primary)
	}
	sort.Ints(out)
	return out
}

func (s *DonchianBreakout) Name() string { return "donchian_breakout" }

func (s *DonchianBreakout) maxPeriod() int {
	max := s.cfg.Period
	for _, n := range s.cfg.VotePeriods {
		if n > max {
			max = n
		}
	}
	return max
}

func (s *DonchianBreakout) NotifyLoss(symbol exchange.Symbol, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	until := at.Add(time.Duration(s.cfg.LossCooldownSec) * time.Second)
	if until.After(s.coolUntil[symbol]) {
		s.coolUntil[symbol] = until
	}
}

func (s *DonchianBreakout) OnTick(context.Context, exchange.Tick) ([]Signal, error) {
	return nil, nil
}

func (s *DonchianBreakout) OnMark(_ context.Context, m exchange.MarkPrice) ([]Signal, error) {
	px, err := parseFloat(m.Price)
	if err != nil || px <= 0 {
		return nil, nil
	}
	if !s.cfg.DisableRegimeGate {
		s.regime.ObserveMark(m.Symbol, px)
	}
	return nil, nil
}

func (s *DonchianBreakout) OnKline(_ context.Context, k exchange.Kline) ([]Signal, error) {
	if !k.Closed {
		return nil, nil
	}
	if k.Interval != "" && k.Interval != exchange.Interval1m {
		return nil, nil
	}
	h, errH := parseFloat(k.High)
	l, errL := parseFloat(k.Low)
	c, errC := parseFloat(k.Close)
	if errH != nil || errL != nil || errC != nil || c <= 0 {
		return nil, nil
	}
	if h <= 0 {
		h = c
	}
	if l <= 0 {
		l = c
	}

	if !s.cfg.DisableRegimeGate {
		reg := s.regime.ObserveMark(k.Symbol, c)
		if reg != RegimeTrend {
			s.mu.Lock()
			s.appendBar(k.Symbol, h, l, c)
			s.mu.Unlock()
			return nil, nil
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	now := k.CloseTime
	if now.IsZero() {
		now = time.Now()
	}
	if until, ok := s.coolUntil[k.Symbol]; ok && now.Before(until) {
		s.appendBar(k.Symbol, h, l, c)
		return nil, nil
	}
	if last, ok := s.lastFire[k.Symbol]; ok && s.cfg.CooldownSec > 0 {
		if now.Sub(last) < time.Duration(s.cfg.CooldownSec)*time.Second {
			s.appendBar(k.Symbol, h, l, c)
			return nil, nil
		}
	}

	prevHighs := s.highs[k.Symbol]
	prevLows := s.lows[k.Symbol]
	periods := s.cfg.VotePeriods
	need := s.cfg.VoteMin
	if need <= 0 {
		need = (len(periods) + 1) / 2
	}

	var sigs []Signal
	upVotes, dnVotes := 0, 0
	var upDist, dnDist float64
	voted := make([]int, 0, len(periods))
	for _, n := range periods {
		if len(prevHighs) < n || len(prevLows) < n {
			continue
		}
		chHi, chLo := donchianLast(prevHighs[len(prevHighs)-n:], prevLows[len(prevLows)-n:], n)
		if chHi <= 0 || chLo <= 0 {
			continue
		}
		upThresh := chHi * (1 + s.cfg.BreakoutBPS/10000)
		dnThresh := chLo * (1 - s.cfg.BreakoutBPS/10000)
		if c >= upThresh {
			upVotes++
			voted = append(voted, n)
			if d := c - chHi; d > upDist {
				upDist = d
			}
		} else if c <= dnThresh {
			dnVotes++
			voted = append(voted, -n)
			if d := chLo - c; d > dnDist {
				dnDist = d
			}
		}
	}

	dir := 0
	dist := 0.0
	if upVotes >= need && upVotes > dnVotes {
		dir = 1
		dist = upDist
	} else if dnVotes >= need && dnVotes > upVotes {
		dir = -1
		dist = dnDist
	}
	if dir != 0 && s.last[k.Symbol] != dir {
		s.last[k.Symbol] = dir
		s.lastFire[k.Symbol] = now
		side := exchange.SideBuy
		eventKey := "donchian.break_high"
		reason := fmt.Sprintf("donchian multi-vote high periods=%v votes_up=%d/%d need=%d close=%.4f regime=trend",
			periods, upVotes, len(periods), need, c)
		if dir < 0 {
			side = exchange.SideSell
			eventKey = "donchian.break_low"
			reason = fmt.Sprintf("donchian multi-vote low periods=%v votes_dn=%d/%d need=%d close=%.4f regime=trend",
				periods, dnVotes, len(periods), need, c)
		}
		quality := float64(max(upVotes, dnVotes)) / float64(len(periods))
		if quality <= 0 {
			quality = 1
		}
		sigs = []Signal{{
			Symbol:         k.Symbol,
			Side:           side,
			Qty:            s.cfg.Qty,
			Leverage:       s.cfg.Leverage,
			Reason:         reason,
			MoveFrac:       math.Abs(dist) / c,
			MoveKnown:      true,
			Horizon:        "1m",
			EventKey:       eventKey,
			PatternQuality: quality,
		}}
		_ = voted
	}

	s.appendBar(k.Symbol, h, l, c)
	return sigs, nil
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func (s *DonchianBreakout) appendBar(symbol exchange.Symbol, h, l, c float64) {
	capN := s.maxPeriod() * 3
	if capN < s.cfg.Period*3 {
		capN = s.cfg.Period * 3
	}
	highs := append(s.highs[symbol], h)
	lows := append(s.lows[symbol], l)
	closes := append(s.closes[symbol], c)
	if len(highs) > capN {
		highs = highs[len(highs)-capN:]
		lows = lows[len(lows)-capN:]
		closes = closes[len(closes)-capN:]
	}
	s.highs[symbol] = highs
	s.lows[symbol] = lows
	s.closes[symbol] = closes
}

func (s *DonchianBreakout) SeedBars(symbol exchange.Symbol, highs, lows, closes []float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.highs[symbol] = append([]float64(nil), highs...)
	s.lows[symbol] = append([]float64(nil), lows...)
	s.closes[symbol] = append([]float64(nil), closes...)
	s.last[symbol] = 0
	delete(s.lastFire, symbol)
	delete(s.coolUntil, symbol)
}

func (s *DonchianBreakout) SetDisableRegimeGate(v bool) {
	s.cfg.DisableRegimeGate = v
}

var _ Strategy = (*DonchianBreakout)(nil)
var _ LossNotifier = (*DonchianBreakout)(nil)
