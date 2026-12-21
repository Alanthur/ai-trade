// Package loop periodically refreshes news + Polymarket signals and runs steering.
package loop

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"ai-trade/internal/signals/news"
	"ai-trade/internal/signals/polymarket"
	"ai-trade/internal/signals/store"
	"ai-trade/internal/strategy/steering"
)

// Refresher polls providers on independent intervals without blocking market WS.
type Refresher struct {
	News   news.Provider
	Poly   polymarket.Fetcher
	Policy steering.Policy
	Store  *store.Store
	Log    *slog.Logger

	NewsEvery  time.Duration
	PolyEvery  time.Duration
	SteerEvery time.Duration

	mu             sync.RWMutex
	newsAt, polyAt time.Time
	news           []news.Item
	markets        []polymarket.Market
	decision       steering.Decision
	hasDec         bool

	OnDecision func(steering.Decision)
}

// Latest returns the last steering decision (ok=false if never evaluated).
func (r *Refresher) Latest() (steering.Decision, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.decision, r.hasDec
}

// Snapshot copies current caches.
func (r *Refresher) Snapshot() (items []news.Item, markets []polymarket.Market, dec steering.Decision, ok bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	items = append([]news.Item(nil), r.news...)
	markets = append([]polymarket.Market(nil), r.markets...)
	return items, markets, r.decision, r.hasDec
}

// Run until ctx ends. Fires an immediate refresh of each enabled source.
func (r *Refresher) Run(ctx context.Context) {
	if r.Log == nil {
		r.Log = slog.Default()
	}
	if r.NewsEvery <= 0 {
		r.NewsEvery = 5 * time.Minute
	}
	if r.PolyEvery <= 0 {
		r.PolyEvery = 3 * time.Minute
	}
	if r.SteerEvery <= 0 {
		r.SteerEvery = time.Minute
	}

	if r.News != nil {
		r.refreshNews(ctx)
	}
	if r.Poly != nil {
		r.refreshPoly(ctx)
	}
	r.refreshSteer()

	newsT := time.NewTicker(r.NewsEvery)
	polyT := time.NewTicker(r.PolyEvery)
	steerT := time.NewTicker(r.SteerEvery)
	defer newsT.Stop()
	defer polyT.Stop()
	defer steerT.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-newsT.C:
			r.refreshNews(ctx)
		case <-polyT.C:
			r.refreshPoly(ctx)
		case <-steerT.C:
			r.refreshSteer()
		}
	}
}

// RefreshOnce runs one full news+poly+steer cycle (smoke).
func (r *Refresher) RefreshOnce(ctx context.Context) error {
	var first error
	if r.News != nil {
		if err := r.refreshNews(ctx); err != nil && first == nil {
			first = err
		}
	}
	if r.Poly != nil {
		if err := r.refreshPoly(ctx); err != nil && first == nil {
			first = err
		}
	}
	r.refreshSteer()
	return first
}

func (r *Refresher) refreshNews(ctx context.Context) error {
	if r.News == nil {
		return nil
	}
	items, err := r.News.Fetch(ctx)
	if err != nil {
		r.Log.Warn("news fetch failed", "provider", r.News.Name(), "err", err)
		return err
	}
	r.mu.Lock()
	r.news = items
	r.newsAt = time.Now()
	r.mu.Unlock()
	if r.Store != nil {
		_ = r.Store.AppendNews(items)
	}
	r.Log.Info("news refreshed", "provider", r.News.Name(), "n", len(items),
		"score", news.AggregateScore(items))
	return nil
}

func (r *Refresher) refreshPoly(ctx context.Context) error {
	if r.Poly == nil {
		return nil
	}
	markets, err := r.Poly.FetchCryptoMarkets(ctx)
	if err != nil {
		r.Log.Warn("polymarket fetch failed", "err", err)
		return err
	}
	r.mu.Lock()
	r.markets = markets
	r.polyAt = time.Now()
	r.mu.Unlock()
	if r.Store != nil {
		_ = r.Store.AppendMarkets(markets)
	}
	r.Log.Info("polymarket refreshed", "n", len(markets))
	return nil
}

func (r *Refresher) refreshSteer() {
	r.mu.RLock()
	items := append([]news.Item(nil), r.news...)
	markets := append([]polymarket.Market(nil), r.markets...)
	// Repeated provider failures must not keep a stale bias active.
	if r.NewsEvery > 0 && time.Since(r.newsAt) > 3*r.NewsEvery {
		items = nil
	}
	if r.PolyEvery > 0 && time.Since(r.polyAt) > 3*r.PolyEvery {
		markets = nil
	}
	r.mu.RUnlock()

	dec := r.Policy.Evaluate(items, markets)
	r.mu.Lock()
	r.decision = dec
	r.hasDec = true
	r.mu.Unlock()

	if r.Store != nil {
		_ = r.Store.AppendSteering(dec)
		raw, _ := json.Marshal(dec)
		_ = r.Store.WriteLatest(store.Snapshot{
			UpdatedAt: time.Now().UTC(),
			News:      items,
			Markets:   markets,
			Steering:  raw,
		})
	}
	if r.OnDecision != nil {
		r.OnDecision(dec)
	}
	r.Log.Info("steering",
		"bias", dec.Bias,
		"size_mult", dec.SizeMultiplier,
		"aligned", dec.Aligned,
		"news", dec.NewsTag,
		"poly", dec.PolyTag,
		"observed_poly", dec.PolyObservedTag,
		"reasons", dec.Reasons)
}
