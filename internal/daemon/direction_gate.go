package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"ai-trade/internal/exchange"
	"ai-trade/internal/paper"
	"ai-trade/internal/strategy"

	"github.com/shopspring/decimal"
)

// Reason codes for direction-gate decisions (stable for log mining / score tuning).
const (
	ReasonAllowSameDir       = "allow_same_dir"
	ReasonRejectScoreTooLow  = "reject_score_too_low"
	ReasonDisplaceForceClose = "displace_force_close"
)

// Outcomes for direction-gate decisions.
const (
	OutcomeAllow    = "allow"
	OutcomeReject   = "reject"
	OutcomeDisplace = "displace"
)

// openScoreRecord stores the event score (+ metadata) at open for later held-leg compares.
type openScoreRecord struct {
	Score    float64
	EventKey string
	Horizon  string
	Formula  string
	Parts    map[string]float64
}

// openLeg is one currently held position across any strategy book.
type openLeg struct {
	Book     *book
	Symbol   exchange.Symbol
	Side     paper.PositionSide
	Qty      decimal.Decimal
	Score    float64
	Detail   string // score formula / source
	EventKey string
	Horizon  string
	Parts    map[string]float64
}

func (l openLeg) Dir() int {
	if l.Side == paper.PosShort {
		return -1
	}
	return 1
}

// closedLeg describes a position force-closed by displace.
type closedLeg struct {
	Strategy string
	Symbol   string
	Side     string
	EventKey string
	Horizon  string
	Score    float64
	Reason   string
}

// directionGateDecision is the outcome of the global one-direction check.
type directionGateDecision struct {
	Allow         bool
	Reject        bool
	RejectReason  string
	Outcome       string // allow|reject|displace
	ReasonCode    string // allow_same_dir|reject_score_too_low|displace_force_close
	NewScore      float64
	NewDetail     string
	NewParts      map[string]float64
	EventKey      string
	Horizon       string
	HeldScore     float64 // aggregated opposing score (max or sum)
	HeldAggregate string
	Opposing      []openLeg
	SameDir       bool
	Closed        []closedLeg // populated after successful displace
}

func (a *App) scoreProvider() ScoreProvider {
	if a != nil && a.dirScore != nil {
		return a.dirScore
	}
	return SimpleScoreProvider{Gate: a.cfg.Execution.DirectionGate}
}

func (a *App) openScoreKey(strategyID string, sym exchange.Symbol) string {
	return openAtKey(strategyID, sym)
}

func (a *App) rememberOpenScore(strategyID string, sym exchange.Symbol, rec openScoreRecord) {
	if a == nil {
		return
	}
	key := a.openScoreKey(strategyID, sym)
	a.openScoreMu.Lock()
	defer a.openScoreMu.Unlock()
	if a.openScores == nil {
		a.openScores = make(map[string]openScoreRecord)
	}
	a.openScores[key] = rec
}

func (a *App) forgetOpenScore(strategyID string, sym exchange.Symbol) {
	if a == nil {
		return
	}
	key := a.openScoreKey(strategyID, sym)
	a.openScoreMu.Lock()
	defer a.openScoreMu.Unlock()
	delete(a.openScores, key)
}

func (a *App) clearAllOpenScores() {
	if a == nil {
		return
	}
	a.openScoreMu.Lock()
	defer a.openScoreMu.Unlock()
	a.openScores = make(map[string]openScoreRecord)
}

func (a *App) storedOpenScore(strategyID string, sym exchange.Symbol) (openScoreRecord, bool) {
	if a == nil {
		return openScoreRecord{}, false
	}
	key := a.openScoreKey(strategyID, sym)
	a.openScoreMu.Lock()
	defer a.openScoreMu.Unlock()
	if a.openScores == nil {
		return openScoreRecord{}, false
	}
	v, ok := a.openScores[key]
	return v, ok
}

