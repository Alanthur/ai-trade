package review

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ai-trade/internal/paper"
	"ai-trade/internal/summary"
)

// Report is the daily review artifact (JSON + Markdown siblings).
type Report struct {
	GeneratedAt time.Time            `json:"generated_at"`
	SourceDir   string               `json:"source_dir"`
	Metrics     summary.DailyMetrics `json:"metrics"`
	Fills       []paper.Fill         `json:"fills"`
	ReplayNotes string               `json:"replay_notes,omitempty"`
	// StrategyParameterNotes is a Phase-1 placeholder for future adaptive-strategy /
	// parameter-search notes. Writers may leave it empty; the Markdown section always appears.
	StrategyParameterNotes string `json:"strategy_parameter_notes,omitempty"`
	// RunComparisonNotes is a hook for comparing this run vs another (manual for now).
	RunComparisonNotes string `json:"run_comparison_notes,omitempty"`
	Version            string `json:"version,omitempty"`
	// SignalsNotes summarizes news/Polymarket steering snapshots that influenced the day.
	SignalsNotes string `json:"signals_notes,omitempty"`
	// Evidence is the readonly day-end fingerprint (config_hash / version / gex / scores pointer).
	Evidence Evidence `json:"evidence"`
}

// Options controls report generation.
type Options struct {
	PaperDir               string
	OutDir                 string
	Date                   time.Time
	Loc                    *time.Location
	DayCut                 string
	ReplayNotes            string
	StrategyParameterNotes string
	RunComparisonNotes     string
	Version                string
	// SignalsDir is data/signals; when set, load that day's news/poly/steering JSONL into the report.
	SignalsDir string
	// ConfigHash is the stable whitelist hash of strategy toggles / notional caps / research / gex knobs.
	ConfigHash string
	// GEXSummary optional prebuilt end-of-day GEX fingerprint; when nil, load from GEXDir.
	GEXSummary *GEXSummary
	// GEXDir is data/gex (or cfg.gex.persist_dir); used when GEXSummary is nil.
	GEXDir string
	// StrategyScoresPath pointer written into evidence.strategy_scores.path.
	StrategyScoresPath string
}

// Result paths written to disk.
type Result struct {
	Report   Report
	JSONPath string
	MDPath   string
}

// Generate loads paper JSONL for the day, computes metrics, and writes artifacts under OutDir.
func Generate(opts Options) (Result, error) {
	if opts.PaperDir == "" {
		opts.PaperDir = "data/paper"
	}
	if opts.OutDir == "" {
		opts.OutDir = "data/reviews"
	}
	if opts.Loc == nil {
		opts.Loc = time.Local
	}
	if opts.Date.IsZero() {
		opts.Date = time.Now().In(opts.Loc)
	}

	start, end := summary.DayWindow(opts.Date, opts.Loc)
	roots, err := paper.WindowRoots(opts.PaperDir, start, end)
	if err != nil {
		return Result{}, err
	}
	fills, err := paper.LoadFillsForWindow(opts.PaperDir, start, end)
	if err != nil {
		return Result{}, err
	}
	var equity []paper.EquityRecord
	for _, root := range roots {
		rows, err := paper.LoadAllEquityRecords(root)
		if err != nil {
			return Result{}, err
		}
		equity = append(equity, rows...)
	}
	books, err := paper.LoadAllLatestEquity(roots[len(roots)-1])
	if err != nil {
		return Result{}, err
	}
	var latestPtr *paper.Snapshot
	if len(books) == 1 {
		snap := books[0].Snapshot
		latestPtr = &snap
	}

	dayFills := filterFills(fills, start, end)

	metrics := summary.Compute(summary.Input{
		Fills:       fills,
		Equity:      equity,
		Latest:      latestPtr,
		LatestBooks: books,
		Date:        opts.Date,
		Loc:         opts.Loc,
		DayCut:      opts.DayCut,
	})

	sigNotes := buildSignalsNotes(opts.SignalsDir, opts.Date, opts.Loc)

	gexSum := opts.GEXSummary
	if gexSum == nil {
		gexSum = LoadGEXSummary(opts.GEXDir)
	}
	scoresPath := opts.StrategyScoresPath
	if strings.TrimSpace(scoresPath) == "" {
		scoresPath = DefaultStrategyScoresPath(opts.PaperDir)
	}

	rep := Report{
		GeneratedAt:            time.Now(),
		SourceDir:              opts.PaperDir,
		Metrics:                metrics,
		Fills:                  dayFills,
		ReplayNotes:            opts.ReplayNotes,
		StrategyParameterNotes: opts.StrategyParameterNotes,
		RunComparisonNotes:     opts.RunComparisonNotes,
		Version:                opts.Version,
		SignalsNotes:           sigNotes,
		Evidence:               BuildEvidence(opts.Version, opts.ConfigHash, scoresPath, gexSum),
	}

	if err := os.MkdirAll(opts.OutDir, 0o755); err != nil {
		return Result{}, fmt.Errorf("mkdir reviews: %w", err)
	}

	base := filepath.Join(opts.OutDir, "review-"+metrics.Date)
	jsonPath := base + ".json"
	mdPath := base + ".md"

	if err := writeJSON(jsonPath, rep); err != nil {
		return Result{}, err
	}
	if err := writeMarkdown(mdPath, rep); err != nil {
		return Result{}, err
	}

	return Result{Report: rep, JSONPath: jsonPath, MDPath: mdPath}, nil
}

