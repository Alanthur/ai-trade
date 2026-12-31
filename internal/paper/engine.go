package paper

import (
	"fmt"
	"log/slog"
	"sync"
	"time"

	"ai-trade/internal/exchange"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// Fill is a simulated trade record.
type Fill struct {
	ID         string          `json:"id"`
	ClientID   string          `json:"client_id,omitempty"`
	StrategyID string          `json:"strategy_id,omitempty"`
	Symbol     exchange.Symbol `json:"symbol"`
	Side       exchange.Side   `json:"side"`
	Qty        string          `json:"qty"`
	Price      string          `json:"price"`
	Notional   string          `json:"notional"`
	Fee        string          `json:"fee"`
	Slippage   string          `json:"slippage"`
	Leverage   int             `json:"leverage"`
	ReduceOnly bool            `json:"reduce_only"`
	Realized   string          `json:"realized_pnl"`
	Action     string          `json:"action"` // open | increase | reduce | close
	Balance    string          `json:"balance_after"`
	Equity     string          `json:"equity_after"`
	Time       time.Time       `json:"time"`
}

// MarkSource provides the latest mark price for a symbol.
type MarkSource interface {
	Mark(symbol exchange.Symbol) (decimal.Decimal, bool)
}

// RiskChecker is called before opening/increasing a position.
type RiskChecker interface {
	AllowOpen(equity, peakEquity decimal.Decimal, leverage int, symbol exchange.Symbol) error
}

// Engine runs the paper matching account (one-way, cross, market fills only).
type Engine struct {
	mu                sync.Mutex
	acct              *Account
	fees              FeeConfig
	marks             MarkSource
	risk              RiskChecker
	store             Store
	clock             exchange.Clock
	maxLev            int
	strategyID        string
	minClose          decimal.Decimal // skip reduce/close when |realized| < this (0 = off)
	stopLoss          decimal.Decimal // legacy abs USDT stop; prefer stopLossBPS (0 = off)
	stopLossBPS       decimal.Decimal // primary stop: |loss|/notional in bps (0 = off)
	takeProfitBPS     decimal.Decimal // TP bps bypass for min_close when profit reaches threshold (0 = off)
	takeProfitAbs     decimal.Decimal // optional abs USDT TP bypass (0 = off)
	minHold           time.Duration
	stopBypassMinHold bool
	profitFloor       func(Position) (decimal.Decimal, bool)
	minOpen           decimal.Decimal // optional soft size-up target (0 = off; prefer min_open_move_usdt)
	minEdgeBPS        decimal.Decimal // assumed edge (bps) for soft size-up / poly_news proxy
	log               *slog.Logger
	// lastSkipLog avoids spamming the same hold decision every tick.
	lastSkipLog map[exchange.Symbol]time.Time
}

// EngineConfig wires the paper engine.
type EngineConfig struct {
	// ProfitFloor returns a ratcheted net stop in bps for this exact position.
	// Called under the engine lock. It must not call back into the engine.
	ProfitFloor       func(Position) (decimal.Decimal, bool)
	StopBypassMinHold bool
	InitialEquity     decimal.Decimal
	Fees              FeeConfig
	Marks             MarkSource
	Risk              RiskChecker
	Store             Store
	Clock             exchange.Clock
	MaxLeverage       int
	// StrategyID tags every fill for multi-strategy daily review.
	StrategyID string
	// MinCloseAbsPnLUSDT: skip close/reduce/flip when |realized| < this (0 disables; config default 10).
	MinCloseAbsPnLUSDT decimal.Decimal
	// StopLossAbsPnLUSDT: deprecated primary; optional abs USDT stop bypass of min_close (0 off).
	StopLossAbsPnLUSDT decimal.Decimal
	// StopLossBPS: primary stop — allow close when realized loss / notional >= this many bps
	// even if |realized| < MinCloseAbsPnLUSDT. Should be ≥ round-trip fee+slip (~16). 0 disables.
	StopLossBPS decimal.Decimal
	// TakeProfitBPS: allow close when realized profit / notional >= this many bps (bypass min_close). 0 off.
	TakeProfitBPS decimal.Decimal
	// TakeProfitAbsPnLUSDT: optional abs USDT TP bypass of min_close (0 off).
	TakeProfitAbsPnLUSDT decimal.Decimal
	// MinHold delays normal exits. StopBypassMinHold exempts protective stops.
	// Exception: hard liquidation not implemented in Phase-1 paper.
	MinHold time.Duration
	// MinOpenTargetPnLUSDT + MinEdgeBPS: optional soft size-up within available margin (0 disables; default 0).
	// Primary open filter is paper.min_open_move_usdt in the daemon.
	MinOpenTargetPnLUSDT decimal.Decimal
	MinEdgeBPS           decimal.Decimal
	// Log receives skip-close hold notices (optional; defaults to slog.Default).
	Log *slog.Logger
}

// NewEngine constructs a paper trading engine.
func NewEngine(cfg EngineConfig) *Engine {
	if cfg.Fees.TakerRate.IsZero() && cfg.Fees.SlippageBPS.IsZero() {
		cfg.Fees = DefaultFees()
	}
	if cfg.Clock == nil {
		cfg.Clock = exchange.SystemClock{}
	}
	if cfg.MaxLeverage <= 0 {
		cfg.MaxLeverage = 100
	}
	if cfg.InitialEquity.LessThanOrEqual(decimal.Zero) {
		cfg.InitialEquity = decimal.NewFromInt(500)
	}
	log := cfg.Log
	if log == nil {
		log = slog.Default()
	}
	return &Engine{
		acct:              NewAccount(cfg.InitialEquity),
		fees:              cfg.Fees,
		marks:             cfg.Marks,
		risk:              cfg.Risk,
		store:             cfg.Store,
		clock:             cfg.Clock,
		maxLev:            cfg.MaxLeverage,
		strategyID:        cfg.StrategyID,
		minClose:          cfg.MinCloseAbsPnLUSDT,
		stopLoss:          cfg.StopLossAbsPnLUSDT,
		stopLossBPS:       cfg.StopLossBPS,
		takeProfitBPS:     cfg.TakeProfitBPS,
		takeProfitAbs:     cfg.TakeProfitAbsPnLUSDT,
		minHold:           cfg.MinHold,
		stopBypassMinHold: cfg.StopBypassMinHold,
		profitFloor:       cfg.ProfitFloor,
		minOpen:           cfg.MinOpenTargetPnLUSDT,
		minEdgeBPS:        cfg.MinEdgeBPS,
		log:               log,
		lastSkipLog:       make(map[exchange.Symbol]time.Time),
	}
}

// Account returns the underlying ledger (for snapshots / risk).
func (e *Engine) Account() *Account { return e.acct }

// ResetToInitial clears open positions and restores the book to initialEquity (hot paper reset).
func (e *Engine) ResetToInitial(initialEquity decimal.Decimal) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.acct.ResetToInitial(initialEquity)
	e.lastSkipLog = make(map[exchange.Symbol]time.Time)
}