func (a *App) buildScoreContext(b *book, sig strategy.Signal, qty, mark float64) ScoreContext {
	reg := strategy.MarketUnknown
	allow := true
	ok, r := a.regimeAllowsOpen(b.id, false, sig.Symbol)
	allow = ok && a.directionAligned(b, sig.Side, r)
	reg = r
	minEdge := a.minEdgeBPS
	if minEdge <= 0 {
		minEdge = a.cfg.Paper.EdgeBPS()
	}
	gate := a.cfg.Execution.DirectionGate
	horizon := gate.ResolveHorizon(b.id, sig.Horizon)
	eventKey := gate.ResolveEventKey(b.id, sig.EventKey, horizon)
	return ScoreContext{
		StrategyID:     b.id,
		Symbol:         sig.Symbol,
		Side:           sig.Side,
		Invert:         b.invert,
		Horizon:        horizon,
		EventKey:       eventKey,
		PatternQuality: sig.PatternQuality,
		MoveFrac:       sig.MoveFrac,
		MoveKnown:      sig.MoveKnown,
		Qty:            qty,
		Mark:           mark,
		MinEdgeBPS:     minEdge,
		Regime:         reg,
		RegimeAllow:    allow,
	}
}

func (a *App) scoreSignal(b *book, sig strategy.Signal) ScoreResult {
	qty := 0.0
	if q, err := decimal.NewFromString(sig.Qty); err == nil {
		qty = q.InexactFloat64()
	}
	mark := 0.0
	if a.cache != nil {
		marks := paper.CacheMarks{Cache: a.cache}
		if m, ok := marks.Mark(sig.Symbol); ok {
			mark = m.InexactFloat64()
		}
	}
	return a.scoreProvider().Score(a.buildScoreContext(b, sig, qty, mark))
}

func (a *App) scoreHeldLeg(b *book, sym exchange.Symbol, side paper.PositionSide, qty, mark float64) ScoreResult {
	if stored, ok := a.storedOpenScore(b.id, sym); ok && stored.Score > 0 {
		parts := stored.Parts
		if parts == nil {
			parts = map[string]float64{"stored": stored.Score}
		}
		formula := stored.Formula
		if formula == "" {
			formula = fmt.Sprintf("stored=%.4f", stored.Score)
		}
		return ScoreResult{
			Score:    stored.Score,
			Parts:    parts,
			Formula:  formula,
			EventKey: stored.EventKey,
			Horizon:  stored.Horizon,
		}
	}
	// Fallback for restored books (no in-memory open score): class×min_edge×invert×regime.
	sideEx := exchange.SideBuy
	if side == paper.PosShort {
		sideEx = exchange.SideSell
	}
	reg := strategy.MarketUnknown
	allow := true
	ok, r := a.regimeAllowsOpen(b.id, false, sym)
	allow, reg = ok, r
	if !allow && reg != strategy.MarketUnknown {
		allow = regimeClassAligned(b.id, reg)
	}
	allow = allow && a.directionAligned(b, sideEx, reg)
	minEdge := a.minEdgeBPS
	if minEdge <= 0 {
		minEdge = a.cfg.Paper.EdgeBPS()
	}
	gate := a.cfg.Execution.DirectionGate
	horizon := gate.ResolveHorizon(b.id, "") // restored leg → strategy default horizon
	ctx := ScoreContext{
		StrategyID:     b.id,
		Symbol:         sym,
		Side:           sideEx,
		Invert:         b.invert,
		Horizon:        horizon,
		EventKey:       gate.ResolveEventKey(b.id, "", horizon),
		PatternQuality: 1.0,
		MoveKnown:      false,
		Qty:            qty,
		Mark:           mark,
		MinEdgeBPS:     minEdge,
		Regime:         reg,
		RegimeAllow:    allow,
	}
	res := a.scoreProvider().Score(ctx)
	res.Formula = "fallback|" + res.Formula
	return res
}

func (a *App) collectOpenLegs() []openLeg {
	out := make([]openLeg, 0, 8)
	for _, b := range a.books {
		if b == nil || b.engine == nil {
			continue
		}
		snap := b.engine.Account().Snapshot()
		for _, pv := range snap.Positions {
			qty, err := decimal.NewFromString(pv.Qty)
			if err != nil || !qty.IsPositive() {
				continue
			}
			side := paper.PosLong
			if strings.EqualFold(pv.Side, string(paper.PosShort)) || strings.EqualFold(pv.Side, "short") {
				side = paper.PosShort
			}
			sym := exchange.Symbol(pv.Symbol)
			mark := 0.0
			if m, err := decimal.NewFromString(pv.MarkPrice); err == nil {
				mark = m.InexactFloat64()
			}
			sc := a.scoreHeldLeg(b, sym, side, qty.InexactFloat64(), mark)
			out = append(out, openLeg{
				Book:     b,
				Symbol:   sym,
				Side:     side,
				Qty:      qty,
				Score:    sc.Score,
				Detail:   sc.Formula,
				EventKey: sc.EventKey,
				Horizon:  sc.Horizon,
				Parts:    sc.Parts,
			})
		}
	}
	return out
}

