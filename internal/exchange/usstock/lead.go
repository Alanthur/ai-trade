package usstock

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"
)

// Bias is short-horizon US risk-on / risk-off from index/ETF proxies.
type Bias int

const (
	BiasFlat Bias = 0
	BiasLong Bias = 1
	BiasShort Bias = -1
)

func (b Bias) String() string {
	switch b {
	case BiasLong:
		return "long"
	case BiasShort:
		return "short"
	default:
		return "flat"
	}
}

// LeadSnapshot is the aggregated US equity lead for crypto paper bias.
type LeadSnapshot struct {
	At           time.Time
	SessionOpen  bool
	SessionLabel string
	Symbols      []SymbolMove
	AvgReturnBPS float64
	EMARel       int // +1 fast>slow, -1 fast<slow, 0 unknown/disabled
	Bias         Bias
	Reason       string
}

// SymbolMove is one lead ticker's short-horizon return.
type SymbolMove struct {
	Symbol    string
	Price     float64
	ReturnBPS float64
	Lookback  time.Duration
}

// LeadConfig parameterizes the free Yahoo lead poller.
type LeadConfig struct {
	Symbols      []string // e.g. SPY, QQQ
	LookbackMin  int      // minutes for return window
	ReturnBPS    float64  // abs threshold for non-flat bias
	UseEMACross  bool
	EMAFast      int
	EMASlow      int
	// Optional Finnhub key env name — unused when Yahoo works (documented only).
	APIKeyEnv string
}

// DefaultLeadConfig returns Phase-1 defaults.
func DefaultLeadConfig() LeadConfig {
	return LeadConfig{
		Symbols:     []string{"SPY", "QQQ"},
		LookbackMin: 15,
		ReturnBPS:   12,
		UseEMACross: true,
		EMAFast:     5,
		EMASlow:     12,
	}
}

// LeadPoller fetches Yahoo charts and builds a LeadSnapshot.
type LeadPoller struct {
	Cfg    LeadConfig
	Yahoo  *YahooClient
	Clock  func() time.Time
}

// NewLeadPoller constructs a Yahoo-backed poller.
func NewLeadPoller(cfg LeadConfig) *LeadPoller {
	def := DefaultLeadConfig()
	if len(cfg.Symbols) == 0 {
		cfg.Symbols = def.Symbols
	}
	if cfg.LookbackMin <= 0 {
		cfg.LookbackMin = def.LookbackMin
	}
	if cfg.ReturnBPS <= 0 {
		cfg.ReturnBPS = def.ReturnBPS
	}
	if cfg.EMAFast <= 0 {
		cfg.EMAFast = def.EMAFast
	}
	if cfg.EMASlow <= 0 {
		cfg.EMASlow = def.EMASlow
	}
	if cfg.EMAFast >= cfg.EMASlow {
		cfg.EMASlow = cfg.EMAFast + 1
	}
	return &LeadPoller{
		Cfg:   cfg,
		Yahoo: NewYahooClient(),
		Clock: time.Now,
	}
}

