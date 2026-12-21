package daemon

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"ai-trade/internal/config"
	"ai-trade/internal/paper"
	"ai-trade/internal/review"
	"ai-trade/internal/risk"

	"github.com/shopspring/decimal"
)

// autoResetState tracks consecutive soft-trip rejects and cooldown for paper auto-reset.
type autoResetState struct {
	mu             sync.Mutex
	consecutive    int
	lastReset      time.Time
	resetting      bool
	startupChecked bool
}

func (a *App) noteOpenBlock(err error) {
	if a == nil || err == nil || !a.cfg.Paper.AutoResetEnabled() {
		return
	}
	reason := ""
	switch {
	case risk.IsPoolDrawdown(err):
		reason = "pool_dd"
	case isInsufficientMargin(err):
		reason = "insufficient_margin"
	default:
		return
	}

	a.autoReset.mu.Lock()
	a.autoReset.consecutive++
	n := a.autoReset.consecutive
	threshold := a.cfg.Paper.AutoResetRejectThreshold()
	breached := a.pool != nil && a.pool.Breached()
	// Trigger after N consecutive pool-DD / margin rejects, or whenever pool DD stays ≥ max
	// and we already have at least one reject counted in this streak.
	should := n >= threshold || (breached && n >= 1 && (reason == "pool_dd" || reason == "insufficient_margin"))
	cooldownOK := a.autoReset.lastReset.IsZero() || time.Since(a.autoReset.lastReset) >= a.cfg.Paper.AutoResetCooldown()
	busy := a.autoReset.resetting
	a.autoReset.mu.Unlock()

	if !should || !cooldownOK || busy {
		return
	}
	go a.tryAutoReset(reason)
}

func (a *App) clearOpenBlockStreak() {
	a.autoReset.mu.Lock()
	a.autoReset.consecutive = 0
	a.autoReset.mu.Unlock()
}

// maybeAutoResetOnStartup fires once if restored ledgers already breach pool DD.
func (a *App) maybeAutoResetOnStartup() {
	if a == nil || !a.cfg.Paper.AutoResetEnabled() || a.pool == nil {
		return
	}
	a.autoReset.mu.Lock()
	if a.autoReset.startupChecked {
		a.autoReset.mu.Unlock()
		return
	}
	a.autoReset.startupChecked = true
	a.autoReset.mu.Unlock()

	if !a.pool.Breached() {
		return
	}
	a.log.Warn("paper auto-reset: startup detect pool DD >= max — scheduling reset",
		"pool_dd_pct", a.pool.PoolDrawdownPct().StringFixed(2),
		"max_dd_pct", fmt.Sprintf("%g", a.cfg.Risk.MaxDrawdownPct),
		"pool_equity", a.pool.PoolEquity().StringFixed(2),
		"pool_peak", a.pool.PoolPeak().StringFixed(2),
	)
	// Seed consecutive so the first reject path also works; fire immediately.
	a.autoReset.mu.Lock()
	a.autoReset.consecutive = a.cfg.Paper.AutoResetRejectThreshold()
	a.autoReset.mu.Unlock()
	go a.tryAutoReset("pool_dd_startup")
}