func aggregateScores(legs []openLeg, mode string) float64 {
	if len(legs) == 0 {
		return 0
	}
	if mode == "sum" {
		sum := 0.0
		for _, l := range legs {
			sum += l.Score
		}
		return sum
	}
	max := legs[0].Score
	for _, l := range legs[1:] {
		if l.Score > max {
			max = l.Score
		}
	}
	return max
}

// evaluateDirectionGate applies the global one-direction rule.
// Same dir → allow; opposite + higher score → allow (caller must displace);
// opposite + score <= held → reject.
func (a *App) evaluateDirectionGate(b *book, sig strategy.Signal) directionGateDecision {
	gate := a.cfg.Execution.DirectionGate
	aggMode := gate.HeldAggregateMode()
	newRes := a.scoreSignal(b, sig)
	dec := directionGateDecision{
		NewScore:      newRes.Score,
		NewDetail:     newRes.Formula,
		NewParts:      newRes.Parts,
		EventKey:      newRes.EventKey,
		Horizon:       newRes.Horizon,
		HeldAggregate: aggMode,
	}
	wantLong := sig.Side == exchange.SideBuy
	wantDir := 1
	if !wantLong {
		wantDir = -1
	}
	legs := a.collectOpenLegs()
	opposing := make([]openLeg, 0)
	same := 0
	for _, l := range legs {
		// Ignore this book's same-symbol position — executeSignal handles flip on that book.
		if l.Book != nil && b != nil && l.Book.id == b.id && l.Symbol == sig.Symbol {
			continue
		}
		if l.Dir() == wantDir {
			same++
			continue
		}
		opposing = append(opposing, l)
	}
	dec.Opposing = opposing
	dec.SameDir = same > 0 && len(opposing) == 0
	if len(opposing) == 0 {
		dec.Allow = true
		dec.Outcome = OutcomeAllow
		dec.ReasonCode = ReasonAllowSameDir
		return dec
	}
	held := aggregateScores(opposing, aggMode)
	dec.HeldScore = held
	if newRes.Score > held {
		dec.Allow = true
		dec.Outcome = OutcomeDisplace
		dec.ReasonCode = ReasonDisplaceForceClose
		return dec
	}
	dec.Reject = true
	dec.Outcome = OutcomeReject
	dec.ReasonCode = ReasonRejectScoreTooLow
	dec.RejectReason = fmt.Sprintf(
		"score too low: new=%.4f (%s) <= held_%s=%.4f opposing=%d",
		newRes.Score, newRes.Formula, aggMode, held, len(opposing),
	)
	return dec
}

// gateDecisionPayload is the machine-parseable FULL log object for one gate decision.
type gateDecisionPayload struct {
	TS            string              `json:"ts"`
	Outcome       string              `json:"outcome"`
	ReasonCode    string              `json:"reason_code"`
	Strategy      string              `json:"strategy"`
	Symbol        string              `json:"symbol"`
	Side          string              `json:"side"`
	Dir           int                 `json:"dir"`
	EventKey      string              `json:"event_key"`
	Horizon       string              `json:"horizon"`
	EventScore    float64             `json:"event_score"`
	Factors       map[string]float64  `json:"factors"`
	Modifiers     map[string]float64  `json:"modifiers,omitempty"`
	Formula       string              `json:"formula"`
	HeldAggregate string              `json:"held_aggregate"`
	HeldScore     float64             `json:"held_score"`
	Opposing      []gateLegPayload    `json:"opposing"`
	Closed        []gateClosedPayload `json:"closed,omitempty"`
	RejectReason  string              `json:"reject_reason,omitempty"`
}

type gateLegPayload struct {
	Strategy string  `json:"strategy"`
	Symbol   string  `json:"symbol"`
	Side     string  `json:"side"`
	EventKey string  `json:"event_key"`
	Horizon  string  `json:"horizon"`
	Score    float64 `json:"score"`
}

