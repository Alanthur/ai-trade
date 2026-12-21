package review

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ai-trade/internal/paper"
	"ai-trade/internal/summary"

	"github.com/shopspring/decimal"
)

// AutoResetOptions controls the pre-reset durable segment review.
type AutoResetOptions struct {
	PaperDir   string
	OutDir     string
	Stamp      string // YYYYMMDD_HHMMSS; used in filenames
	Reason     string
	PoolDDPct  string
	PoolEquity string
	PoolPeak   string
	MaxDDPct   string
	Loc        *time.Location
	DayCut     string
	Version    string
	// ConfigHash stable whitelist hash for evidence.config_hash.
	ConfigHash string
	// GEXSummary optional segment GEX fingerprint; when nil, load from GEXDir.
	GEXSummary *GEXSummary
	// GEXDir used when GEXSummary is nil.
	GEXDir string
	// StrategyScoresPath pointer written into evidence.strategy_scores.path.
	StrategyScoresPath string
	// BookEquities optional per-strategy equity lines for the markdown dump.
	BookEquities []BookEquityLine
}

// BookEquityLine is one strategy's live equity snapshot at reset trigger time.
type BookEquityLine struct {
	StrategyID string
	Equity     string
	Balance    string
	Peak       string
	Realized   string
	Drawdown   string
	Positions  int
}

// AutoResetResult paths written before archive/reset may proceed.
type AutoResetResult struct {
	Report   AutoResetReport
	JSONPath string
	MDPath   string
}

// AutoResetReport is the durable segment summary wiped by an auto-reset.
type AutoResetReport struct {
	Kind         string               `json:"kind"`
	GeneratedAt  time.Time            `json:"generated_at"`
	Stamp        string               `json:"stamp"`
	Reason       string               `json:"reason"`
	PoolDDPct    string               `json:"pool_drawdown_pct"`
	PoolEquity   string               `json:"pool_equity"`
	PoolPeak     string               `json:"pool_peak"`
	MaxDDPct     string               `json:"max_drawdown_pct"`
	SourceDir    string               `json:"source_dir"`
	Metrics      summary.DailyMetrics `json:"metrics"`
	BookEquities []BookEquityLine     `json:"book_equities,omitempty"`
	Fills        []paper.Fill         `json:"fills"`
	Version      string               `json:"version,omitempty"`
	Evidence     Evidence             `json:"evidence"`
	Note         string               `json:"note"`
}

// GenerateAutoReset loads current paper books, computes segment metrics over ALL fills
// in the books (since last reset), and writes review-auto-reset-<stamp>.{md,json}.
// Callers MUST only archive/reset after this returns successfully.
func GenerateAutoReset(opts AutoResetOptions) (AutoResetResult, error) {
	if opts.PaperDir == "" {
		opts.PaperDir = "data/paper"
	}
	if opts.OutDir == "" {
		opts.OutDir = "data/reviews"
	}
	if opts.Loc == nil {
		opts.Loc = time.Local
	}
	if opts.Stamp == "" {
		opts.Stamp = time.Now().In(opts.Loc).Format("20060102_150405")
	}
	if opts.Reason == "" {
		opts.Reason = "pool_dd"
	}

	fills, err := paper.LoadAllFills(opts.PaperDir)
	if err != nil {
		return AutoResetResult{}, fmt.Errorf("load fills for auto-reset review: %w", err)
	}
	// Drop fills that live under _archive (LoadAllFills walks all subdirs).
	fills = filterNonArchiveFills(opts.PaperDir, fills)

	equity, err := paper.LoadAllEquityRecords(opts.PaperDir)
	if err != nil {
		return AutoResetResult{}, fmt.Errorf("load equity for auto-reset review: %w", err)
	}
	equity = filterNonArchiveEquity(opts.PaperDir, equity)

	books, err := paper.LoadAllLatestEquity(opts.PaperDir)
	if err != nil {
		return AutoResetResult{}, err
	}
	var latestPtr *paper.Snapshot
	if len(books) == 1 {
		snap := books[0].Snapshot
		latestPtr = &snap
	}

	metrics := summary.ComputeSegment(summary.Input{
		Fills:       fills,
		Equity:      equity,
		Latest:      latestPtr,
		LatestBooks: books,
		Date:        time.Now().In(opts.Loc),
		Loc:         opts.Loc,
		DayCut:      opts.DayCut,
	})

	gexSum := opts.GEXSummary
	if gexSum == nil {
		gexSum = LoadGEXSummary(opts.GEXDir)
	}
	scoresPath := opts.StrategyScoresPath
	if strings.TrimSpace(scoresPath) == "" {
		scoresPath = DefaultStrategyScoresPath(opts.PaperDir)
	}

	rep := AutoResetReport{
		Kind:         "paper_auto_reset",
		GeneratedAt:  time.Now().In(opts.Loc),
		Stamp:        opts.Stamp,
		Reason:       opts.Reason,
		PoolDDPct:    opts.PoolDDPct,
		PoolEquity:   opts.PoolEquity,
		PoolPeak:     opts.PoolPeak,
		MaxDDPct:     opts.MaxDDPct,
		SourceDir:    opts.PaperDir,
		Metrics:      metrics,
		BookEquities: opts.BookEquities,
		Fills:        fills,
		Version:      opts.Version,
		Evidence:     BuildEvidence(opts.Version, opts.ConfigHash, scoresPath, gexSum),
		Note:         "Segment review written BEFORE archive+reset. If this file is missing, reset must not proceed.",
	}

	if err := os.MkdirAll(opts.OutDir, 0o755); err != nil {
		return AutoResetResult{}, fmt.Errorf("mkdir reviews: %w", err)
	}

	base := filepath.Join(opts.OutDir, "review-auto-reset-"+opts.Stamp)
	jsonPath := base + ".json"
	mdPath := base + ".md"

	if err := writeJSONAny(jsonPath, rep); err != nil {
		return AutoResetResult{}, fmt.Errorf("write auto-reset json: %w", err)
	}
	if err := writeAutoResetMarkdown(mdPath, rep); err != nil {
		// Best-effort cleanup of JSON so a partial pair does not look like success.
		_ = os.Remove(jsonPath)
		return AutoResetResult{}, fmt.Errorf("write auto-reset md: %w", err)
	}

	return AutoResetResult{Report: rep, JSONPath: jsonPath, MDPath: mdPath}, nil
}

