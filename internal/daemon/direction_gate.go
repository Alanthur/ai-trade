package daemon

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"ai-trade/internal/exchange"
	"ai-trade/internal/paper"
	"ai-trade/internal/strategy"

	"github.com/shopspring/decimal"
)

// openLeg is one currently held position across any strategy book.
type openLeg struct {
	Book   *book
	Symbol exchange.Symbol
	Side   paper.PositionSide
	Qty    decimal.Decimal
	Score  float64
	Detail string // score formula / source
}

func (l openLeg) Dir() int {
	if l.Side == paper.PosShort {
		return -1
	}
	return 1
}

// directionGateDecision is the outcome of the global one-direction check.
type directionGateDecision struct {
	Allow         bool
	Reject        bool
	RejectReason  string
	NewScore      float64
	NewDetail     string
	HeldScore     float64 // aggregated opposing score (max or sum)
	HeldAggregate string
	Opposing      []openLeg
	SameDir       bool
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

func (a *App) rememberOpenScore(strategyID string, sym exchange.Symbol, score float64) {
	if a == nil {
		return
	}
	key := a.openScoreKey(strategyID, sym)
	a.openScoreMu.Lock()
	defer a.openScoreMu.Unlock()
	if a.openScores == nil {
		a.openScores = make(map[string]float64)
	}
	a.openScores[key] = score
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
	a.openScores = make(map[string]float64)
}

func (a *App) storedOpenScore(strategyID string, sym exchange.Symbol) (float64, bool) {
	if a == nil {
		return 0, false
	}
	key := a.openScoreKey(strategyID, sym)
	a.openScoreMu.Lock()
	defer a.openScoreMu.Unlock()
	if a.openScores == nil {
		return 0, false
	}
	v, ok := a.openScores[key]
	return v, ok
}

func (a *App) buildScoreContext(b *book, sig strategy.Signal, qty, mark float64) ScoreContext {
	reg := strategy.MarketUnknown
	allow := true
	if a.regime != nil && a.regime.Enabled() {
		ok, r := a.regime.AllowOpen(b.id)
		allow = ok
		reg = r
	}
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
	if stored, ok := a.storedOpenScore(b.id, sym); ok && stored > 0 {
		return ScoreResult{
			Score:   stored,
			Parts:   map[string]float64{"stored": stored},
			Formula: fmt.Sprintf("stored=%.4f", stored),
		}
	}
	// Fallback for restored books (no in-memory open score): class×min_edge×invert×regime.
	sideEx := exchange.SideBuy
	if side == paper.PosShort {
		sideEx = exchange.SideSell
	}
	reg := strategy.MarketUnknown
	allow := true
	if a.regime != nil && a.regime.Enabled() {
		ok, r := a.regime.AllowOpen(b.id)
		allow, reg = ok, r
	} else if a.regime != nil {
		_, reg = a.regime.AllowOpen(b.id)
		allow = regimeClassAligned(b.id, reg)
	}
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
				Book:   b,
				Symbol: sym,
				Side:   side,
				Qty:    qty,
				Score:  sc.Score,
				Detail: sc.Formula,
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
		return dec
	}
	held := aggregateScores(opposing, aggMode)
	dec.HeldScore = held
	if newRes.Score > held {
		dec.Allow = true
		return dec
	}
	dec.Reject = true
	dec.RejectReason = fmt.Sprintf(
		"score too low: new=%.4f (%s) <= held_%s=%.4f opposing=%d",
		newRes.Score, newRes.Formula, aggMode, held, len(opposing),
	)
	return dec
}

// displaceOpposingLocked force-closes opposing legs. Caller MUST hold tradeMu.
func (a *App) displaceOpposingLocked(ctx context.Context, newBook *book, newSig strategy.Signal, dec directionGateDecision) error {
	reason := fmt.Sprintf(
		"direction_gate_displace new=%s %s/%s score=%.4f (%s) held_%s=%.4f",
		newBook.id, newSig.Symbol, newSig.Side, dec.NewScore, dec.NewDetail, dec.HeldAggregate, dec.HeldScore,
	)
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
				return fmt.Errorf("direction_gate: cannot displace %s/%s before min_hold (held=%.0fs): %w",
					leg.Book.id, leg.Symbol, hold.Held.Seconds(), err)
			}
			var skip *paper.SkipCloseError
			if errors.As(err, &skip) {
				return fmt.Errorf("direction_gate: cannot displace %s/%s (close gate): %w",
					leg.Book.id, leg.Symbol, err)
			}
			return fmt.Errorf("direction_gate: displace %s/%s: %w", leg.Book.id, leg.Symbol, err)
		}
		a.orderCount.Add(1)
		a.logTrade(leg.Book.id, ack, reason)
		a.notifyLossIfAny(leg.Book, leg.Symbol, ack)
		a.forgetOpenScore(leg.Book.id, leg.Symbol)
		a.log.Info("direction_gate displaced opposing position",
			"closed_strategy", leg.Book.id,
			"closed_symbol", leg.Symbol,
			"closed_side", pos.Side,
			"closed_score", fmt.Sprintf("%.4f", leg.Score),
			"new_strategy", newBook.id,
			"new_symbol", newSig.Symbol,
			"new_side", newSig.Side,
			"new_score", fmt.Sprintf("%.4f", dec.NewScore),
			"held_aggregate", dec.HeldAggregate,
			"held_score", fmt.Sprintf("%.4f", dec.HeldScore),
			"reason", "direction_gate_displace",
		)
	}
	return nil
}