type gateClosedPayload struct {
	Strategy    string  `json:"strategy"`
	Symbol      string  `json:"symbol"`
	Side        string  `json:"side"`
	EventKey    string  `json:"event_key"`
	Horizon     string  `json:"horizon"`
	Score       float64 `json:"score"`
	CloseReason string  `json:"close_reason"`
}

func splitScoreFactors(parts map[string]float64) (factors, modifiers map[string]float64) {
	factors = make(map[string]float64, len(parts))
	modifiers = make(map[string]float64)
	for k, v := range parts {
		if strings.HasPrefix(k, "mod_") {
			modifiers[strings.TrimPrefix(k, "mod_")] = v
			continue
		}
		factors[k] = v
	}
	if len(modifiers) == 0 {
		modifiers = nil
	}
	return factors, modifiers
}

func buildGateDecisionPayload(b *book, sig strategy.Signal, dec directionGateDecision, now time.Time) gateDecisionPayload {
	dir := 1
	if sig.Side == exchange.SideSell {
		dir = -1
	}
	strategyID := ""
	if b != nil {
		strategyID = b.id
	}
	factors, modifiers := splitScoreFactors(dec.NewParts)
	opposing := make([]gateLegPayload, 0, len(dec.Opposing))
	for _, l := range dec.Opposing {
		sid := ""
		if l.Book != nil {
			sid = l.Book.id
		}
		opposing = append(opposing, gateLegPayload{
			Strategy: sid,
			Symbol:   string(l.Symbol),
			Side:     string(l.Side),
			EventKey: l.EventKey,
			Horizon:  l.Horizon,
			Score:    l.Score,
		})
	}
	closed := make([]gateClosedPayload, 0, len(dec.Closed))
	for _, c := range dec.Closed {
		closed = append(closed, gateClosedPayload{
			Strategy:    c.Strategy,
			Symbol:      c.Symbol,
			Side:        c.Side,
			EventKey:    c.EventKey,
			Horizon:     c.Horizon,
			Score:       c.Score,
			CloseReason: c.Reason,
		})
	}
	return gateDecisionPayload{
		TS:            now.UTC().Format(time.RFC3339Nano),
		Outcome:       dec.Outcome,
		ReasonCode:    dec.ReasonCode,
		Strategy:      strategyID,
		Symbol:        string(sig.Symbol),
		Side:          string(sig.Side),
		Dir:           dir,
		EventKey:      dec.EventKey,
		Horizon:       dec.Horizon,
		EventScore:    dec.NewScore,
		Factors:       factors,
		Modifiers:     modifiers,
		Formula:       dec.NewDetail,
		HeldAggregate: dec.HeldAggregate,
		HeldScore:     dec.HeldScore,
		Opposing:      opposing,
		Closed:        closed,
		RejectReason:  dec.RejectReason,
	}
}

// logDirectionGateDecision emits human-readable INFO plus a machine-parseable JSON line
// (msg=direction_gate_decision_json) with the FULL field set for later score tuning.
func (a *App) logDirectionGateDecision(b *book, sig strategy.Signal, dec directionGateDecision) {
	if a == nil || a.log == nil {
		return
	}
	now := time.Now()
	if a.opts.Clock != nil {
		now = a.opts.Clock.Now()
	}
	p := buildGateDecisionPayload(b, sig, dec, now)
	raw, err := json.Marshal(p)
	if err != nil {
		a.log.Warn("direction_gate decision marshal failed", "err", err, "reason_code", dec.ReasonCode)
		return
	}

	human := fmt.Sprintf(
		"direction_gate decision outcome=%s reason=%s strategy=%s symbol=%s side=%s event_key=%s horizon=%s score=%.4f held_%s=%.4f opposing=%d",
		p.Outcome, p.ReasonCode, p.Strategy, p.Symbol, p.Side, p.EventKey, p.Horizon,
		p.EventScore, p.HeldAggregate, p.HeldScore, len(p.Opposing),
	)
	if len(p.Closed) > 0 {
		human += fmt.Sprintf(" closed=%d", len(p.Closed))
	}

	a.log.Info(human,
		"outcome", p.Outcome,
		"reason_code", p.ReasonCode,
		"strategy", p.Strategy,
		"symbol", p.Symbol,
		"side", p.Side,
		"dir", p.Dir,
		"event_key", p.EventKey,
		"horizon", p.Horizon,
		"event_score", fmt.Sprintf("%.4f", p.EventScore),
		"held_aggregate", p.HeldAggregate,
		"held_score", fmt.Sprintf("%.4f", p.HeldScore),
		"opposing_n", len(p.Opposing),
		"closed_n", len(p.Closed),
		"formula", p.Formula,
	)
	// Dedicated JSON line for parsers (grep direction_gate_decision_json).
	a.log.Info("direction_gate_decision_json", "json", string(raw))
}

