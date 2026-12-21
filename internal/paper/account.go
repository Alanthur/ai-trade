package paper

import (
	"fmt"
	"sync"
	"time"

	"ai-trade/internal/exchange"

	"github.com/shopspring/decimal"
)

// PositionSide is the one-way position direction.
type PositionSide string

const (
	PosLong  PositionSide = "long"
	PosShort PositionSide = "short"
)

// Position is a one-way simulated futures position (cross margin, simplified).
type Position struct {
	Symbol        exchange.Symbol `json:"symbol"`
	Side          PositionSide    `json:"side"`
	Qty           decimal.Decimal `json:"qty"`
	EntryPrice    decimal.Decimal `json:"entry_price"`
	Leverage      int             `json:"leverage"`
	Margin        decimal.Decimal `json:"margin"`
	UnrealizedPnL decimal.Decimal `json:"unrealized_pnl"`
	RealizedPnL   decimal.Decimal `json:"realized_pnl"` // cumulative for this symbol lifetime in account
	MarkPrice     decimal.Decimal `json:"mark_price"`
	// OpenedAt is when this symbol position was first opened (not reset on increase).
	// Used for paper.min_hold_sec gating.
	OpenedAt  time.Time `json:"opened_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Direction returns +1 for long, -1 for short.
func (p Position) Direction() int64 {
	if p.Side == PosShort {
		return -1
	}
	return 1
}

// Account is the paper wallet + positions ledger.
type Account struct {
	mu sync.RWMutex

	InitialEquity decimal.Decimal
	Balance       decimal.Decimal // wallet USDT after fees and realized PnL
	PeakEquity    decimal.Decimal
	RealizedPnL   decimal.Decimal // account-level cumulative realized
	Positions     map[exchange.Symbol]*Position
	Marks         map[exchange.Symbol]decimal.Decimal
	UpdatedAt     time.Time
}

// NewAccount creates a funded paper account.
func NewAccount(initialEquity decimal.Decimal) *Account {
	if initialEquity.LessThanOrEqual(decimal.Zero) {
		initialEquity = decimal.NewFromInt(500)
	}
	now := time.Now()
	return &Account{
		InitialEquity: initialEquity,
		Balance:       initialEquity,
		PeakEquity:    initialEquity,
		RealizedPnL:   decimal.Zero,
		Positions:     make(map[exchange.Symbol]*Position),
		Marks:         make(map[exchange.Symbol]decimal.Decimal),
		UpdatedAt:     now,
	}
}

// ResetToInitial clears positions and restores balance/peak to initialEquity (in-process paper reset).
func (a *Account) ResetToInitial(initialEquity decimal.Decimal) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if initialEquity.LessThanOrEqual(decimal.Zero) {
		initialEquity = decimal.NewFromInt(500)
	}
	now := time.Now()
	a.InitialEquity = initialEquity
	a.Balance = initialEquity
	a.PeakEquity = initialEquity
	a.RealizedPnL = decimal.Zero
	a.Positions = make(map[exchange.Symbol]*Position)
	// Keep marks so sizing still works immediately after reset.
	if a.Marks == nil {
		a.Marks = make(map[exchange.Symbol]decimal.Decimal)
	}
	a.UpdatedAt = now
}

// RestoreSnapshot reloads wallet + positions from a persisted latest_equity snapshot.
func (a *Account) RestoreSnapshot(snap Snapshot) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	bal, err := decimal.NewFromString(snap.Balance)
	if err != nil {
		return fmt.Errorf("balance: %w", err)
	}
	peak := bal
	if snap.PeakEquity != "" {
		if p, err := decimal.NewFromString(snap.PeakEquity); err == nil && p.GreaterThan(decimal.Zero) {
			peak = p
		}
	}
	initEq := bal
	if snap.InitialEquity != "" {
		if ie, err := decimal.NewFromString(snap.InitialEquity); err == nil && ie.GreaterThan(decimal.Zero) {
			initEq = ie
		}
	}
	realized := decimal.Zero
	if snap.RealizedPnL != "" {
		if r, err := decimal.NewFromString(snap.RealizedPnL); err == nil {
			realized = r
		}
	}

	positions := make(map[exchange.Symbol]*Position, len(snap.Positions))
	for _, pv := range snap.Positions {
		qty, err := decimal.NewFromString(pv.Qty)
		if err != nil || !qty.GreaterThan(decimal.Zero) {
			continue
		}
		entry, _ := decimal.NewFromString(pv.EntryPrice)
		margin, _ := decimal.NewFromString(pv.Margin)
		unreal, _ := decimal.NewFromString(pv.UnrealizedPnL)
		rPnL, _ := decimal.NewFromString(pv.RealizedPnL)
		mark, _ := decimal.NewFromString(pv.MarkPrice)
		side := PosLong
		if pv.Side == string(PosShort) || pv.Side == "short" {
			side = PosShort
		}
		positions[exchange.Symbol(pv.Symbol)] = &Position{
			Symbol:        exchange.Symbol(pv.Symbol),
			Side:          side,
			Qty:           qty,
			EntryPrice:    entry,
			Leverage:      pv.Leverage,
			Margin:        margin,
			UnrealizedPnL: unreal,
			RealizedPnL:   rPnL,
			MarkPrice:     mark,
			OpenedAt:      pv.OpenedAt,
			UpdatedAt:     snap.UpdatedAt,
		}
	}
	marks := make(map[exchange.Symbol]decimal.Decimal, len(snap.Marks))
	for sym, ms := range snap.Marks {
		if m, err := decimal.NewFromString(ms); err == nil {
			marks[exchange.Symbol(sym)] = m
		}
	}

	a.InitialEquity = initEq
	a.Balance = bal
	a.PeakEquity = peak
	a.RealizedPnL = realized
	a.Positions = positions
	a.Marks = marks
	if snap.UpdatedAt.IsZero() {
		a.UpdatedAt = time.Now()
	} else {
		a.UpdatedAt = snap.UpdatedAt
	}
	return nil
}

// Snapshot is a read-only view of account equity state.
type Snapshot struct {
	Balance       string            `json:"balance"`
	Equity        string            `json:"equity"`
	UnrealizedPnL string            `json:"unrealized_pnl"`
	RealizedPnL   string            `json:"realized_pnl"`
	UsedMargin    string            `json:"used_margin"`
	Available     string            `json:"available"`
	PeakEquity    string            `json:"peak_equity"`
	DrawdownPct   string            `json:"drawdown_pct"`
	InitialEquity string            `json:"initial_equity"`
	Positions     []PositionView    `json:"positions"`
	Marks         map[string]string `json:"marks"`
	UpdatedAt     time.Time         `json:"updated_at"`
}

// PositionView is JSON-friendly position data.
type PositionView struct {
	StrategyID    string    `json:"strategy_id,omitempty"`
	Symbol        string    `json:"symbol"`
	Side          string    `json:"side"`
	Qty           string    `json:"qty"`
	EntryPrice    string    `json:"entry_price"`
	Leverage      int       `json:"leverage"`
	Margin        string    `json:"margin"`
	UnrealizedPnL string    `json:"unrealized_pnl"`
	RealizedPnL   string    `json:"realized_pnl"`
	MarkPrice     string    `json:"mark_price"`
	OpenedAt      time.Time `json:"opened_at,omitempty"`
}

// Equity returns balance + unrealized PnL. Caller must hold lock or use Snapshot helpers.
func (a *Account) equityLocked() decimal.Decimal {
	return a.Balance.Add(a.unrealizedLocked())
}

func (a *Account) unrealizedLocked() decimal.Decimal {
	sum := decimal.Zero
	for _, p := range a.Positions {
		sum = sum.Add(p.UnrealizedPnL)
	}
	return sum
}

func (a *Account) usedMarginLocked() decimal.Decimal {
	sum := decimal.Zero
	for _, p := range a.Positions {
		sum = sum.Add(p.Margin)
	}
	return sum
}

func (a *Account) drawdownPctLocked() decimal.Decimal {
	eq := a.equityLocked()
	if a.PeakEquity.LessThanOrEqual(decimal.Zero) {
		return decimal.Zero
	}
	if eq.GreaterThanOrEqual(a.PeakEquity) {
		return decimal.Zero
	}
	return a.PeakEquity.Sub(eq).Div(a.PeakEquity).Mul(decimal.NewFromInt(100))
}

func (a *Account) trackPeakLocked() {
	eq := a.equityLocked()
	if eq.GreaterThan(a.PeakEquity) {
		a.PeakEquity = eq
	}
	a.UpdatedAt = time.Now()
}

// SetMark updates the mark for a symbol and refreshes unrealized PnL.
func (a *Account) SetMark(symbol exchange.Symbol, mark decimal.Decimal) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.Marks[symbol] = mark
	if p, ok := a.Positions[symbol]; ok {
		p.MarkPrice = mark
		dir := decimal.NewFromInt(p.Direction())
		p.UnrealizedPnL = mark.Sub(p.EntryPrice).Mul(p.Qty).Mul(dir)
		p.UpdatedAt = time.Now()
	}
	a.trackPeakLocked()
}

// Equity returns current equity (balance + unrealized).
func (a *Account) Equity() decimal.Decimal {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.equityLocked()
}

// AvailableMargin returns equity minus used position margin (floored at 0).
// Each multi-strategy book has its own Account — size opens within THIS book only.
func (a *Account) AvailableMargin() decimal.Decimal {
	a.mu.RLock()
	defer a.mu.RUnlock()
	avail := a.equityLocked().Sub(a.usedMarginLocked())
	if avail.IsNegative() {
		return decimal.Zero
	}
	return avail
}

// DrawdownPct returns current drawdown vs peak as a percent (0–100 scale).
func (a *Account) DrawdownPct() decimal.Decimal {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.drawdownPctLocked()
}

// Peak returns peak equity.
func (a *Account) Peak() decimal.Decimal {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.PeakEquity
}

// Position returns a copy of the position if present.
func (a *Account) Position(symbol exchange.Symbol) (Position, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	p, ok := a.Positions[symbol]
	if !ok || p == nil {
		return Position{}, false
	}
	return *p, true
}

// OtherOpenSymbol reports whether any position exists on a symbol other than exclude.
// Used by one_symbol_open gate (e.g. us_session_track: reject ETH while BTC is open).
func (a *Account) OtherOpenSymbol(exclude exchange.Symbol) (exchange.Symbol, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	for sym, p := range a.Positions {
		if p == nil || sym == exclude {
			continue
		}
		if p.Qty.IsPositive() {
			return sym, true
		}
	}
	return "", false
}

// Snapshot builds a JSON-friendly equity snapshot.
func (a *Account) Snapshot() Snapshot {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.snapshotLocked()
}

func (a *Account) snapshotLocked() Snapshot {
	eq := a.equityLocked()
	unreal := a.unrealizedLocked()
	used := a.usedMarginLocked()
	avail := eq.Sub(used)
	if avail.IsNegative() {
		avail = decimal.Zero
	}
	snap := Snapshot{
		Balance:       a.Balance.StringFixed(8),
		Equity:        eq.StringFixed(8),
		UnrealizedPnL: unreal.StringFixed(8),
		RealizedPnL:   a.RealizedPnL.StringFixed(8),
		UsedMargin:    used.StringFixed(8),
		Available:     avail.StringFixed(8),
		PeakEquity:    a.PeakEquity.StringFixed(8),
		DrawdownPct:   a.drawdownPctLocked().StringFixed(4),
		InitialEquity: a.InitialEquity.StringFixed(8),
		Positions:     make([]PositionView, 0, len(a.Positions)),
		Marks:         make(map[string]string, len(a.Marks)),
		UpdatedAt:     a.UpdatedAt,
	}
	for sym, m := range a.Marks {
		snap.Marks[string(sym)] = m.String()
	}
	for _, p := range a.Positions {
		snap.Positions = append(snap.Positions, PositionView{
			Symbol:        string(p.Symbol),
			Side:          string(p.Side),
			Qty:           p.Qty.String(),
			EntryPrice:    p.EntryPrice.String(),
			Leverage:      p.Leverage,
			Margin:        p.Margin.StringFixed(8),
			UnrealizedPnL: p.UnrealizedPnL.StringFixed(8),
			RealizedPnL:   p.RealizedPnL.StringFixed(8),
			MarkPrice:     p.MarkPrice.String(),
			OpenedAt:      p.OpenedAt,
		})
	}
	return snap
}