// RestoreFromSnapshot reloads ledger state from latest_equity.json (startup continuity).
func (e *Engine) RestoreFromSnapshot(snap Snapshot) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.acct.RestoreSnapshot(snap); err != nil {
		return err
	}
	e.lastSkipLog = make(map[exchange.Symbol]time.Time)
	return nil
}

// Fees returns the fee config.
func (e *Engine) Fees() FeeConfig { return e.fees }

// MaxLeverage returns the configured leverage cap.
func (e *Engine) MaxLeverage() int { return e.maxLev }

// StrategyID returns the book tag used on fills.
func (e *Engine) StrategyID() string { return e.strategyID }

// UpdateMark pushes a mark into the account MTM.
func (e *Engine) UpdateMark(symbol exchange.Symbol, price decimal.Decimal) {
	e.acct.SetMark(symbol, price)
}

// Place executes a market order intent against the paper account.
func (e *Engine) Place(req exchange.OrderRequest) (exchange.OrderAck, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if req.Type != "" && req.Type != exchange.OrderTypeMarket {
		return exchange.OrderAck{}, fmt.Errorf("paper: only market orders supported in phase 1")
	}
	qty, err := decimal.NewFromString(req.Qty)
	if err != nil || !qty.GreaterThan(decimal.Zero) {
		return exchange.OrderAck{}, fmt.Errorf("paper: invalid qty %q", req.Qty)
	}
	if req.Side != exchange.SideBuy && req.Side != exchange.SideSell {
		return exchange.OrderAck{}, fmt.Errorf("paper: invalid side %q", req.Side)
	}

	lev := req.Leverage
	if lev <= 0 {
		lev = 1
	}
	if lev > e.maxLev {
		return exchange.OrderAck{}, fmt.Errorf("paper: leverage %d exceeds max %d", lev, e.maxLev)
	}

	buy := req.Side == exchange.SideBuy
	pos, hasPos := e.acct.Position(req.Symbol)

	// Determine open vs reduce from position + ReduceOnly.
	isReduce := req.ReduceOnly
	if hasPos {
		reducingLong := pos.Side == PosLong && !buy
		reducingShort := pos.Side == PosShort && buy
		if reducingLong || reducingShort {
			isReduce = true
		} else if req.ReduceOnly {
			return exchange.OrderAck{}, fmt.Errorf("paper: reduce-only but order increases position")
		}
	} else if req.ReduceOnly {
		return exchange.OrderAck{}, fmt.Errorf("paper: reduce-only with no position on %s", req.Symbol)
	}

	// The pool reads every book (including this one). Check it before
	// acquiring the wallet write lock to avoid recursively locking the wallet.
	if !isReduce && e.risk != nil {
		if err := e.risk.AllowOpen(e.acct.Equity(), e.acct.Peak(), lev, req.Symbol); err != nil {
			return exchange.OrderAck{}, err
		}
	}
	e.acct.mu.Lock()
	defer e.acct.mu.Unlock()
	mark, ok := e.lookupMark(req.Symbol)
	if !ok {
		return exchange.OrderAck{}, fmt.Errorf("paper: no mark price for %s", req.Symbol)
	}
	if isReduce {
		return e.reduceLocked(req, qty, mark, buy)
	}
	return e.openLocked(req, qty, mark, buy, lev)
}

