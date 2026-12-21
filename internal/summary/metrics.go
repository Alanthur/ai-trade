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
| **胜率 (win_rate)** | **盈利的已平/减仓笔数 / 已平/减仓笔数**。盈利按分摊开仓费后的净额大于零计算。未平仓开仓不计入。 |
| 方向命中率 | 一期报告不计算；属长期观察项，**不是**验收门槛，更不是已达成 90%。 |
| 平仓净盈亏 | 平仓记录的 realized_pnl 减去配对开仓费，跨日按平仓日归属。滑点已计入成交价。 |
| 交易余额变化 | 当天平仓记录合计减去当天开仓费，不含重置补款。 |
| 手续费合计 | 当日全部成交 fee 之和 |
| 滑点成本合计 | 当日全部成交 slippage 字段之和 |
| 最大回撤 (日内) | **池**权益曲线（各策略末知权益之和随时间推进，含无当日快照的结转本）相对当日池峰值的最大回撤百分比 |
| 池日初 / 池期末权益 | 遍历**全部**活跃策略账本求和（不是只加有当日快照的本）。某本无当日 equity 时，结转日末前最新快照（equity.jsonl ≤ 日切，或 latest_equity.json / initial_equity） |
| 开仓快照 | 遍历**全部**策略账本期末/结转持仓（含跨日仓与空闲本），不是只看当日有快照的本 |
| 按策略 (by_strategy) | 按 fill.strategy_id 拆分的成交/胜率/已实现 PnL/手续费，便于同日对比 |
| 策略期末附录 | 各策略单独期末权益/余额/未实现；carried_equity=true 表示该日本无新快照、使用结转权益（附录；主表用池合计） |

