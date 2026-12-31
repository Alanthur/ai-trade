package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ai-trade/internal/exchange"
	"ai-trade/internal/paper"
	"ai-trade/internal/summary"

	"github.com/shopspring/decimal"
)

func (s *trialSet) checkpoint(now time.Time, force bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.arms {
		t.snapshot()
	}
	if force || now.Sub(s.lastReport) >= 15*time.Minute {
		if err := s.report(now, true); err != nil {
			s.arms[0].log.Error("trial report", "err", err)
		} else {
			s.lastReport = now
		}
	}
}

func (s *trialSet) daily(day time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.report(day, false); err != nil {
		s.arms[0].log.Error("daily trial report", "err", err)
	}
}

type trialStats struct {
	count, wins, losses                                 int
	net, fees, slip, positive, negative, peak, drawdown decimal.Decimal
}

func (m *trialStats) add(net, fees, slip decimal.Decimal) {
	m.count++
	m.net = m.net.Add(net)
	m.fees = m.fees.Add(fees)
	m.slip = m.slip.Add(slip)
	if net.IsPositive() {
		m.wins++
		m.positive = m.positive.Add(net)
	}
	if net.IsNegative() {
		m.losses++
		m.negative = m.negative.Add(net)
	}
	m.peak = decimal.Max(m.peak, m.net)
	m.drawdown = decimal.Max(m.drawdown, m.peak.Sub(m.net))
}

// Trials only open and fully close. Attribute both legs to the close day,
// including overnight trades. Realized includes exit fees and both slips.
func trialMetrics(fills []paper.Fill, start, end time.Time) (today, total trialStats, bySymbol map[exchange.Symbol]*trialStats, err error) {
	bySymbol = map[exchange.Symbol]*trialStats{"BTCUSDT": {}, "ETHUSDT": {}}
	type costs struct{ fee, slip decimal.Decimal }
	open := make(map[exchange.Symbol]costs)
	for _, f := range fills {
		if !f.Time.Before(end) {
			continue
		}
		fee, e1 := decimal.NewFromString(f.Fee)
		slip, e2 := decimal.NewFromString(f.Slippage)
		if e1 != nil || e2 != nil || bySymbol[f.Symbol] == nil {
			err = fmt.Errorf("invalid trial costs or symbol on %s", f.ID)
			return
		}
		entry, held := open[f.Symbol]
		if f.Action == "open" && !held {
			open[f.Symbol] = costs{fee, slip}
			continue
		}
		pnl, e := decimal.NewFromString(f.Realized)
		if e != nil || !held || f.Action != "close" {
			err = fmt.Errorf("unpaired trial fill %s", f.ID)
			return
		}
		delete(open, f.Symbol)
		net := pnl.Sub(entry.fee)
		fee, slip = fee.Add(entry.fee), slip.Add(entry.slip)
		total.add(net, fee, slip)
		bySymbol[f.Symbol].add(net, fee, slip)
		if !f.Time.Before(start) {
			today.add(net, fee, slip)
		}
	}
	return
}

func (m trialStats) row(name string, baseline decimal.Decimal) string {
	rate, avgWin, avgLoss, payoff := "—", "—", "—", "—"
	if m.count > 0 {
		rate = fmt.Sprintf("%.1f%%", float64(m.wins)*100/float64(m.count))
	}
	if m.wins > 0 {
		avgWin = m.positive.Div(decimal.NewFromInt(int64(m.wins))).StringFixed(3)
	}
	if m.losses > 0 {
		avgLoss = m.negative.Div(decimal.NewFromInt(int64(m.losses))).StringFixed(3)
	}
	if m.wins > 0 && m.losses > 0 {
		payoff = m.positive.Mul(decimal.NewFromInt(int64(m.losses))).Div(m.negative.Abs().Mul(decimal.NewFromInt(int64(m.wins)))).StringFixed(2)
	}
	return fmt.Sprintf("| %s | %d | %s | %s | %s | %s | %s | %s | %s | %s | %s |\n",
		name, m.count, m.net.StringFixed(3), m.net.Sub(baseline).StringFixed(3), m.fees.StringFixed(3), m.slip.StringFixed(3), rate, avgWin, avgLoss, payoff, m.drawdown.StringFixed(3))
}

func (s *trialSet) report(day time.Time, latest bool) error {
	start, end := summary.DayWindow(day, s.arms[0].app.loc)
	label := start.Format("2006-01-02")
	file := label
	if latest {
		file = "latest"
		label = day.Format("2006-01-02 15:04 MST")
		end = day.Add(time.Nanosecond)
	}
	var out strings.Builder
	fmt.Fprintf(&out, "# Supertrend 模拟盘对照 · %s\n\n", label)
	out.WriteString("A 沿用原策略，B 增加入场确认，C 使用固定风险预算，D 采用分段止盈，E 合并三项并按币种设置参数。各组独立运行，仅交易 BTC 和 ETH。\n\n")
	out.WriteString("按平仓日统计，单位为 USDT。净收益含双边手续费和滑点，回撤按已平仓累计净收益计算。未平仓盈亏另计。样本少时不据此判断优劣。\n")
	type result struct {
		name  string
		stats [4]trialStats
	}
	var results []result
	for _, t := range s.arms {
		fills, err := paper.LoadFills(paper.DefaultFillsPath(t.dir))
		if err != nil {
			return err
		}
		today, total, by, err := trialMetrics(fills, start, end)
		if err != nil {
			return fmt.Errorf("%s: %w", t.name, err)
		}
		results = append(results, result{t.name, [4]trialStats{today, total, *by["BTCUSDT"], *by["ETHUSDT"]}})
	}
	for i, title := range []string{"当日", "实验累计", "BTC 累计", "ETH 累计"} {
		fmt.Fprintf(&out, "\n## %s\n\n", title)
		out.WriteString("| 组 | 平仓 | 净收益 | 较 A | 手续费 | 滑点 | 胜率 | 平均盈利 | 平均亏损 | 盈亏比 | 最大回撤 |\n|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|\n")
		for _, r := range results {
			out.WriteString(r.stats[i].row(r.name, results[0].stats[i].net))
		}
	}
	if latest {
		out.WriteString("\n## 当前账户\n\n| 组 | 权益 | 浮动盈亏 | 持仓数 |\n|---|---:|---:|---:|\n")
		for _, t := range s.arms {
			snap := t.book.engine.Account().Snapshot()
			fmt.Fprintf(&out, "| %s | %s | %s | %d |\n", t.name, snap.Equity, snap.UnrealizedPnL, len(snap.Positions))
		}
	}
	if err := os.MkdirAll(s.reviews, 0755); err != nil {
		return err
	}
	return writeTrialFile(filepath.Join(s.reviews, "experiment-"+file+".md"), []byte(out.String()))
}
