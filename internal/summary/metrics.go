package summary

import (
	"fmt"
	"sort"
	"time"

	"ai-trade/internal/paper"

	"github.com/shopspring/decimal"
)

// MetricDefinitions documents how Phase-1 report numbers are computed.
// These are honest operational definitions — NOT a claim of ≥90% model accuracy.
const MetricDefinitions = `
## 指标口径（一期 · 诚实定义）

| 指标 | 定义 |
|------|------|
| 成交笔数 (fill_count) | 当日 JSONL 中全部成交记录数（开/加/减/平） |
| 已平/减仓笔数 (closed_trade_count) | action 为 reduce 或 close 的成交笔数（有已实现盈亏） |
| **胜率 (win_rate)** | **盈利的已平/减仓笔数 / 已平/减仓笔数**。盈利 = realized_pnl > 0。未平仓开仓不计入。 |
| 方向命中率 | 一期报告不计算；属长期观察项，**不是**验收门槛，更不是已达成 90%。 |
| 已实现 PnL | 当日所有 reduce/close 的 realized_pnl 之和（已扣该笔平仓手续费） |
| 手续费合计 | 当日全部成交 fee 之和 |
| 滑点成本合计 | 当日全部成交 slippage 字段之和 |
| 最大回撤 (日内) | **池**权益曲线（各策略末知权益之和随时间推进）相对当日池峰值的最大回撤百分比 |
| 池期末权益 | 各策略当日最后一条权益快照 equity **求和**（不是单本 500）；无当日快照时对各策略 latest_equity 求和 |
| 开仓快照 | 遍历**全部**策略账本期末/latest 持仓（含跨日仓），不是只看最后写入的那一本 |
| 按策略 (by_strategy) | 按 fill.strategy_id 拆分的成交/胜率/已实现 PnL/手续费，便于同日对比 |
| 策略期末附录 | 各策略单独期末权益/余额/未实现（附录；主表用池合计） |

说明：高胜率低盈亏比仍可能亏钱；费用与滑点已计入 realized。**不要把胜率当作「准确率 ≥ 90%」**。
一期「高频纸交易」= 短持仓 WS mark/aggTrade/1m 模拟，**不是**交易所托管级超低延迟 HFT。
`

// SymbolPnL is realized PnL and fees broken down by symbol.
type SymbolPnL struct {
	Symbol       string `json:"symbol"`
	RealizedPnL  string `json:"realized_pnl"`
	Fees         string `json:"fees"`
	FillCount    int    `json:"fill_count"`
	ClosedTrades int    `json:"closed_trades"`
	Wins         int    `json:"wins"`
}

// StrategyPnL is realized PnL / fees / win rate broken down by strategy_id.
type StrategyPnL struct {
	StrategyID   string `json:"strategy_id"`
	RealizedPnL  string `json:"realized_pnl"`
	Fees         string `json:"fees"`
	FillCount    int    `json:"fill_count"`
	ClosedTrades int    `json:"closed_trades"`
	Wins         int    `json:"wins"`
	Losses       int    `json:"losses"`
	WinRate      string `json:"win_rate"`
}

// StrategyBookEnd is one strategy book's end-of-window equity (appendix; pool totals sum these).
type StrategyBookEnd struct {
	StrategyID    string `json:"strategy_id"`
	EndEquity     string `json:"end_equity"`
	EndBalance    string `json:"end_balance"`
	EndUnrealized string `json:"end_unrealized_pnl"`
	OpenCount     int    `json:"open_position_count"`
}

