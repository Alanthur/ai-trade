package gate

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"ai-trade/internal/exchange"
)

// ErrNotImplemented is returned by scaffold trading methods until Gate live is finished.
var ErrNotImplemented = errors.New("gate: live trading not implemented (scaffold only)")

// ErrDisabled is returned when the adapter is constructed without credentials.
var ErrDisabled = errors.New("gate: adapter disabled (no API credentials)")

const (
	mainnetREST = "https://api.gateio.ws"
	testnetREST = "https://fx-api-testnet.gateio.ws"
)

// REST is a minimal Gate.io futures REST client skeleton.
// Signing + order endpoints are stubs — safe no-op until implemented.
type REST struct {
	apiKey     string
	apiSecret  string
	settle     string // usdt | btc
	baseURL    string
	httpClient *http.Client
	log        *slog.Logger
	enabled    bool
}

// RESTConfig wires optional Gate credentials (prefer env via broker.Resolve).
type RESTConfig struct {
	APIKey     string
	APISecret  string
	Settle     string // default "usdt"
	UseTestnet bool
	Logger     *slog.Logger
	HTTPClient *http.Client
}

// NewREST constructs a Gate futures REST skeleton.
// Empty key/secret → disabled adapter (Positions/Place return ErrDisabled).
func NewREST(cfg RESTConfig) (*REST, error) {
	log := cfg.Logger
	if log == nil {
		log = slog.Default()
	}
	settle := strings.ToLower(strings.TrimSpace(cfg.Settle))
	if settle == "" {
		settle = "usdt"
	}
	base := mainnetREST
	if cfg.UseTestnet {
		base = testnetREST
	}
	cli := cfg.HTTPClient
	if cli == nil {
		cli = &http.Client{Timeout: 15 * time.Second}
	}
	key := strings.TrimSpace(cfg.APIKey)
	sec := strings.TrimSpace(cfg.APISecret)
	enabled := key != "" && sec != ""
	if !enabled {
		log.Info("gate REST scaffold: disabled (empty credentials)")
	} else {
		log.Info("gate REST scaffold: credentials present — trading methods still stubbed",
			"settle", settle,
			"testnet", cfg.UseTestnet,
		)
	}
	return &REST{
		apiKey:     key,
		apiSecret:  sec,
		settle:     settle,
		baseURL:    base,
		httpClient: cli,
		log:        log,
		enabled:    enabled,
	}, nil
}

// Name implements exchange.TradingVenue.
func (r *REST) Name() string { return "gate" }

// Enabled reports whether credentials were provided.
func (r *REST) Enabled() bool { return r != nil && r.enabled }

// Settle returns the futures settle currency (usdt).
func (r *REST) Settle() string {
	if r == nil || r.settle == "" {
		return "usdt"
	}
	return r.settle
}

// BaseURL returns the REST host root.
func (r *REST) BaseURL() string {
	if r == nil {
		return mainnetREST
	}
	return r.baseURL
}

// MapSymbol implements exchange.TradingVenue.
func (r *REST) MapSymbol(canonical exchange.Symbol) (string, error) {
	return MapSymbol(canonical)
}

// PlaceMarket is a scaffold stub.
func (r *REST) PlaceMarket(ctx context.Context, req exchange.OrderRequest) (exchange.OrderAck, error) {
	if err := ctx.Err(); err != nil {
		return exchange.OrderAck{}, err
	}
	if r == nil || !r.enabled {
		return exchange.OrderAck{}, ErrDisabled
	}
	native, err := r.MapSymbol(req.Symbol)
	if err != nil {
		return exchange.OrderAck{}, err
	}
	r.log.Warn("gate PlaceMarket stub", "symbol", native, "side", req.Side, "qty", req.Qty)
	return exchange.OrderAck{}, fmt.Errorf("%w: PlaceMarket %s", ErrNotImplemented, native)
}

// Cancel is a scaffold stub.
func (r *REST) Cancel(ctx context.Context, symbol exchange.Symbol, orderID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r == nil || !r.enabled {
		return ErrDisabled
	}
	native, err := r.MapSymbol(symbol)
	if err != nil {
		return err
	}
	_ = native
	_ = orderID
	return fmt.Errorf("%w: Cancel", ErrNotImplemented)
}

// QueryOrder is a scaffold stub.
func (r *REST) QueryOrder(ctx context.Context, symbol exchange.Symbol, orderID string) (exchange.OrderAck, error) {
	if err := ctx.Err(); err != nil {
		return exchange.OrderAck{}, err
	}
	if r == nil || !r.enabled {
		return exchange.OrderAck{}, ErrDisabled
	}
	_, err := r.MapSymbol(symbol)
	if err != nil {
		return exchange.OrderAck{}, err
	}
	_ = orderID
	return exchange.OrderAck{}, fmt.Errorf("%w: QueryOrder", ErrNotImplemented)
}

// Positions is a scaffold stub.
func (r *REST) Positions(ctx context.Context, symbols ...exchange.Symbol) ([]exchange.Position, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if r == nil || !r.enabled {
		return nil, ErrDisabled
	}
	_ = symbols
	return nil, fmt.Errorf("%w: Positions", ErrNotImplemented)
}

// Balances is a scaffold stub.
func (r *REST) Balances(ctx context.Context) (exchange.BalanceSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return exchange.BalanceSnapshot{}, err
	}
	if r == nil || !r.enabled {
		return exchange.BalanceSnapshot{}, ErrDisabled
	}
	return exchange.BalanceSnapshot{}, fmt.Errorf("%w: Balances", ErrNotImplemented)
}

// PingPublic hits a public endpoint to verify connectivity (no auth).
// Useful for future smoke tests; currently unused by the daemon.
func (r *REST) PingPublic(ctx context.Context) error {
	if r == nil || r.httpClient == nil {
		return fmt.Errorf("gate: nil client")
	}
	url := strings.TrimRight(r.baseURL, "/") + "/api/v4/futures/" + r.Settle() + "/contracts"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	res, err := r.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode >= 400 {
		return fmt.Errorf("gate public contracts: HTTP %d", res.StatusCode)
	}
	return nil
}

var _ exchange.TradingVenue = (*REST)(nil)