// Poll fetches lead symbols and evaluates risk-on/off.
func (p *LeadPoller) Poll(ctx context.Context) (LeadSnapshot, error) {
	now := time.Now()
	if p.Clock != nil {
		now = p.Clock()
	}
	open := IsRegularSession(now)
	label := "closed"
	if open {
		label = "rth"
	}
	snap := LeadSnapshot{
		At:           now,
		SessionOpen:  open,
		SessionLabel: label,
	}
	if !open {
		snap.Bias = BiasFlat
		snap.Reason = "US RTH closed — us_session_track idle"
		return snap, nil
	}
	if p.Yahoo == nil {
		return snap, fmt.Errorf("usstock: nil Yahoo client")
	}

	lookback := time.Duration(p.Cfg.LookbackMin) * time.Minute
	moves := make([]SymbolMove, 0, len(p.Cfg.Symbols))
	var sumBPS float64
	var sumN int
	var emaCloses []float64 // use first symbol's closes for optional EMA gate

	for i, sym := range p.Cfg.Symbols {
		sym = strings.TrimSpace(sym)
		if sym == "" {
			continue
		}
		series, err := p.Yahoo.FetchChart1m(ctx, sym)
		if err != nil {
			return snap, fmt.Errorf("lead %s: %w", sym, err)
		}
		retBPS, ok := returnBPSOver(series.Bars, lookback)
		if !ok {
			continue
		}
		moves = append(moves, SymbolMove{
			Symbol:    series.Symbol,
			Price:     series.Price,
			ReturnBPS: retBPS,
			Lookback:  lookback,
		})
		sumBPS += retBPS
		sumN++
		if i == 0 && len(series.Bars) > 0 {
			emaCloses = make([]float64, len(series.Bars))
			for j, b := range series.Bars {
				emaCloses[j] = b.Close
			}
		}
	}
	snap.Symbols = moves
	if sumN == 0 {
		snap.Reason = "US RTH open but no usable lead bars yet"
		return snap, nil
	}
	avg := sumBPS / float64(sumN)
	snap.AvgReturnBPS = avg

	emaRel := 0
	if p.Cfg.UseEMACross && len(emaCloses) >= p.Cfg.EMASlow {
		fast := emaLast(emaCloses, p.Cfg.EMAFast)
		slow := emaLast(emaCloses, p.Cfg.EMASlow)
		if fast > slow {
			emaRel = 1
		} else if fast < slow {
			emaRel = -1
		}
	}
	snap.EMARel = emaRel

	bias := BiasFlat
	thresh := p.Cfg.ReturnBPS
	switch {
	case avg >= thresh:
		bias = BiasLong
	case avg <= -thresh:
		bias = BiasShort
	}
	// Optional EMA confirmation: require agreement when warm.
	if bias != BiasFlat && p.Cfg.UseEMACross && emaRel != 0 {
		if int(bias) != emaRel {
			snap.Bias = BiasFlat
			snap.Reason = fmt.Sprintf("lead avg=%.1fbps vs thresh=%.0f but EMA disagrees (rel=%d) → flat",
				avg, thresh, emaRel)
			return snap, nil
		}
	}
	snap.Bias = bias
	parts := make([]string, 0, len(moves))
	for _, m := range moves {
		parts = append(parts, fmt.Sprintf("%s=%+.1fbps@%.2f", m.Symbol, m.ReturnBPS, m.Price))
	}
	snap.Reason = fmt.Sprintf("US RTH lead avg=%+.1fbps (%s) ema_rel=%d → bias=%s",
		avg, strings.Join(parts, " "), emaRel, bias)
	return snap, nil
}

func returnBPSOver(bars []ChartBar, lookback time.Duration) (float64, bool) {
	if len(bars) < 2 || lookback <= 0 {
		return 0, false
	}
	last := bars[len(bars)-1]
	target := last.Time.Add(-lookback)
	// Find closest bar at or before target; if none, use earliest.
	refIdx := 0
	for i := len(bars) - 1; i >= 0; i-- {
		if !bars[i].Time.After(target) {
			refIdx = i
			break
		}
		refIdx = i
	}
	ref := bars[refIdx]
	if ref.Close <= 0 || last.Close <= 0 {
		return 0, false
	}
	// Require some actual separation; otherwise noise.
	if last.Time.Sub(ref.Time) < lookback/2 && refIdx == 0 && len(bars) < 5 {
		return 0, false
	}
	ret := (last.Close - ref.Close) / ref.Close * 10000
	if math.IsNaN(ret) || math.IsInf(ret, 0) {
		return 0, false
	}
	return ret, true
}

func emaLast(closes []float64, period int) float64 {
	if period <= 0 || len(closes) < period {
		return 0
	}
	k := 2.0 / (float64(period) + 1)
	ema := 0.0
	for i := 0; i < period; i++ {
		ema += closes[i]
	}
	ema /= float64(period)
	for i := period; i < len(closes); i++ {
		ema = closes[i]*k + ema*(1-k)
	}
	return ema
}