// DailyMetrics is the Phase-1 end-of-day aggregate.
type DailyMetrics struct {
	Date             string               `json:"date"` // YYYY-MM-DD in day-cut TZ
	Timezone         string               `json:"timezone"`
	DayStart         time.Time            `json:"day_start"`
	DayEnd           time.Time            `json:"day_end"`
	FillCount        int                  `json:"fill_count"`
	OpenFillCount    int                  `json:"open_fill_count"`    // open + increase
	ClosedTradeCount int                  `json:"closed_trade_count"` // reduce + close
	WinCount         int                  `json:"win_count"`
	LossCount        int                  `json:"loss_count"`
	BreakevenCount   int                  `json:"breakeven_count"`
	WinRate          string               `json:"win_rate"` // e.g. "0.5000" or "n/a"
	WinRateNote      string               `json:"win_rate_note"`
	RealizedPnL      string               `json:"realized_pnl"`
	TotalFees        string               `json:"total_fees"`
	TotalSlippage    string               `json:"total_slippage"`
	MaxDrawdownPct   string               `json:"max_drawdown_pct_intraday"`
	// StartEquity / EndEquity / EndBalance / EndUnrealized are **pool totals**
	// (sum across strategy books), not a single-book snapshot.
	StartEquity      string               `json:"start_equity,omitempty"`
	EndEquity        string               `json:"end_equity,omitempty"`
	EndBalance       string               `json:"end_balance,omitempty"`
	EndUnrealized    string               `json:"end_unrealized_pnl,omitempty"`
	PeakEquityDay    string               `json:"peak_equity_day,omitempty"`
	BySymbol         []SymbolPnL          `json:"by_symbol"`
	ByStrategy       []StrategyPnL        `json:"by_strategy,omitempty"`
	// ByStrategyEnd lists each book's end equity (appendix).
	ByStrategyEnd    []StrategyBookEnd    `json:"by_strategy_end,omitempty"`
	OpenPositions    []paper.PositionView `json:"open_positions"`
	EquityPoints     int                  `json:"equity_snapshot_count"`
	AccuracyClaim    string               `json:"accuracy_claim"` // always an honest disclaimer
}

// Input is the raw ledger data for one computation.
type Input struct {
	Fills  []paper.Fill
	Equity []paper.EquityRecord
	Latest *paper.Snapshot // optional legacy single-book fallback
	// LatestBooks: all strategy latest_equity.json (preferred fallback for pool + opens).
	LatestBooks []paper.BookLatest
	Date        time.Time // any instant on the desired calendar day
	Loc         *time.Location
	DayCut      string // for labeling, e.g. "local"
}

// Compute builds DailyMetrics for the calendar day of in.Date in in.Loc.
func Compute(in Input) DailyMetrics {
	loc := in.Loc
	if loc == nil {
		loc = time.Local
	}
	start, end := DayWindow(in.Date, loc)
	return computeWindow(in, start, end, FormatDate(in.Date, loc))
}

// ComputeSegment builds metrics over ALL provided fills/equity (since last paper reset),
// not a single calendar day. Used by paper auto-reset pre-reviews.
func ComputeSegment(in Input) DailyMetrics {
	loc := in.Loc
	if loc == nil {
		loc = time.Local
	}
	start, end := segmentWindow(in, loc)
	label := FormatDate(end.Add(-time.Nanosecond), loc)
	if !start.IsZero() {
		label = FormatDate(start, loc) + "_" + FormatDate(end.Add(-time.Nanosecond), loc)
	}
	return computeWindow(in, start, end, label)
}

func segmentWindow(in Input, loc *time.Location) (start, end time.Time) {
	end = time.Now().In(loc).Add(time.Second)
	var minT time.Time
	for _, f := range in.Fills {
		t := f.Time.In(loc)
		if minT.IsZero() || t.Before(minT) {
			minT = t
		}
		if t.After(end) {
			end = t.Add(time.Second)
		}
	}
	for _, e := range in.Equity {
		t := e.RecordedAt
		if t.IsZero() {
			t = e.UpdatedAt
		}
		if t.IsZero() {
			continue
		}
		t = t.In(loc)
		if minT.IsZero() || t.Before(minT) {
			minT = t
		}
		if t.After(end) {
			end = t.Add(time.Second)
		}
	}
	if minT.IsZero() {
		return DayWindow(in.Date, loc)
	}
	return minT, end
}