func (a *App) tryAutoReset(reason string) {
	if a == nil || !a.cfg.Paper.AutoResetEnabled() {
		return
	}

	a.autoReset.mu.Lock()
	if a.autoReset.resetting {
		a.autoReset.mu.Unlock()
		return
	}
	if !a.autoReset.lastReset.IsZero() && time.Since(a.autoReset.lastReset) < a.cfg.Paper.AutoResetCooldown() {
		a.autoReset.mu.Unlock()
		return
	}
	a.autoReset.resetting = true
	a.autoReset.mu.Unlock()

	defer func() {
		a.autoReset.mu.Lock()
		a.autoReset.resetting = false
		a.autoReset.mu.Unlock()
	}()

	// Serialize against open/close while we archive books.
	a.archiveMu.Lock()
	defer a.archiveMu.Unlock()
	a.tradeMu.Lock()
	defer a.tradeMu.Unlock()

	for _, b := range a.books {
		if len(b.engine.Account().Snapshot().Positions) != 0 {
			a.log.Warn("paper reset deferred until flat", "strategy", b.id)
			return
		}
	}
	stamp := time.Now().In(a.loc).Format("20060102_150405")
	paperRoot := resolvePath(a.cfg.Daemon.PaperDir)
	reviewsDir := resolvePath(a.cfg.Daemon.ReviewsDir)
	initial := decimal.NewFromFloat(a.cfg.Paper.InitialEquityUSDT)
	if initial.LessThanOrEqual(decimal.Zero) {
		initial = decimal.NewFromInt(500)
	}

	dd := decimal.Zero
	eq := decimal.Zero
	peak := decimal.Zero
	if a.pool != nil {
		dd = a.pool.PoolDrawdownPct()
		eq = a.pool.PoolEquity()
		peak = a.pool.PoolPeak()
	}

	bookLines := make([]review.BookEquityLine, 0, len(a.books))
	for _, b := range a.books {
		snap := b.engine.Account().Snapshot()
		bookLines = append(bookLines, review.BookEquityLine{
			StrategyID: b.id,
			Equity:     snap.Equity,
			Balance:    snap.Balance,
			Peak:       snap.PeakEquity,
			Realized:   snap.RealizedPnL,
			Drawdown:   snap.DrawdownPct,
			Positions:  len(snap.Positions),
		})
		a.log.Info("paper auto-reset pre-review book",
			"strategy", b.id,
			"equity", snap.Equity,
			"realized_pnl", snap.RealizedPnL,
			"drawdown_pct", snap.DrawdownPct,
			"fills_note", "see review-auto-reset segment",
		)
	}

	a.log.Warn("paper auto-reset: writing segment review before archive",
		"reason", reason,
		"stamp", stamp,
		"pool_dd_pct", dd.StringFixed(2),
		"pool_equity", eq.StringFixed(2),
		"pool_peak", peak.StringFixed(2),
		"max_dd_pct", fmt.Sprintf("%g", a.cfg.Risk.MaxDrawdownPct),
	)

	rev, err := review.GenerateAutoReset(review.AutoResetOptions{
		PaperDir:           paperRoot,
		OutDir:             reviewsDir,
		Stamp:              stamp,
		Reason:             reason,
		PoolDDPct:          dd.StringFixed(2),
		PoolEquity:         eq.StringFixed(8),
		PoolPeak:           peak.StringFixed(8),
		MaxDDPct:           fmt.Sprintf("%g", a.cfg.Risk.MaxDrawdownPct),
		Loc:                a.loc,
		DayCut:             a.cfg.Timezone.DayCut,
		Version:            config.Version,
		ConfigHash:         config.ConfigEvidenceHash(a.cfg),
		GEXSummary:         a.reviewGEXSummary(),
		GEXDir:             resolvePath(a.cfg.GEX.PersistDir),
		StrategyScoresPath: review.DefaultStrategyScoresPath(paperRoot),
		BookEquities:       bookLines,
	})
	if err != nil {
		a.log.Error("paper auto-reset ABORTED: review write failed — keeping books, still blocking",
			"reason", reason, "err", err)
		return
	}
	// Confirm both artifacts exist before archive.
	if _, err := os.Stat(rev.MDPath); err != nil {
		a.log.Error("paper auto-reset ABORTED: review md missing after write", "path", rev.MDPath, "err", err)
		return
	}
	if _, err := os.Stat(rev.JSONPath); err != nil {
		a.log.Error("paper auto-reset ABORTED: review json missing after write", "path", rev.JSONPath, "err", err)
		return
	}
	a.printStrategyScores("auto_reset_review")

	ids := make([]string, 0, len(a.books))
	for _, b := range a.books {
		ids = append(ids, b.id)
	}
	arch, err := paper.ArchiveStrategyBooks(paperRoot, stamp, ids)
	if err != nil {
		a.log.Error("paper auto-reset ABORTED: archive failed after review — books may be partial; NOT resetting ledgers",
			"reason", reason, "review_md", rev.MDPath, "err", err)
		return
	}

	for _, b := range a.books {
		store, err := paper.NewJSONStore(paper.StrategyBookDir(paperRoot, b.id))
		if err != nil {
			a.log.Error("paper auto-reset: recreate store failed", "strategy", b.id, "err", err)
			continue
		}
		b.store = store
		b.engine.ResetToInitial(initial)
		_ = b.store.WriteLatestEquity(b.engine.Account().Snapshot())
		_ = b.store.AppendEquity(b.engine.Account().Snapshot())
	}
	// Preserve today’s trading losses through a paper balance reset.
	for _, b := range a.books {
		clear(b.entryFees)
	}
	a.clearAllOpenScores()
	if a.pool != nil {
		a.pool.ResetPeak()
	}

	a.autoReset.mu.Lock()
	a.autoReset.consecutive = 0
	a.autoReset.lastReset = time.Now()
	a.autoReset.mu.Unlock()

	a.log.Warn(fmt.Sprintf(
		"paper auto-reset: reason=%s archive=%s equity=%.0f review=%s",
		reason, arch.ArchiveDir, a.cfg.Paper.InitialEquityUSDT, rev.MDPath,
	))
	a.log.Warn("纸交易自动重置完成",
		"reason", reason,
		"archive", arch.ArchiveDir,
		"equity", a.cfg.Paper.InitialEquityUSDT,
		"review_md", rev.MDPath,
		"review_json", rev.JSONPath,
		"pool_equity_after", a.pool.PoolEquity().StringFixed(2),
	)
}

func isInsufficientMargin(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "insufficient margin")
}
