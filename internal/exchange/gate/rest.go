package gate

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"ai-trade/internal/exchange"

	"github.com/shopspring/decimal"
)

// ErrDisabled is returned when the adapter is constructed without credentials.
var ErrDisabled = errors.New("gate: adapter disabled (no API credentials)")

const (
	mainnetREST = "https://api.gateio.ws"
	testnetREST = "https://fx-api-testnet.gateio.ws"
	apiPrefix   = "/api/v4"
)

// REST is a signed Gate.io TradingVenue that splits by instrument class:
//   - BTC/ETH (and other crypto *USDT) → USDT perpetual futures (普通合约)
//   - US index (SPYUSDT/QQQUSDT/DIAUSDT) → TradFi CFD /tradfi/* (差价合约)
type REST struct {
	apiKey     string
	apiSecret  string
	settle     string // usdt | btc
	baseURL    string
	httpClient *http.Client
	log        *slog.Logger
	enabled    bool
	cfdEnabled bool

	levMu sync.Mutex
	lev   map[string]int // last set leverage per native contract

	contractMu sync.Mutex
	contracts  map[string]contractInfo
}

type contractInfo struct {
	Quanto   decimal.Decimal
	OrderMin int64
}

// RESTConfig wires optional Gate credentials (prefer env via broker.Resolve).
type RESTConfig struct {
	APIKey     string
	APISecret  string
	Settle     string // default "usdt"
	UseTestnet bool
	// CFDEnabled gates LIVE TradFi/CFD order paths (default true when nil).
	// MapSymbol still maps US indices for paper routing when false.
	CFDEnabled *bool
	Logger     *slog.Logger
	HTTPClient *http.Client
}