func computeWindow(in Input, start, end time.Time, dateLabel string) DailyMetrics {
	loc := in.Loc
	if loc == nil {
		loc = time.Local
	}
	tzName := in.DayCut
	if tzName == "" {
		tzName = DayCutLocal
	}
	if tzName == DayCutLocal {
		tzName = fmt.Sprintf("local(%s)", loc.String())
	}

	m := DailyMetrics{
		Date:          dateLabel,
		Timezone:      tzName,
		DayStart:      start,
		DayEnd:        end,
		WinRate:       "n/a",
		WinRateNote:   "胜率 = 盈利的已平/减仓笔数 / 已平/减仓笔数（realized_pnl > 0）。非方向命中率，非模型准确率。",
		AccuracyClaim: "一期不宣称准确率≥90%；本报告胜率仅为已平仓盈亏占比，样本不足时无统计意义。",
		OpenPositions: []paper.PositionView{},
		BySymbol:      []SymbolPnL{},
		ByStrategy:    []StrategyPnL{},
	}

	type agg struct {
		realized decimal.Decimal
		fees     decimal.Decimal
		fills    int
		closed   int
		wins     int
		losses   int
	}
	bySym := map[string]*agg{}
	byStrat := map[string]*agg{}

	realizedTotal := decimal.Zero
	feesTotal := decimal.Zero
	slipTotal := decimal.Zero

	for _, f := range in.Fills {
		if f.Time.Before(start) || !f.Time.Before(end) {
			continue
		}
		m.FillCount++
		fee := parseDec(f.Fee)
		slip := parseDec(f.Slippage)
		feesTotal = feesTotal.Add(fee)
		slipTotal = slipTotal.Add(slip)

		sym := string(f.Symbol)
		a := bySym[sym]
		if a == nil {
			a = &agg{}
			bySym[sym] = a
		}
		a.fills++
		a.fees = a.fees.Add(fee)

		sid := f.StrategyID
		if sid == "" {
			sid = "(untagged)"
		}
		sa := byStrat[sid]
		if sa == nil {
			sa = &agg{}
			byStrat[sid] = sa
		}
		sa.fills++
		sa.fees = sa.fees.Add(fee)

		switch f.Action {
		case "open", "increase":
			m.OpenFillCount++
		case "reduce", "close":
			m.ClosedTradeCount++
			a.closed++
			sa.closed++
			r := parseDec(f.Realized)
			realizedTotal = realizedTotal.Add(r)
			a.realized = a.realized.Add(r)
			sa.realized = sa.realized.Add(r)
			switch {
			case r.GreaterThan(decimal.Zero):
				m.WinCount++
				a.wins++
				sa.wins++
			case r.LessThan(decimal.Zero):
				m.LossCount++
				a.losses++
				sa.losses++
			default:
				m.BreakevenCount++
			}
		}
	}

	if m.ClosedTradeCount > 0 {
		wr := decimal.NewFromInt(int64(m.WinCount)).
			Div(decimal.NewFromInt(int64(m.ClosedTradeCount)))
		m.WinRate = wr.StringFixed(4)
	}

	m.RealizedPnL = realizedTotal.StringFixed(8)
	m.TotalFees = feesTotal.StringFixed(8)
	m.TotalSlippage = slipTotal.StringFixed(8)

	syms := make([]string, 0, len(bySym))
	for s := range bySym {
		syms = append(syms, s)
	}
	sort.Strings(syms)
	for _, s := range syms {
		a := bySym[s]
		m.BySymbol = append(m.BySymbol, SymbolPnL{
			Symbol:       s,
			RealizedPnL:  a.realized.StringFixed(8),
			Fees:         a.fees.StringFixed(8),
			FillCount:    a.fills,
			ClosedTrades: a.closed,
			Wins:         a.wins,
		})
	}

	sids := make([]string, 0, len(byStrat))
	for s := range byStrat {
		sids = append(sids, s)
	}
	sort.Strings(sids)
	for _, s := range sids {
		a := byStrat[s]
		wr := "n/a"
		if a.closed > 0 {
			wr = decimal.NewFromInt(int64(a.wins)).
				Div(decimal.NewFromInt(int64(a.closed))).StringFixed(4)
		}
		m.ByStrategy = append(m.ByStrategy, StrategyPnL{
			StrategyID:   s,
			RealizedPnL:  a.realized.StringFixed(8),
			Fees:         a.fees.StringFixed(8),
			FillCount:    a.fills,
			ClosedTrades: a.closed,
			Wins:         a.wins,
			Losses:       a.losses,
			WinRate:      wr,
		})
	}

	applyPoolEquity(&m, in, start, end)
	return m
}

