package paper

import (
	"fmt"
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
	mu         sync.Mutex
	acct       *Account
	fees       FeeConfig
	marks      MarkSource
	risk       RiskChecker
	store      Store
	clock      exchange.Clock
	maxLev     int
	strategyID string
}

// EngineConfig wires the paper engine.
type EngineConfig struct {
	InitialEquity decimal.Decimal
	Fees          FeeConfig
	Marks         MarkSource
	Risk          RiskChecker
	Store         Store
	Clock         exchange.Clock
	MaxLeverage   int
	// StrategyID tags every fill for multi-strategy daily review.
	StrategyID string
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
	return &Engine{
		acct:       NewAccount(cfg.InitialEquity),
		fees:       cfg.Fees,
		marks:      cfg.Marks,
		risk:       cfg.Risk,
		store:      cfg.Store,
		clock:      cfg.Clock,
		maxLev:     cfg.MaxLeverage,
		strategyID: cfg.StrategyID,
	}
}

// Account returns the underlying ledger (for snapshots / risk).
func (e *Engine) Account() *Account { return e.acct }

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

	mark, ok := e.lookupMark(req.Symbol)
	if !ok {
		return exchange.OrderAck{}, fmt.Errorf("paper: no mark price for %s", req.Symbol)
	}

	lev := req.Leverage
	if lev <= 0 {
		lev = 1
	}
	if lev > e.maxLev {
		return exchange.OrderAck{}, fmt.Errorf("paper: leverage %d exceeds max %d", lev, e.maxLev)
	}

	buy := req.Side == exchange.SideBuy
	pos, hasPos := e.acct.Positions[req.Symbol]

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
	if e.risk != nil {
		if err := e.risk.AllowOpen(e.acct.equityLocked(), e.acct.PeakEquity, lev, req.Symbol); err != nil {
			return exchange.OrderAck{}, err
		}
	}

	fillPrice := e.fees.ApplySlippage(mark, buy)
	slipCost := fillPrice.Sub(mark).Abs().Mul(qty)
	notional := fillPrice.Mul(qty)
	fee := e.fees.FeeOnNotional(notional)
	margin := notional.Div(decimal.NewFromInt(int64(lev)))

	eq := e.acct.equityLocked()
	used := e.acct.usedMarginLocked()
	avail := eq.Sub(used)
	need := margin.Add(fee)
	if avail.LessThan(need) {
		return exchange.OrderAck{}, fmt.Errorf("paper: insufficient margin: need %s available %s", need.StringFixed(8), avail.StringFixed(8))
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
			UpdatedAt:     e.clock.Now(),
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

	action := "reduce"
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
		_ = e.store.AppendFill(fill)
		_ = e.store.AppendEquity(e.acct.Snapshot())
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