// displaceOpposingLocked force-closes opposing legs. Caller MUST hold tradeMu.
func (a *App) displaceOpposingLocked(ctx context.Context, newBook *book, newSig strategy.Signal, dec directionGateDecision) (directionGateDecision, error) {
	reason := fmt.Sprintf(
		"direction_gate_displace new=%s %s/%s score=%.4f (%s) held_%s=%.4f",
		newBook.id, newSig.Symbol, newSig.Side, dec.NewScore, dec.NewDetail, dec.HeldAggregate, dec.HeldScore,
	)
	closed := make([]closedLeg, 0, len(dec.Opposing))
	for _, leg := range dec.Opposing {
		if leg.Book == nil || leg.Book.engine == nil {
			continue
		}
		pos, ok := leg.Book.engine.Account().Position(leg.Symbol)
		if !ok || !pos.Qty.IsPositive() {
			continue
		}
		closeSide := exchange.SideSell
		if pos.Side == paper.PosShort {
			closeSide = exchange.SideBuy
		}
		ack, err := leg.Book.router.Place(ctx, exchange.OrderRequest{
			Symbol:     leg.Symbol,
			Side:       closeSide,
			Type:       exchange.OrderTypeMarket,
			Qty:        pos.Qty.String(),
			ReduceOnly: true,
			Force:      true, // bypass min_close; still subject to min_hold
			ClientID:   leg.Book.id + "-direction-gate-displace",
		})
		if err != nil {
			var hold *paper.SkipMinHoldError
			if errors.As(err, &hold) {
				return dec, fmt.Errorf("direction_gate: cannot displace %s/%s before min_hold (held=%.0fs): %w",
					leg.Book.id, leg.Symbol, hold.Held.Seconds(), err)
			}
			var skip *paper.SkipCloseError
			if errors.As(err, &skip) {
				return dec, fmt.Errorf("direction_gate: cannot displace %s/%s (close gate): %w",
					leg.Book.id, leg.Symbol, err)
			}
			return dec, fmt.Errorf("direction_gate: displace %s/%s: %w", leg.Book.id, leg.Symbol, err)
		}
		a.orderCount.Add(1)
		a.logTrade(leg.Book.id, ack, reason)
		a.notifyLossIfAny(leg.Book, leg.Symbol, ack)
		a.forgetOpenScore(leg.Book.id, leg.Symbol)
		cl := closedLeg{
			Strategy: leg.Book.id,
			Symbol:   string(leg.Symbol),
			Side:     string(pos.Side),
			EventKey: leg.EventKey,
			Horizon:  leg.Horizon,
			Score:    leg.Score,
			Reason:   "direction_gate_displace",
		}
		closed = append(closed, cl)
		a.log.Info("direction_gate displaced opposing position",
			"closed_strategy", leg.Book.id,
			"closed_symbol", leg.Symbol,
			"closed_side", pos.Side,
			"closed_event_key", leg.EventKey,
			"closed_horizon", leg.Horizon,
			"closed_score", fmt.Sprintf("%.4f", leg.Score),
			"close_reason", "direction_gate_displace",
			"new_strategy", newBook.id,
			"new_symbol", newSig.Symbol,
			"new_side", newSig.Side,
			"new_event_key", dec.EventKey,
			"new_horizon", dec.Horizon,
			"new_score", fmt.Sprintf("%.4f", dec.NewScore),
			"held_aggregate", dec.HeldAggregate,
			"held_score", fmt.Sprintf("%.4f", dec.HeldScore),
			"reason", "direction_gate_displace",
		)
	}
	dec.Closed = closed
	return dec, nil
}