const untaggedBook = "(untagged)"

func bookKey(sid string) string {
	if sid == "" {
		return untaggedBook
	}
	return sid
}

type bookSnap struct {
	equity    decimal.Decimal
	balance   decimal.Decimal
	unreal    decimal.Decimal
	positions []paper.PositionView
	seen      bool
}

func applyPoolEquity(m *DailyMetrics, in Input, start, end time.Time) {
	type timedEq struct {
		t   time.Time
		sid string
		rec paper.EquityRecord
	}
	var dayEq []timedEq
	for _, e := range in.Equity {
		t := e.RecordedAt
		if t.IsZero() {
			t = e.UpdatedAt
		}
		if t.IsZero() || t.Before(start) || !t.Before(end) {
			continue
		}
		dayEq = append(dayEq, timedEq{t: t, sid: bookKey(e.StrategyID), rec: e})
	}
	m.EquityPoints = len(dayEq)

	if len(dayEq) > 0 {
		sort.SliceStable(dayEq, func(i, j int) bool {
			return dayEq[i].t.Before(dayEq[j].t)
		})

		last := map[string]*bookSnap{}
		firstPool := decimal.Zero
		firstSet := false
		peak := decimal.Zero
		maxDD := decimal.Zero

		sumPool := func() (eq, bal, unreal decimal.Decimal) {
			for _, b := range last {
				if !b.seen {
					continue
				}
				eq = eq.Add(b.equity)
				bal = bal.Add(b.balance)
				unreal = unreal.Add(b.unreal)
			}
			return
		}

		for _, ev := range dayEq {
			b := last[ev.sid]
			if b == nil {
				b = &bookSnap{}
				last[ev.sid] = b
			}
			b.equity = parseDec(ev.rec.Equity)
			b.balance = parseDec(ev.rec.Balance)
			b.unreal = parseDec(ev.rec.UnrealizedPnL)
			b.positions = ev.rec.Positions
			b.seen = true

			eq, _, _ := sumPool()
			if !firstSet {
				firstPool = eq
				firstSet = true
				peak = eq
			}
			if eq.GreaterThan(peak) {
				peak = eq
			}
			if peak.GreaterThan(decimal.Zero) {
				dd := peak.Sub(eq).Div(peak).Mul(decimal.NewFromInt(100))
				if dd.GreaterThan(maxDD) {
					maxDD = dd
				}
			}
		}

		endEq, endBal, endUnreal := sumPool()
		m.StartEquity = firstPool.StringFixed(8)
		m.EndEquity = endEq.StringFixed(8)
		m.EndBalance = endBal.StringFixed(8)
		m.EndUnrealized = endUnreal.StringFixed(8)
		m.PeakEquityDay = peak.StringFixed(8)
		m.MaxDrawdownPct = maxDD.StringFixed(4)
		m.OpenPositions = collectOpenPositions(last)
		m.ByStrategyEnd = strategyEndsFromLast(last)
		return
	}

	// No in-window equity JSONL: fall back to all strategy latest_equity.json (pool sum).
	if len(in.LatestBooks) > 0 {
		last := map[string]*bookSnap{}
		for _, bk := range in.LatestBooks {
			sid := bookKey(bk.StrategyID)
			last[sid] = &bookSnap{
				equity:    parseDec(bk.Equity),
				balance:   parseDec(bk.Balance),
				unreal:    parseDec(bk.UnrealizedPnL),
				positions: bk.Positions,
				seen:      true,
			}
		}
		var endEq, endBal, endUnreal decimal.Decimal
		for _, b := range last {
			endEq = endEq.Add(b.equity)
			endBal = endBal.Add(b.balance)
			endUnreal = endUnreal.Add(b.unreal)
		}
		m.EndEquity = endEq.StringFixed(8)
		m.EndBalance = endBal.StringFixed(8)
		m.EndUnrealized = endUnreal.StringFixed(8)
		m.OpenPositions = collectOpenPositions(last)
		m.ByStrategyEnd = strategyEndsFromLast(last)
		m.MaxDrawdownPct = "n/a"
		return
	}

	if in.Latest != nil {
		m.EndEquity = in.Latest.Equity
		m.EndBalance = in.Latest.Balance
		m.EndUnrealized = in.Latest.UnrealizedPnL
		m.OpenPositions = tagPositions("", in.Latest.Positions)
		if m.OpenPositions == nil {
			m.OpenPositions = []paper.PositionView{}
		}
		m.ByStrategyEnd = []StrategyBookEnd{{
			StrategyID:    untaggedBook,
			EndEquity:     in.Latest.Equity,
			EndBalance:    in.Latest.Balance,
			EndUnrealized: in.Latest.UnrealizedPnL,
			OpenCount:     len(m.OpenPositions),
		}}
		m.MaxDrawdownPct = "n/a"
		return
	}
	m.MaxDrawdownPct = "n/a"
}