平仓记录字段 realized_pnl 仅扣平仓费，比较策略请用 net_closed_pnl。**不要把胜率当作「准确率 ≥ 90%」**。
一期「高频纸交易」= 短持仓 WS mark/aggTrade/1m 模拟，**不是**交易所托管级超低延迟 HFT。
`

// SymbolPnL is realized PnL and fees broken down by symbol.
type SymbolPnL struct {
	NetClosedPnL string `json:"net_closed_pnl"`
	Symbol       string `json:"symbol"`
	RealizedPnL  string `json:"realized_pnl"`
	Fees         string `json:"fees"`
	FillCount    int    `json:"fill_count"`
	ClosedTrades int    `json:"closed_trades"`
	Wins         int    `json:"wins"`
}

// StrategyPnL is realized PnL / fees / win rate broken down by strategy_id.
type StrategyPnL struct {
	NetClosedPnL string `json:"net_closed_pnl"`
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
	// CarriedEquity is true when the book had no in-window equity snapshot and the
	// pool used the latest equity at or before day end (or latest_equity / initial).
	CarriedEquity bool `json:"carried_equity,omitempty"`
}

// DailyMetrics is the Phase-1 end-of-day aggregate.
type DailyMetrics struct {
	NetClosedPnL        string    `json:"net_closed_pnl"`
	TradingBalanceDelta string    `json:"trading_balance_delta"`
	Date                string    `json:"date"` // YYYY-MM-DD in day-cut TZ
	Timezone            string    `json:"timezone"`
	DayStart            time.Time `json:"day_start"`
	DayEnd              time.Time `json:"day_end"`
	FillCount           int       `json:"fill_count"`
	OpenFillCount       int       `json:"open_fill_count"`    // open + increase
	ClosedTradeCount    int       `json:"closed_trade_count"` // reduce + close
	WinCount            int       `json:"win_count"`
	LossCount           int       `json:"loss_count"`
	BreakevenCount      int       `json:"breakeven_count"`
	WinRate             string    `json:"win_rate"` // e.g. "0.5000" or "n/a"
	WinRateNote         string    `json:"win_rate_note"`
	RealizedPnL         string    `json:"realized_pnl"`
	TotalFees           string    `json:"total_fees"`
	TotalSlippage       string    `json:"total_slippage"`
	MaxDrawdownPct      string    `json:"max_drawdown_pct_intraday"`
	// StartEquity / EndEquity / EndBalance / EndUnrealized are **pool totals**
	// (sum across strategy books), not a single-book snapshot.
	StartEquity   string        `json:"start_equity,omitempty"`
	EndEquity     string        `json:"end_equity,omitempty"`
	EndBalance    string        `json:"end_balance,omitempty"`
	EndUnrealized string        `json:"end_unrealized_pnl,omitempty"`
	PeakEquityDay string        `json:"peak_equity_day,omitempty"`
	BySymbol      []SymbolPnL   `json:"by_symbol"`
	ByStrategy    []StrategyPnL `json:"by_strategy,omitempty"`
	// ByStrategyEnd lists each book's end equity (appendix; includes carried idle books).
	ByStrategyEnd []StrategyBookEnd    `json:"by_strategy_end,omitempty"`
	OpenPositions []paper.PositionView `json:"open_positions"`
	EquityPoints  int                  `json:"equity_snapshot_count"`
	// CarriedBookCount is how many active books contributed via carried (non-day) equity.
	CarriedBookCount int    `json:"carried_book_count,omitempty"`
	AccuracyClaim    string `json:"accuracy_claim"` // always an honest disclaimer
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
		WinRateNote:   "胜率 = 盈利的已平/减仓笔数 / 已平/减仓笔数（扣双边手续费后大于零）。非方向命中率，非模型准确率。",
		AccuracyClaim: "一期不宣称准确率≥90%；本报告胜率仅为已平仓盈亏占比，样本不足时无统计意义。",
		OpenPositions: []paper.PositionView{},
		BySymbol:      []SymbolPnL{},
		ByStrategy:    []StrategyPnL{},
	}

	type agg struct {
		net      decimal.Decimal
		realized decimal.Decimal
		fees     decimal.Decimal
		fills    int
		closed   int
		wins     int
		losses   int
	}
	bySym := map[string]*agg{}
	byStrat := map[string]*agg{}

	netTotal, entryFees := decimal.Zero, decimal.Zero
	realizedTotal := decimal.Zero
	feesTotal := decimal.Zero
	slipTotal := decimal.Zero

	// Allocate entry fees at the average remaining cost, including overnight opens.
	fills := append([]paper.Fill(nil), in.Fills...)
	sort.SliceStable(fills, func(i, j int) bool { return fills[i].Time.Before(fills[j].Time) })
	type lot struct{ qty, fee decimal.Decimal }
	held := make(map[[2]string]lot)
	for _, f := range fills {
		if !f.Time.Before(end) {
			break
		}
		key := [2]string{f.StrategyID, string(f.Symbol)}
		p := held[key]
		qty := parseDec(f.Qty)
		matched := decimal.Zero
		switch f.Action {
		case "open", "increase":
			if f.Action == "open" {
				p = lot{}
			}
			held[key] = lot{p.qty.Add(qty), p.fee.Add(parseDec(f.Fee))}
		case "close", "reduce":
			if f.Action == "close" || !p.qty.IsPositive() || qty.GreaterThanOrEqual(p.qty) {
				matched = p.fee
				delete(held, key)
			} else if qty.IsPositive() {
				matched = p.fee.Mul(qty).Div(p.qty)
				held[key] = lot{p.qty.Sub(qty), p.fee.Sub(matched)}
			}
		}
		if f.Time.Before(start) {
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
			entryFees = entryFees.Add(fee)
		case "reduce", "close":
			m.ClosedTradeCount++
			a.closed++
			sa.closed++
			r := parseDec(f.Realized)
			realizedTotal = realizedTotal.Add(r)
			a.realized = a.realized.Add(r)
			sa.realized = sa.realized.Add(r)
			r = r.Sub(matched)
			netTotal = netTotal.Add(r)
			a.net = a.net.Add(r)
			sa.net = sa.net.Add(r)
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

	m.NetClosedPnL = netTotal.StringFixed(8)
	m.TradingBalanceDelta = realizedTotal.Sub(entryFees).StringFixed(8)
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
			NetClosedPnL: a.net.StringFixed(8),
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
			NetClosedPnL: a.net.StringFixed(8),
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

func cloneBookSnap(b *bookSnap) *bookSnap {
	if b == nil {
		return nil
	}
	out := *b
	if b.positions != nil {
		out.positions = append([]paper.PositionView(nil), b.positions...)
	}
	return &out
}

func bookSnapFromSnapshot(s paper.Snapshot) *bookSnap {
	return &bookSnap{
		equity:    parseDec(s.Equity),
		balance:   parseDec(s.Balance),
		unreal:    parseDec(s.UnrealizedPnL),
		positions: s.Positions,
		seen:      true,
	}
}

func bookSnapInitial(s paper.Snapshot) *bookSnap {
	ie := parseDec(s.InitialEquity)
	if ie.IsZero() {
		return nil
	}
	return &bookSnap{equity: ie, balance: ie, seen: true}
}

func equityRecordTime(e paper.EquityRecord) time.Time {
	t := e.RecordedAt
	if t.IsZero() {
		t = e.UpdatedAt
	}
	return t
}

func applyPoolEquity(m *DailyMetrics, in Input, start, end time.Time) {
	type timedEq struct {
		t   time.Time
		sid string
		rec paper.EquityRecord
	}

	// seedStart / seedEnd: latest known equity per book strictly before start / end.
	// Idle books often have no in-window JSONL rows; pool totals must still include them.
	seedStart := map[string]*bookSnap{}
	seedStartT := map[string]time.Time{}
	seedEnd := map[string]*bookSnap{}
	seedEndT := map[string]time.Time{}
	var dayEq []timedEq

	for _, e := range in.Equity {
		t := equityRecordTime(e)
		if t.IsZero() {
			continue
		}
		sid := bookKey(e.StrategyID)
		if !t.Before(start) && t.Before(end) {
			dayEq = append(dayEq, timedEq{t: t, sid: sid, rec: e})
		}
		if t.Before(start) {
			if pt, ok := seedStartT[sid]; !ok || t.After(pt) {
				seedStart[sid] = bookSnapFromSnapshot(e.Snapshot)
				seedStartT[sid] = t
			}
		}
		if t.Before(end) {
			if pt, ok := seedEndT[sid]; !ok || t.After(pt) {
				seedEnd[sid] = bookSnapFromSnapshot(e.Snapshot)
				seedEndT[sid] = t
			}
		}
	}
	m.EquityPoints = len(dayEq)

	for _, bk := range in.LatestBooks {
		sid := bookKey(bk.StrategyID)
		ut := bk.UpdatedAt
		if _, ok := seedEnd[sid]; !ok {
			switch {
			case ut.IsZero() || ut.Before(end):
				seedEnd[sid] = bookSnapFromSnapshot(bk.Snapshot)
				if !ut.IsZero() {
					seedEndT[sid] = ut
				}
			default:
				// latest_equity is after the review window (e.g. re-run next day);
				// fall back to initial_equity so idle/never-snapshotted books still count.
				if b := bookSnapInitial(bk.Snapshot); b != nil {
					seedEnd[sid] = b
				}
			}
		}
		if _, ok := seedStart[sid]; !ok {
			switch {
			case ut.IsZero() || ut.Before(start):
				seedStart[sid] = bookSnapFromSnapshot(bk.Snapshot)
			default:
				if b := bookSnapInitial(bk.Snapshot); b != nil {
					seedStart[sid] = b
				}
			}
		}
	}

	last := map[string]*bookSnap{}
	carried := map[string]bool{}
	for sid, b := range seedStart {
		last[sid] = cloneBookSnap(b)
		carried[sid] = true
	}

	sumPool := func() (eq, bal, unreal decimal.Decimal) {
		for _, b := range last {
			if b == nil || !b.seen {
				continue
			}
			eq = eq.Add(b.equity)
			bal = bal.Add(b.balance)
			unreal = unreal.Add(b.unreal)
		}
		return
	}

	startEq, _, _ := sumPool()
	firstSet := len(last) > 0
	peak := startEq
	maxDD := decimal.Zero
	dayTouched := map[string]bool{}

	if len(dayEq) > 0 {
		sort.SliceStable(dayEq, func(i, j int) bool {
			return dayEq[i].t.Before(dayEq[j].t)
		})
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
			dayTouched[ev.sid] = true
			carried[ev.sid] = false

			eq, _, _ := sumPool()
			if !firstSet {
				startEq = eq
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
	}

	// Books with no in-window snapshot: carry latest equity ≤ day end.
	for sid, b := range seedEnd {
		if dayTouched[sid] {
			continue
		}
		last[sid] = cloneBookSnap(b)
		carried[sid] = true
	}

	if len(last) == 0 && in.Latest != nil {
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

	if len(last) == 0 {
		m.MaxDrawdownPct = "n/a"
		return
	}

	endEq, endBal, endUnreal := sumPool()
	if firstSet {
		m.StartEquity = startEq.StringFixed(8)
	}
	m.EndEquity = endEq.StringFixed(8)
	m.EndBalance = endBal.StringFixed(8)
	m.EndUnrealized = endUnreal.StringFixed(8)
	if firstSet && (len(dayEq) > 0 || len(seedStart) > 0) {
		m.PeakEquityDay = peak.StringFixed(8)
		m.MaxDrawdownPct = maxDD.StringFixed(4)
	} else {
		m.MaxDrawdownPct = "n/a"
	}
	m.OpenPositions = collectOpenPositions(last)
	m.ByStrategyEnd = strategyEndsFromLast(last, carried)
	for _, c := range carried {
		if c {
			m.CarriedBookCount++
		}
	}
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

func strategyEndsFromLast(last map[string]*bookSnap, carried map[string]bool) []StrategyBookEnd {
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
			CarriedEquity: carried[sid],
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