func filterNonArchiveFills(paperRoot string, fills []paper.Fill) []paper.Fill {
	// LoadAllFills already loads root + immediate subdirs; _archive is a subdir whose
	// children are NOT walked (only fills.jsonl directly under _archive, which we skip
	// by ignoring strategy_id / path). Strategy fills keep strategy_id from book name.
	// We cannot see archived nested fills via LoadAllFills — only immediate children.
	// Still drop any fill whose StrategyID is "_archive".
	var out []paper.Fill
	for _, f := range fills {
		if f.StrategyID == paper.ArchiveName {
			continue
		}
		out = append(out, f)
	}
	_ = paperRoot
	return out
}

func filterNonArchiveEquity(paperRoot string, eq []paper.EquityRecord) []paper.EquityRecord {
	_ = paperRoot
	return eq
}

func writeAutoResetMarkdown(path string, rep AutoResetReport) error {
	m := rep.Metrics
	var b strings.Builder
	fmt.Fprintf(&b, "# 纸交易自动重置复盘 %s\n\n", rep.Stamp)
	fmt.Fprintf(&b, "- 生成时间: %s\n", rep.GeneratedAt.Format(time.RFC3339))
	fmt.Fprintf(&b, "- 原因 reason: `%s`\n", rep.Reason)
	fmt.Fprintf(&b, "- 池回撤 pool DD: %s%% (max %s%%)\n", emptyDash(rep.PoolDDPct), emptyDash(rep.MaxDDPct))
	fmt.Fprintf(&b, "- 池权益 / 峰值: %s / %s\n", emptyDash(rep.PoolEquity), emptyDash(rep.PoolPeak))
	fmt.Fprintf(&b, "- 数据源: `%s`\n", rep.SourceDir)
	if rep.Version != "" {
		fmt.Fprintf(&b, "- 版本: %s\n", rep.Version)
	}
	b.WriteString("\n")
	b.WriteString("> 本报告在 **归档与重置之前** 落盘；若写入失败则不得 reset。\n\n")

	b.WriteString(summary.MetricDefinitions)
	b.WriteString("\n")

	b.WriteString("## 本段汇总（自上次重置以来）\n\n")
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
	fmt.Fprintf(&b, "| 段内最大回撤 %% | %s |\n", m.MaxDrawdownPct)
	fmt.Fprintf(&b, "| 段初权益 | %s |\n", emptyDash(m.StartEquity))
	fmt.Fprintf(&b, "| 段末权益 | %s |\n", emptyDash(m.EndEquity))
	fmt.Fprintf(&b, "| 权益快照数 | %d |\n", m.EquityPoints)
	b.WriteString("\n")

	if len(rep.BookEquities) > 0 {
		b.WriteString("## 触发时各策略权益\n\n")
		b.WriteString("| 策略 | 权益 | 余额 | 峰值 | 已实现 PnL | 回撤 %% | 持仓数 |\n")
		b.WriteString("|------|------|------|------|------------|--------|--------|\n")
		for _, row := range rep.BookEquities {
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s | %d |\n",
				row.StrategyID, row.Equity, row.Balance, row.Peak, row.Realized, row.Drawdown, row.Positions)
		}
		b.WriteString("\n")
	}

	if len(m.ByStrategy) > 0 {
		b.WriteString("## 按策略（本段成交）\n\n")
		b.WriteString("| 策略 | 成交 | 平/减 | 胜/负 | 胜率 | 平仓净盈亏 | 手续费 |\n")
		b.WriteString("|------|------|-------|-------|------|------------|--------|\n")
		for _, s := range m.ByStrategy {
			fmt.Fprintf(&b, "| %s | %d | %d | %d/%d | %s | %s | %s |\n",
				s.StrategyID, s.FillCount, s.ClosedTrades, s.Wins, s.Losses, s.WinRate, s.NetClosedPnL, s.Fees)
		}
		b.WriteString("\n")
	}

	b.WriteString("## 重置说明\n\n")
	fmt.Fprintf(&b, "- reason=`%s`\n", rep.Reason)
	b.WriteString("- 下一步：归档 `data/paper/<strategy>/` → `data/paper/_archive/<stamp>/`，各账本重置为 `initial_equity_usdt`。\n")
	b.WriteString("- daemon 不退出；热重置后继续纸交易。\n\n")

	b.WriteString(FormatEvidenceMarkdown(rep.Evidence))

	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// FormatDec is a tiny helper for daemon logging/report fields.
func FormatDec(d decimal.Decimal, places int32) string {
	return d.StringFixed(places)
}