func collectOpenPositions(last map[string]*bookSnap) []paper.PositionView {
	sids := make([]string, 0, len(last))
	for sid, b := range last {
		if b != nil && b.seen {
			sids = append(sids, sid)
		}
	}
	sort.Strings(sids)
	var out []paper.PositionView
	for _, sid := range sids {
		tag := sid
		if tag == untaggedBook {
			tag = ""
		}
		out = append(out, tagPositions(tag, last[sid].positions)...)
	}
	if out == nil {
		out = []paper.PositionView{}
	}
	return out
}

func tagPositions(strategyID string, pos []paper.PositionView) []paper.PositionView {
	if len(pos) == 0 {
		return nil
	}
	out := make([]paper.PositionView, 0, len(pos))
	for _, p := range pos {
		if p.StrategyID == "" && strategyID != "" {
			p.StrategyID = strategyID
		}
		out = append(out, p)
	}
	return out
}

func strategyEndsFromLast(last map[string]*bookSnap) []StrategyBookEnd {
	sids := make([]string, 0, len(last))
	for sid, b := range last {
		if b != nil && b.seen {
			sids = append(sids, sid)
		}
	}
	sort.Strings(sids)
	out := make([]StrategyBookEnd, 0, len(sids))
	for _, sid := range sids {
		b := last[sid]
		n := 0
		if b.positions != nil {
			n = len(b.positions)
		}
		out = append(out, StrategyBookEnd{
			StrategyID:    sid,
			EndEquity:     b.equity.StringFixed(8),
			EndBalance:    b.balance.StringFixed(8),
			EndUnrealized: b.unreal.StringFixed(8),
			OpenCount:     n,
		})
	}
	return out
}

func parseDec(s string) decimal.Decimal {
	if s == "" {
		return decimal.Zero
	}
	d, err := decimal.NewFromString(s)
	if err != nil {
		return decimal.Zero
	}
	return d
}