func (e *Engine) lookupMark(symbol exchange.Symbol) (decimal.Decimal, bool) {
	if m, ok := e.acct.Marks[symbol]; ok && m.GreaterThan(decimal.Zero) {
		return m, true
	}
	if e.marks != nil {
		if m, ok := e.marks.Mark(symbol); ok && m.GreaterThan(decimal.Zero) {
			e.acct.Marks[symbol] = m
			return m, true
		}
	}
	return decimal.Zero, false
}

func (e *Engine) openLocked(req exchange.OrderRequest, qty, mark decimal.Decimal, buy bool, lev int) (exchange.OrderAck, error) {
	// Optional soft size-up (legacy min_open_target_pnl_usdt): never past available margin.
	// Primary open filter is strategy min_open_move_usdt (daemon), not blind qty inflation.
	eq := e.acct.equityLocked()
	used := e.acct.usedMarginLocked()
	avail := eq.Sub(used)
	reqQty := qty
	qty = SoftScaleOpenQty(qty, mark, e.minOpen, e.minEdgeBPS, avail, e.fees, lev)
	if qty.GreaterThan(reqQty) {
		rt := ProjectedRoundTripFees(e.fees, mark, qty)
		e.log.Info("paper open soft-sized within margin for min target PnL",
			"strategy", e.strategyID,
			"symbol", req.Symbol,
			"qty_requested", reqQty.String(),
			"qty_sized", qty.String(),
			"mark", mark.StringFixed(2),
			"min_open_target_usdt", e.minOpen.StringFixed(2),
			"min_edge_bps", e.minEdgeBPS.StringFixed(2),
			"projected_rt_fees_usdt", rt.StringFixed(4),
		)
		if e.minOpen.GreaterThan(decimal.Zero) && !rt.LessThan(e.minOpen) {
			e.log.Warn("projected round-trip fees not << min open target (venue fees may dominate)",
				"strategy", e.strategyID,
				"symbol", req.Symbol,
				"rt_fees", rt.StringFixed(4),
				"min_open_target_usdt", e.minOpen.StringFixed(2),
			)
		}
	}

	fillPrice := e.fees.ApplySlippage(mark, buy)
	slipCost := fillPrice.Sub(mark).Abs().Mul(qty)
	notional := fillPrice.Mul(qty)
	fee := e.fees.FeeOnNotional(notional)
	margin := notional.Div(decimal.NewFromInt(int64(lev)))

	need := margin.Add(fee)
	if avail.LessThan(need) {
		return exchange.OrderAck{}, fmt.Errorf("paper: insufficient margin: need %s available %s (qty=%s)", need.StringFixed(8), avail.StringFixed(8), qty.String())
	}

	side := PosLong
	if !buy {
		side = PosShort
	}

	action := "open"
	pos, hasPos := e.acct.Positions[req.Symbol]
	if hasPos {
		if pos.Side != side {
			return exchange.OrderAck{}, fmt.Errorf("paper: flip not supported; close %s first", pos.Side)
		}
		// Increase: VWAP entry.
		action = "increase"
		newQty := pos.Qty.Add(qty)
		pos.EntryPrice = pos.EntryPrice.Mul(pos.Qty).Add(fillPrice.Mul(qty)).Div(newQty)
		pos.Qty = newQty
		pos.Margin = pos.Margin.Add(margin)
		pos.Leverage = lev
		pos.MarkPrice = mark
		dir := decimal.NewFromInt(pos.Direction())
		pos.UnrealizedPnL = mark.Sub(pos.EntryPrice).Mul(pos.Qty).Mul(dir)
		pos.UpdatedAt = e.clock.Now()
	} else {
		now := e.clock.Now()
		pos = &Position{
			Symbol:        req.Symbol,
			Side:          side,
			Qty:           qty,
			EntryPrice:    fillPrice,
			Leverage:      lev,
			Margin:        margin,
			UnrealizedPnL: decimal.Zero,
			RealizedPnL:   decimal.Zero,
			MarkPrice:     mark,
			OpenedAt:      now,
			UpdatedAt:     now,
		}
		e.acct.Positions[req.Symbol] = pos
	}

	e.acct.Balance = e.acct.Balance.Sub(fee)
	e.acct.trackPeakLocked()

	fill := e.recordFill(req, qty, fillPrice, notional, fee, slipCost, lev, false, decimal.Zero, action)
	return ackFromFill(fill), nil
}