func filterFills(fills []paper.Fill, start, end time.Time) []paper.Fill {
	var out []paper.Fill
	for _, f := range fills {
		if f.Time.Before(start) || !f.Time.Before(end) {
			continue
		}
		out = append(out, f)
	}
	return out
}

func writeJSON(path string, rep Report) error {
	return writeJSONAny(path, rep)
}

func writeJSONAny(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func writeMarkdown(path string, rep Report) error {
	m := rep.Metrics
	var b strings.Builder
	fmt.Fprintf(&b, "# 日终复盘报告 %s\n\n", m.Date)
	fmt.Fprintf(&b, "- 生成时间: %s\n", rep.GeneratedAt.Format(time.RFC3339))
	fmt.Fprintf(&b, "- 日切时区: %s\n", m.Timezone)
	fmt.Fprintf(&b, "- 数据源: `%s`\n", rep.SourceDir)
	if rep.Version != "" {
		fmt.Fprintf(&b, "- 版本: %s\n", rep.Version)
	}
	b.WriteString("\n")

	b.WriteString(summary.MetricDefinitions)
	b.WriteString("\n")

	b.WriteString("## 当日汇总\n\n")
	fmt.Fprintf(&b, "| 指标 | 值 |\n|------|----|\n")
	fmt.Fprintf(&b, "| 成交笔数 | %d |\n", m.FillCount)
	fmt.Fprintf(&b, "| 开/加仓笔数 | %d |\n", m.OpenFillCount)
	fmt.Fprintf(&b, "| 已平/减仓笔数 | %d |\n", m.ClosedTradeCount)
	fmt.Fprintf(&b, "| 胜 / 负 / 平 | %d / %d / %d |\n", m.WinCount, m.LossCount, m.BreakevenCount)
	fmt.Fprintf(&b, "| 胜率 | %s |\n", m.WinRate)
	fmt.Fprintf(&b, "| 平仓净盈亏 (USDT) | %s |\n", m.NetClosedPnL)
	fmt.Fprintf(&b, "| 交易余额变化 (USDT) | %s |\n", m.TradingBalanceDelta)
	fmt.Fprintf(&b, "| 平仓记录合计（未扣开仓费） | %s |\n", m.RealizedPnL)
	fmt.Fprintf(&b, "| 手续费合计 | %s |\n", m.TotalFees)
	fmt.Fprintf(&b, "| 滑点成本合计 | %s |\n", m.TotalSlippage)
	fmt.Fprintf(&b, "| 日内最大回撤 %%（池） | %s |\n", m.MaxDrawdownPct)
	fmt.Fprintf(&b, "| 日初权益（池合计） | %s |\n", emptyDash(m.StartEquity))
	fmt.Fprintf(&b, "| 期末权益（池合计） | %s |\n", emptyDash(m.EndEquity))
	fmt.Fprintf(&b, "| 期末余额（池合计） | %s |\n", emptyDash(m.EndBalance))
	fmt.Fprintf(&b, "| 期末未实现 PnL（池合计） | %s |\n", emptyDash(m.EndUnrealized))
	fmt.Fprintf(&b, "| 权益快照数（各账本合计） | %d |\n", m.EquityPoints)
	fmt.Fprintf(&b, "| 结转权益账本数 | %d |\n", m.CarriedBookCount)
	b.WriteString("\n")
	if m.CarriedBookCount > 0 {
		b.WriteString("> 池合计含**全部**活跃策略账本；无当日 equity 快照的本使用日末前最新权益结转（`carried_equity`），不是漏计为空。\n\n")
	}
	fmt.Fprintf(&b, "> %s\n\n", m.AccuracyClaim)

	if len(m.ByStrategy) > 0 {
		b.WriteString("## 按策略（同日对比）\n\n")
		b.WriteString("| 策略 | 成交 | 平/减 | 胜/负 | 胜率 | 平仓净盈亏 | 手续费 |\n")
		b.WriteString("|------|------|-------|-------|------|------------|--------|\n")
		for _, s := range m.ByStrategy {
			fmt.Fprintf(&b, "| %s | %d | %d | %d/%d | %s | %s | %s |\n",
				s.StrategyID, s.FillCount, s.ClosedTrades, s.Wins, s.Losses, s.WinRate, s.NetClosedPnL, s.Fees)
		}
		b.WriteString("\n")
	}

	if len(m.BySymbol) > 0 {
		b.WriteString("## 按品种\n\n")
		b.WriteString("| 品种 | 成交 | 平/减 | 胜 | 平仓净盈亏 | 手续费 |\n")
		b.WriteString("|------|------|-------|----|------------|--------|\n")
		for _, s := range m.BySymbol {
			fmt.Fprintf(&b, "| %s | %d | %d | %d | %s | %s |\n",
				s.Symbol, s.FillCount, s.ClosedTrades, s.Wins, s.NetClosedPnL, s.Fees)
		}
		b.WriteString("\n")
	}

	if len(m.ByStrategyEnd) > 0 {
		b.WriteString("## 策略期末附录（单本，非池合计）\n\n")
		b.WriteString("| 策略 | 期末权益 | 期末余额 | 未实现 | 持仓数 | 结转 |\n")
		b.WriteString("|------|----------|----------|--------|--------|------|\n")
		for _, s := range m.ByStrategyEnd {
			carried := ""
			if s.CarriedEquity {
				carried = "是"
			}
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %d | %s |\n",
				s.StrategyID, s.EndEquity, s.EndBalance, s.EndUnrealized, s.OpenCount, carried)
		}
		b.WriteString("\n")
	}

	b.WriteString("## 开仓快照（期末 · 全策略账本）\n\n")
	if len(m.OpenPositions) == 0 {
		b.WriteString("_无持仓_\n\n")
	} else {
		b.WriteString("| 策略 | 品种 | 方向 | 数量 | 开仓价 | 杠杆 | 保证金 | 未实现 PnL | 标记价 |\n")
		b.WriteString("|------|------|------|------|--------|------|--------|------------|--------|\n")
		for _, p := range m.OpenPositions {
			sid := p.StrategyID
			if sid == "" {
				sid = "—"
			}
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %dx | %s | %s | %s |\n",
				sid, p.Symbol, p.Side, p.Qty, p.EntryPrice, p.Leverage, p.Margin, p.UnrealizedPnL, p.MarkPrice)
		}
		b.WriteString("\n")
	}

	b.WriteString("## 当日成交\n\n")
	if len(rep.Fills) == 0 {
		b.WriteString("_无成交_\n\n")
	} else {
		b.WriteString("| 时间 | 策略 | 品种 | 方向 | 动作 | 数量 | 价格 | 手续费 | 已实现 |\n")
		b.WriteString("|------|------|------|------|------|------|------|--------|--------|\n")
		for _, f := range rep.Fills {
			sid := f.StrategyID
			if sid == "" {
				sid = "—"
			}
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s | %s | %s | %s |\n",
				f.Time.In(rep.Metrics.DayStart.Location()).Format("15:04:05"),
				sid, f.Symbol, f.Side, f.Action, f.Qty, f.Price, f.Fee, f.Realized)
		}
		b.WriteString("\n")
	}

	b.WriteString("## 回放备注\n\n")
	if strings.TrimSpace(rep.ReplayNotes) == "" {
		b.WriteString("_（无）一期可在 CLI 用 `-notes` 注入；完整 kline 回放后续迭代。_\n\n")
	} else {
		b.WriteString(rep.ReplayNotes)
		b.WriteString("\n\n")
	}

	// Hook for future adaptive strategy / parameter search.
	b.WriteString("## 策略参数备注（占位）\n\n")
	b.WriteString("后续：自适应策略与参数搜索结果写在此处；一期仅保留钩子，便于「改参数 → 再跑 → 对比」。\n\n")
	if strings.TrimSpace(rep.StrategyParameterNotes) == "" {
		b.WriteString("_待填：信号假设 / 仓位假设 / 风控阈值（每次只改一类）。_\n\n")
	} else {
		b.WriteString(rep.StrategyParameterNotes)
		b.WriteString("\n\n")
	}

	b.WriteString("## 运行对比（占位）\n\n")
	b.WriteString("后续：与基准（hold / 均线）或上一版参数的指标 diff。\n\n")
	if strings.TrimSpace(rep.RunComparisonNotes) == "" {
		b.WriteString("_待填：对比 run id / 关键指标差异。_\n\n")
	} else {
		b.WriteString(rep.RunComparisonNotes)
		b.WriteString("\n\n")
	}

	b.WriteString("## 新闻 / Polymarket 转向快照\n\n")
	b.WriteString("当日影响策略权重与 `poly_news` 纸单的信号摘要（延迟与噪声较大，仅供纸交易复盘）。\n\n")
	if strings.TrimSpace(rep.SignalsNotes) == "" {
		b.WriteString("_当日无 `data/signals` 快照（未启用 signals 或尚未轮询）。_\n\n")
	} else {
		b.WriteString(rep.SignalsNotes)
		b.WriteString("\n")
	}

	b.WriteString(FormatEvidenceMarkdown(rep.Evidence))

	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func emptyDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}
