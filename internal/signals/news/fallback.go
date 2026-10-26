package news

import (
	"context"
	"log/slog"
	"strings"
)

// Config selects which news provider to use.
type Config struct {
	// Provider: "rss" (default), "cryptopanic", or "auto" (cryptopanic if token else rss).
	Provider     string
	AuthToken    string
	AuthTokenEnv string
	RSSFeeds     []string
	Limit        int
	Log          *slog.Logger
}

// NewProvider builds a Provider from Config.
func NewProvider(cfg Config) Provider {
	name := strings.ToLower(strings.TrimSpace(cfg.Provider))
	switch name {
	case "cryptopanic":
		return &CryptoPanicProvider{
			AuthToken:    cfg.AuthToken,
			AuthTokenEnv: cfg.AuthTokenEnv,
			Limit:        cfg.Limit,
		}
	case "auto":
		return &AutoProvider{Cfg: cfg}
	default:
		return &RSSProvider{Feeds: cfg.RSSFeeds, Limit: cfg.Limit}
	}
}

// AutoProvider tries CryptoPanic when a token is available, else RSS.
type AutoProvider struct {
	Cfg Config
}

func (a *AutoProvider) Name() string { return "auto" }

func (a *AutoProvider) Fetch(ctx context.Context) ([]Item, error) {
	cp := &CryptoPanicProvider{
		AuthToken:    a.Cfg.AuthToken,
		AuthTokenEnv: a.Cfg.AuthTokenEnv,
		Limit:        a.Cfg.Limit,
	}
	if cp.token() != "" {
		items, err := cp.Fetch(ctx)
		if err == nil && len(items) > 0 {
			return items, nil
		}
		if a.Cfg.Log != nil {
			a.Cfg.Log.Warn("cryptopanic failed; falling back to rss", "err", err)
		}
	}
	return (&RSSProvider{Feeds: a.Cfg.RSSFeeds, Limit: a.Cfg.Limit}).Fetch(ctx)
}

var _ Provider = (*AutoProvider)(nil)

// StaticProvider returns fixed items (smoke / offline).
type StaticProvider struct {
	Items []Item
}

func (s StaticProvider) Name() string { return "static" }

func (s StaticProvider) Fetch(context.Context) ([]Item, error) {
	out := make([]Item, len(s.Items))
	copy(out, s.Items)
	return out, nil
}

var _ Provider = StaticProvider{}