func (e *Engine) reduceLocked(req exchange.OrderRequest, qty, mark decimal.Decimal, buy bool) (exchange.OrderAck, error) {
	pos, ok := e.acct.Positions[req.Symbol]
	if !ok {
		return exchange.OrderAck{}, fmt.Errorf("paper: no position to reduce on %s", req.Symbol)
	}
	// Closing long => sell; closing short => buy.
	if pos.Side == PosLong && buy {
		return exchange.OrderAck{}, fmt.Errorf("paper: cannot reduce long with buy")
	}
	if pos.Side == PosShort && !buy {
		return exchange.OrderAck{}, fmt.Errorf("paper: cannot reduce short with sell")
	}
	if qty.GreaterThan(pos.Qty) {
		qty = pos.Qty
	}

	fillPrice := e.fees.ApplySlippage(mark, buy)
	slipCost := fillPrice.Sub(mark).Abs().Mul(qty)
	notional := fillPrice.Mul(qty)
	fee := e.fees.FeeOnNotional(notional)

	dir := decimal.NewFromInt(pos.Direction())
	gross := fillPrice.Sub(pos.EntryPrice).Mul(qty).Mul(dir)
	realized := gross.Sub(fee)

	action := "reduce"
	if qty.Equal(pos.Qty) {
		action = "close"
	}

	// The protective stop uses the same projected net PnL as the daemon.
	net := realized.Sub(e.fees.FeeOnNotional(pos.EntryPrice.Mul(qty)))
	pnlBPS := PnLBPS(pos.EntryPrice, qty, net)
	stop := net.IsNegative() && ((e.stopLossBPS.IsPositive() && pnlBPS.Abs().GreaterThanOrEqual(e.stopLossBPS)) ||
		(e.stopLoss.IsPositive() && net.Abs().GreaterThanOrEqual(e.stopLoss)))
	if e.profitFloor != nil {
		if floor, active := e.profitFloor(*pos); active && pnlBPS.LessThanOrEqual(floor) {
			stop = true
		}
	}
	if e.minHold > 0 && !(stop && e.stopBypassMinHold) {
		opened := pos.OpenedAt
		if opened.IsZero() {
			opened = pos.UpdatedAt
		}
		now := e.clock.Now()
		held := now.Sub(opened)
		if held < e.minHold {
			err := &SkipMinHoldError{
				Symbol:  req.Symbol,
				Held:    held,
				MinHold: e.minHold,
				Action:  action,
			}
			e.logSkipMinHold(err)
			return exchange.OrderAck{}, err
		}
	}

	// Force bypasses the economic floor only. Stops and profit targets use net amounts.
	if e.minClose.IsPositive() && net.Abs().LessThan(e.minClose) {
		allowBypass := req.Force || stop || (net.IsPositive() &&
			((e.takeProfitBPS.IsPositive() && pnlBPS.GreaterThanOrEqual(e.takeProfitBPS)) ||
				(e.takeProfitAbs.IsPositive() && net.GreaterThanOrEqual(e.takeProfitAbs))))
		if !allowBypass {
			unreal := mark.Sub(pos.EntryPrice).Mul(pos.Qty).Mul(dir)
			err := &SkipCloseError{
				Symbol:     req.Symbol,
				AbsPnL:     net.Abs(),
				MinAbs:     e.minClose,
				Unrealized: unreal,
				Action:     action,
			}
			e.logSkipClose(err)
			return exchange.OrderAck{}, err
		}
	}

	// Release proportional margin.
	frac := qty.Div(pos.Qty)
	released := pos.Margin.Mul(frac)
	pos.Margin = pos.Margin.Sub(released)
	pos.Qty = pos.Qty.Sub(qty)
	pos.RealizedPnL = pos.RealizedPnL.Add(realized)
	pos.MarkPrice = mark
	pos.UpdatedAt = e.clock.Now()

	e.acct.Balance = e.acct.Balance.Add(realized)
	e.acct.RealizedPnL = e.acct.RealizedPnL.Add(realized)

	if pos.Qty.IsZero() {
		action = "close"
		delete(e.acct.Positions, req.Symbol)
	} else {
		d := decimal.NewFromInt(pos.Direction())
		pos.UnrealizedPnL = mark.Sub(pos.EntryPrice).Mul(pos.Qty).Mul(d)
	}

	e.acct.trackPeakLocked()
	fill := e.recordFill(req, qty, fillPrice, notional, fee, slipCost, pos.Leverage, true, realized, action)
	return ackFromFill(fill), nil
}