// NewREST constructs a Gate futures+CFD REST client.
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
	cfdOn := cfg.CFDEnabled == nil || *cfg.CFDEnabled
	if !enabled {
		log.Info("gate REST: disabled (empty credentials)", "cfd_enabled", cfdOn)
	} else {
		log.Info("gate REST: ready for live trading",
			"settle", settle,
			"testnet", cfg.UseTestnet,
			"cfd_enabled", cfdOn,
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
		cfdEnabled: cfdOn,
		lev:        make(map[string]int),
		contracts:  make(map[string]contractInfo),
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

// PlaceMarket submits a MARKET order.
// Crypto perps: price=0 + tif=ioc; Req.Qty is coin amount → contracts via quanto.
// US index CFD: POST /tradfi/orders (price_type=market); Req.Qty is CFD volume.
func (r *REST) PlaceMarket(ctx context.Context, req exchange.OrderRequest) (exchange.OrderAck, error) {
	if err := ctx.Err(); err != nil {
		return exchange.OrderAck{}, err
	}
	if r == nil || !r.enabled {
		return exchange.OrderAck{}, ErrDisabled
	}
	if req.Type != "" && req.Type != exchange.OrderTypeMarket {
		return exchange.OrderAck{}, fmt.Errorf("gate REST: only market orders supported")
	}
	if IsCFDSymbol(req.Symbol) {
		return r.placeMarketCFD(ctx, req)
	}
	native, err := r.MapSymbol(req.Symbol)
	if err != nil {
		return exchange.OrderAck{}, err
	}
	info, err := r.contract(ctx, native)
	if err != nil {
		return exchange.OrderAck{}, err
	}
	size, err := coinQtyToSize(req.Qty, req.Side, info)
	if err != nil {
		return exchange.OrderAck{}, err
	}
	if req.Leverage > 0 {
		if err := r.ensureLeverage(ctx, native, req.Leverage); err != nil {
			return exchange.OrderAck{}, err
		}
	}

	body := map[string]any{
		"contract": native,
		"size":     size,
		"price":    "0",
		"tif":      "ioc",
	}
	if req.ReduceOnly {
		body["reduce_only"] = true
	}
	if cid := sanitizeTextID(req.ClientID); cid != "" {
		body["text"] = cid
	}

	raw, status, err := r.doSigned(ctx, http.MethodPost, r.futuresPath("/orders"), "", body)
	if err != nil {
		return exchange.OrderAck{}, err
	}
	if status >= 400 {
		return exchange.OrderAck{}, fmt.Errorf("gate create order: HTTP %d: %s", status, truncate(string(raw), 240))
	}
	var res gateOrder
	if err := json.Unmarshal(raw, &res); err != nil {
		return exchange.OrderAck{}, fmt.Errorf("gate create order decode: %w", err)
	}
	filledContracts := absInt64(res.Size) - absInt64(res.Left)
	if filledContracts < 0 {
		filledContracts = absInt64(res.Size)
	}
	filledCoin := sizeToCoinQty(filledContracts, info)
	avg := strings.TrimSpace(res.FillPrice)
	if avg == "0" || avg == "0.0" || avg == "0.00" {
		avg = ""
	}
	ack := exchange.OrderAck{
		ClientID:  strings.TrimPrefix(res.Text, "t-"),
		OrderID:   strconv.FormatInt(res.ID, 10),
		Status:    res.Status,
		FilledQty: filledCoin,
		AvgPrice:  avg,
		Side:      req.Side,
		Symbol:    req.Symbol,
		Message:   "live",
	}
	if ack.ClientID == "" && strings.HasPrefix(res.Text, "t-") {
		ack.ClientID = res.Text
	}
	r.log.Info("gate LIVE fill",
		"symbol", native,
		"side", req.Side,
		"size", size,
		"qty", ack.FilledQty,
		"avg", ack.AvgPrice,
		"order_id", ack.OrderID,
		"reduce_only", req.ReduceOnly,
	)
	return ack, nil
}

// Cancel cancels an open order by exchange order id.
func (r *REST) Cancel(ctx context.Context, symbol exchange.Symbol, orderID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r == nil || !r.enabled {
		return ErrDisabled
	}
	if IsCFDSymbol(symbol) {
		return r.cancelCFD(ctx, orderID)
	}
	native, err := r.MapSymbol(symbol)
	if err != nil {
		return err
	}
	id := strings.TrimSpace(orderID)
	if id == "" {
		return fmt.Errorf("gate cancel: empty order id")
	}
	path := r.futuresPath("/orders/" + url.PathEscape(id))
	raw, status, err := r.doSigned(ctx, http.MethodDelete, path, "", nil)
	if err != nil {
		return err
	}
	if status >= 400 {
		return fmt.Errorf("gate cancel %s %s: HTTP %d: %s", native, id, status, truncate(string(raw), 240))
	}
	return nil
}

// QueryOrder fetches an order by exchange id.
func (r *REST) QueryOrder(ctx context.Context, symbol exchange.Symbol, orderID string) (exchange.OrderAck, error) {
	if err := ctx.Err(); err != nil {
		return exchange.OrderAck{}, err
	}
	if r == nil || !r.enabled {
		return exchange.OrderAck{}, ErrDisabled
	}
	if IsCFDSymbol(symbol) {
		return r.queryCFDOrder(ctx, symbol, orderID)
	}
	native, err := r.MapSymbol(symbol)
	if err != nil {
		return exchange.OrderAck{}, err
	}
	id := strings.TrimSpace(orderID)
	if id == "" {
		return exchange.OrderAck{}, fmt.Errorf("gate query: empty order id")
	}
	info, err := r.contract(ctx, native)
	if err != nil {
		return exchange.OrderAck{}, err
	}
	path := r.futuresPath("/orders/" + url.PathEscape(id))
	raw, status, err := r.doSigned(ctx, http.MethodGet, path, "", nil)
	if err != nil {
		return exchange.OrderAck{}, err
	}
	if status >= 400 {
		return exchange.OrderAck{}, fmt.Errorf("gate query order: HTTP %d: %s", status, truncate(string(raw), 240))
	}
	var res gateOrder
	if err := json.Unmarshal(raw, &res); err != nil {
		return exchange.OrderAck{}, fmt.Errorf("gate query order decode: %w", err)
	}
	filledContracts := absInt64(res.Size) - absInt64(res.Left)
	if filledContracts < 0 {
		filledContracts = absInt64(res.Size)
	}
	avg := strings.TrimSpace(res.FillPrice)
	if avg == "0" || avg == "0.0" || avg == "0.00" {
		avg = ""
	}
	return exchange.OrderAck{
		ClientID:  strings.TrimPrefix(res.Text, "t-"),
		OrderID:   strconv.FormatInt(res.ID, 10),
		Status:    res.Status,
		FilledQty: sizeToCoinQty(filledContracts, info),
		AvgPrice:  avg,
		Symbol:    symbol,
		Message:   "query",
	}, nil
}

// Positions returns non-zero positions (futures + CFD when enabled).
func (r *REST) Positions(ctx context.Context, symbols ...exchange.Symbol) ([]exchange.Position, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if r == nil || !r.enabled {
		return nil, ErrDisabled
	}
	wantFutures := map[string]bool{}
	wantCFD := map[string]bool{}
	onlyCFD := false
	onlyFutures := false
	if len(symbols) > 0 {
		cfdN, futN := 0, 0
		for _, s := range symbols {
			native, err := r.MapSymbol(s)
			if err != nil {
				continue
			}
			if IsCFDSymbol(s) {
				wantCFD[native] = true
				cfdN++
			} else {
				wantFutures[native] = true
				futN++
			}
		}
		onlyCFD = cfdN > 0 && futN == 0
		onlyFutures = futN > 0 && cfdN == 0
	}

	var out []exchange.Position
	if !onlyCFD {
		raw, status, err := r.doSigned(ctx, http.MethodGet, r.futuresPath("/positions"), "", nil)
		if err != nil {
			return nil, err
		}
		if status >= 400 {
			return nil, fmt.Errorf("gate positions: HTTP %d: %s", status, truncate(string(raw), 240))
		}
		var rows []gatePosition
		if err := json.Unmarshal(raw, &rows); err != nil {
			return nil, fmt.Errorf("gate positions decode: %w", err)
		}
		for _, row := range rows {
			if row.Size == 0 {
				continue
			}
			native := strings.ToUpper(row.Contract)
			if len(wantFutures) > 0 && !wantFutures[native] {
				continue
			}
			info, err := r.contract(ctx, native)
			if err != nil {
				return nil, err
			}
			amt := sizeToCoinQtySigned(row.Size, info)
			canon := CanonicalSymbol(native)
			out = append(out, exchange.Position{
				Symbol:           exchange.Symbol(canon),
				PositionAmt:      amt,
				EntryPrice:       row.EntryPrice,
				MarkPrice:        row.MarkPrice,
				UnrealizedProfit: row.UnrealisedPnL,
				Leverage:         row.Leverage,
				Notional:         row.Value,
			})
		}
	}
	if !onlyFutures && r.cfdEnabled {
		cfdPos, err := r.positionsCFD(ctx, wantCFD)
		if err != nil {
			return nil, err
		}
		out = append(out, cfdPos...)
	}
	return out, nil
}

// Balances merges futures wallet with CFD account assets when CFD is enabled.
// Futures and CFD are separate Gate wallets — summed for a single snapshot;
// see docs for the dual-account limitation.
func (r *REST) Balances(ctx context.Context) (exchange.BalanceSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return exchange.BalanceSnapshot{}, err
	}
	if r == nil || !r.enabled {
		return exchange.BalanceSnapshot{}, ErrDisabled
	}
	raw, status, err := r.doSigned(ctx, http.MethodGet, r.futuresPath("/accounts"), "", nil)
	if err != nil {
		return exchange.BalanceSnapshot{}, err
	}
	if status >= 400 {
		return exchange.BalanceSnapshot{}, fmt.Errorf("gate accounts: HTTP %d: %s", status, truncate(string(raw), 240))
	}
	var acc gateAccount
	if err := json.Unmarshal(raw, &acc); err != nil {
		return exchange.BalanceSnapshot{}, fmt.Errorf("gate accounts decode: %w", err)
	}
	snap := exchange.BalanceSnapshot{
		TotalWalletBalance: acc.Total,
		AvailableBalance:   acc.Available,
		TotalUnrealizedPnL: acc.UnrealisedPnL,
		TotalMarginBalance: acc.Total,
	}
	if r.cfdEnabled {
		cfdSnap, err := r.balancesCFD(ctx)
		if err != nil {
			// CFD account may be inactive; keep futures and log.
			r.log.Warn("gate CFD balances skipped", "err", err)
			return snap, nil
		}
		snap = mergeBalanceSnapshots(snap, cfdSnap)
	}
	return snap, nil
}

// PingPublic hits a public endpoint to verify connectivity (no auth).
func (r *REST) PingPublic(ctx context.Context) error {
	if r == nil || r.httpClient == nil {
		return fmt.Errorf("gate: nil client")
	}
	url := strings.TrimRight(r.baseURL, "/") + apiPrefix + "/futures/" + r.Settle() + "/contracts"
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

func (r *REST) futuresPath(suffix string) string {
	return apiPrefix + "/futures/" + r.Settle() + suffix
}

func (r *REST) ensureLeverage(ctx context.Context, contract string, lev int) error {
	if lev <= 0 {
		return nil
	}
	r.levMu.Lock()
	prev, ok := r.lev[contract]
	r.levMu.Unlock()
	if ok && prev == lev {
		return nil
	}
	path := r.futuresPath("/positions/" + url.PathEscape(contract) + "/leverage")
	query := "leverage=" + strconv.Itoa(lev)
	raw, status, err := r.doSigned(ctx, http.MethodPost, path, query, nil)
	if err != nil {
		return err
	}
	if status >= 400 {
		return fmt.Errorf("gate change leverage %s x%d: HTTP %d: %s", contract, lev, status, truncate(string(raw), 240))
	}
	r.levMu.Lock()
	r.lev[contract] = lev
	r.levMu.Unlock()
	return nil
}

func (r *REST) contract(ctx context.Context, native string) (contractInfo, error) {
	r.contractMu.Lock()
	if info, ok := r.contracts[native]; ok {
		r.contractMu.Unlock()
		return info, nil
	}
	r.contractMu.Unlock()

	path := r.futuresPath("/contracts/" + url.PathEscape(native))
	url := strings.TrimRight(r.baseURL, "/") + path
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return contractInfo{}, err
	}
	req.Header.Set("Accept", "application/json")
	res, err := r.httpClient.Do(req)
	if err != nil {
		return contractInfo{}, fmt.Errorf("gate contract %s: %w", native, err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return contractInfo{}, err
	}
	if res.StatusCode >= 400 {
		return contractInfo{}, fmt.Errorf("gate contract %s: HTTP %d: %s", native, res.StatusCode, truncate(string(raw), 240))
	}
	var row struct {
		QuantoMultiplier string `json:"quanto_multiplier"`
		OrderSizeMin     int64  `json:"order_size_min"`
	}
	if err := json.Unmarshal(raw, &row); err != nil {
		return contractInfo{}, fmt.Errorf("gate contract decode: %w", err)
	}
	q, err := decimal.NewFromString(strings.TrimSpace(row.QuantoMultiplier))
	if err != nil || !q.GreaterThan(decimal.Zero) {
		return contractInfo{}, fmt.Errorf("gate contract %s: invalid quanto_multiplier %q", native, row.QuantoMultiplier)
	}
	info := contractInfo{Quanto: q, OrderMin: row.OrderSizeMin}
	if info.OrderMin <= 0 {
		info.OrderMin = 1
	}
	r.contractMu.Lock()
	r.contracts[native] = info
	r.contractMu.Unlock()
	return info, nil
}

func (r *REST) doSigned(ctx context.Context, method, path, query string, body any) ([]byte, int, error) {
	var payload []byte
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		payload = b
	}
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	sign := signRequest(r.apiSecret, method, path, query, string(payload), ts)

	full := strings.TrimRight(r.baseURL, "/") + path
	if query != "" {
		full += "?" + query
	}
	var bodyReader io.Reader
	if len(payload) > 0 {
		bodyReader = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, full, bodyReader)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("KEY", r.apiKey)
	req.Header.Set("Timestamp", ts)
	req.Header.Set("SIGN", sign)

	res, err := r.httpClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 2<<20))
	if err != nil {
		return nil, res.StatusCode, err
	}
	return raw, res.StatusCode, nil
}