func (e *Engine) logSkipMinHold(err *SkipMinHoldError) {
	now := e.clock.Now()
	if last, ok := e.lastSkipLog[err.Symbol]; ok && now.Sub(last) < 30*time.Second {
		return
	}
	e.lastSkipLog[err.Symbol] = now
	e.log.Info("skipped paper close before min hold; holding",
		"strategy", e.strategyID,
		"symbol", err.Symbol,
		"action", err.Action,
		"held_sec", err.Held.Seconds(),
		"min_hold_sec", err.MinHold.Seconds(),
	)
}

func (e *Engine) logSkipClose(err *SkipCloseError) {
	now := e.clock.Now()
	if last, ok := e.lastSkipLog[err.Symbol]; ok && now.Sub(last) < 30*time.Second {
		return
	}
	e.lastSkipLog[err.Symbol] = now
	e.log.Info("skipped paper close below min abs PnL; holding",
		"strategy", e.strategyID,
		"symbol", err.Symbol,
		"action", err.Action,
		"abs_realized_usdt", err.AbsPnL.StringFixed(8),
		"min_close_abs_pnl_usdt", err.MinAbs.StringFixed(2),
		"unrealized_usdt", err.Unrealized.StringFixed(8),
	)
}

func (e *Engine) recordFill(req exchange.OrderRequest, qty, price, notional, fee, slip decimal.Decimal, lev int, reduce bool, realized decimal.Decimal, action string) Fill {
	id := uuid.NewString()
	now := e.clock.Now()
	fill := Fill{
		ID:         id,
		ClientID:   req.ClientID,
		StrategyID: e.strategyID,
		Symbol:     req.Symbol,
		Side:       req.Side,
		Qty:        qty.String(),
		Price:      price.String(),
		Notional:   notional.StringFixed(8),
		Fee:        fee.StringFixed(8),
		Slippage:   slip.StringFixed(8),
		Leverage:   lev,
		ReduceOnly: reduce,
		Realized:   realized.StringFixed(8),
		Action:     action,
		Balance:    e.acct.Balance.StringFixed(8),
		Equity:     e.acct.equityLocked().StringFixed(8),
		Time:       now,
	}
	if e.store != nil {
		if err := e.store.AppendFill(fill); err != nil {
			e.log.Error("append paper fill", "id", id, "strategy", e.strategyID, "err", err)
		}
		if err := e.store.AppendEquity(e.acct.snapshotLocked()); err != nil {
			e.log.Error("append paper equity", "id", id, "strategy", e.strategyID, "err", err)
		}
	}
	return fill
}

func ackFromFill(f Fill) exchange.OrderAck {
	return exchange.OrderAck{
		ClientID:    f.ClientID,
		OrderID:     f.ID,
		Status:      "filled",
		FilledQty:   f.Qty,
		AvgPrice:    f.Price,
		Message:     f.Action,
		Side:        f.Side,
		Symbol:      f.Symbol,
		Fee:         f.Fee,
		RealizedPnL: f.Realized,
		StrategyID:  f.StrategyID,
	}
}

// CacheMarks adapts market.Cache-like mark lookup without importing market (to keep deps light).
type MapMarks struct {
	mu sync.RWMutex
	m  map[exchange.Symbol]decimal.Decimal
}

// NewMapMarks creates an empty mark map.
func NewMapMarks() *MapMarks {
	return &MapMarks{m: make(map[exchange.Symbol]decimal.Decimal)}
}

// Set stores a mark.
func (m *MapMarks) Set(symbol exchange.Symbol, price decimal.Decimal) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.m[symbol] = price
}

// Mark implements MarkSource.
func (m *MapMarks) Mark(symbol exchange.Symbol) (decimal.Decimal, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p, ok := m.m[symbol]
	return p, ok
}