func signRequest(secret, method, path, query, payload, timestamp string) string {
	sum := sha512.Sum512([]byte(payload))
	hashed := hex.EncodeToString(sum[:])
	msg := method + "\n" + path + "\n" + query + "\n" + hashed + "\n" + timestamp
	mac := hmac.New(sha512.New, []byte(secret))
	_, _ = mac.Write([]byte(msg))
	return hex.EncodeToString(mac.Sum(nil))
}

type gateOrder struct {
	ID        int64  `json:"id"`
	Contract  string `json:"contract"`
	Size      int64  `json:"size"`
	Left      int64  `json:"left"`
	FillPrice string `json:"fill_price"`
	Status    string `json:"status"`
	Text      string `json:"text"`
}

type gatePosition struct {
	Contract       string `json:"contract"`
	Size           int64  `json:"size"`
	Leverage       string `json:"leverage"`
	EntryPrice     string `json:"entry_price"`
	MarkPrice      string `json:"mark_price"`
	UnrealisedPnL  string `json:"unrealised_pnl"`
	Value          string `json:"value"`
}

type gateAccount struct {
	Total         string `json:"total"`
	Available     string `json:"available"`
	UnrealisedPnL string `json:"unrealised_pnl"`
}

func coinQtyToSize(qty string, side exchange.Side, info contractInfo) (int64, error) {
	q, err := decimal.NewFromString(strings.TrimSpace(qty))
	if err != nil || !q.GreaterThan(decimal.Zero) {
		return 0, fmt.Errorf("gate: invalid qty %q", qty)
	}
	// contracts = floor(coin / quanto)
	n := q.Div(info.Quanto).Floor()
	if !n.GreaterThan(decimal.Zero) {
		return 0, fmt.Errorf("gate: qty %s rounds to zero contracts (quanto=%s)", qty, info.Quanto.String())
	}
	size := n.IntPart()
	if size < info.OrderMin {
		return 0, fmt.Errorf("gate: size %d below order_size_min %d (qty=%s quanto=%s)", size, info.OrderMin, qty, info.Quanto.String())
	}
	switch side {
	case exchange.SideBuy:
		return size, nil
	case exchange.SideSell:
		return -size, nil
	default:
		return 0, fmt.Errorf("gate: invalid side %q", side)
	}
}

func sizeToCoinQty(contracts int64, info contractInfo) string {
	if contracts <= 0 {
		return "0"
	}
	return info.Quanto.Mul(decimal.NewFromInt(contracts)).String()
}

func sizeToCoinQtySigned(size int64, info contractInfo) string {
	return info.Quanto.Mul(decimal.NewFromInt(size)).String()
}

func absInt64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

// sanitizeTextID builds Gate futures text client id: "t-" + ≤16 safe bytes.
func sanitizeTextID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	id = strings.TrimPrefix(id, "t-")
	var b strings.Builder
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '_' || r == '-' || r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
		if b.Len() >= 16 {
			break
		}
	}
	out := b.String()
	if out == "" {
		out = "aitrade"
	}
	return "t-" + out
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
