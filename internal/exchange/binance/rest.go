package binance

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"

	"ai-trade/internal/exchange"

	"github.com/adshao/go-binance/v2/futures"
	"github.com/shopspring/decimal"
)

// REST is a signed Binance USDT-M Futures client (order / cancel / position / account).
// Public market data remains on Feed (WS); this client is for private trading only.
// Implements exchange.TradingVenue.
type REST struct {
	cli        *futures.Client
	log        *slog.Logger
	useTestnet bool

	levMu sync.Mutex
	lev   map[string]int // last set leverage per symbol
}

// Name implements exchange.TradingVenue.
func (r *REST) Name() string { return "binance" }

// MapSymbol implements exchange.TradingVenue (USDT-M uses canonical BTCUSDT ids).
func (r *REST) MapSymbol(canonical exchange.Symbol) (string, error) {
	s := strings.ToUpper(strings.TrimSpace(string(canonical)))
	if s == "" {
		return "", fmt.Errorf("binance: empty symbol")
	}
	return s, nil
}

// RESTConfig wires API credentials.
type RESTConfig struct {
	APIKey     string
	APISecret  string
	UseTestnet bool
	Logger     *slog.Logger
}

// NewREST constructs a signed futures REST client.
func NewREST(cfg RESTConfig) (*REST, error) {
	key := strings.TrimSpace(cfg.APIKey)
	sec := strings.TrimSpace(cfg.APISecret)
	if key == "" || sec == "" {
		return nil, fmt.Errorf("binance REST: api key/secret required")
	}
	log := cfg.Logger
	if log == nil {
		log = slog.Default()
	}
	futures.UseTestnet = cfg.UseTestnet
	cli := futures.NewClient(key, sec)
	return &REST{
		cli:        cli,
		log:        log,
		useTestnet: cfg.UseTestnet,
		lev:        make(map[string]int),
	}, nil
}

// UseTestnet reports whether testnet hosts are selected.
func (r *REST) UseTestnet() bool { return r.useTestnet }

// PlaceMarket submits a MARKET order (one-way mode). Sets leverage when requested.
func (r *REST) PlaceMarket(ctx context.Context, req exchange.OrderRequest) (exchange.OrderAck, error) {
	if r == nil || r.cli == nil {
		return exchange.OrderAck{}, fmt.Errorf("binance REST: nil client")
	}
	if req.Type != "" && req.Type != exchange.OrderTypeMarket {
		return exchange.OrderAck{}, fmt.Errorf("binance REST: only market orders supported")
	}
	sym := strings.ToUpper(string(req.Symbol))
	qty, err := formatQty(sym, req.Qty)
	if err != nil {
		return exchange.OrderAck{}, err
	}
	side, err := toSide(req.Side)
	if err != nil {
		return exchange.OrderAck{}, err
	}
	if req.Leverage > 0 {
		if err := r.ensureLeverage(ctx, sym, req.Leverage); err != nil {
			return exchange.OrderAck{}, err
		}
	}

	svc := r.cli.NewCreateOrderService().
		Symbol(sym).
		Side(side).
		Type(futures.OrderTypeMarket).
		Quantity(qty).
		NewOrderResponseType(futures.NewOrderRespTypeRESULT)
	if req.ReduceOnly {
		svc = svc.ReduceOnly(true)
	}
	if cid := strings.TrimSpace(req.ClientID); cid != "" {
		// Binance clientOrderId: ^[\.A-Z\:/a-z0-9_-]{1,36}$
		svc = svc.NewClientOrderID(sanitizeClientID(cid))
	}

	res, err := svc.Do(ctx)
	if err != nil {
		return exchange.OrderAck{}, fmt.Errorf("binance create order: %w", err)
	}
	avg := strings.TrimSpace(res.AvgPrice)
	if avg == "" || avg == "0" || avg == "0.00" {
		avg = avgFromCumQuote(res.CumQuote, res.ExecutedQuantity)
	}
	ack := exchange.OrderAck{
		ClientID:  res.ClientOrderID,
		OrderID:   strconv.FormatInt(res.OrderID, 10),
		Status:    string(res.Status),
		FilledQty: res.ExecutedQuantity,
		AvgPrice:  avg,
		Side:      req.Side,
		Symbol:    req.Symbol,
		Message:   "live",
	}
	r.log.Info("binance LIVE fill",
		"symbol", sym,
		"side", req.Side,
		"qty", ack.FilledQty,
		"avg", ack.AvgPrice,
		"order_id", ack.OrderID,
		"reduce_only", req.ReduceOnly,
	)
	return ack, nil
}

// Cancel cancels an order by exchange order id (numeric) or client order id.
func (r *REST) Cancel(ctx context.Context, symbol exchange.Symbol, orderID string) error {
	if r == nil || r.cli == nil {
		return fmt.Errorf("binance REST: nil client")
	}
	sym := strings.ToUpper(string(symbol))
	svc := r.cli.NewCancelOrderService().Symbol(sym)
	id := strings.TrimSpace(orderID)
	if id == "" {
		return fmt.Errorf("binance cancel: empty order id")
	}
	if n, err := strconv.ParseInt(id, 10, 64); err == nil {
		svc = svc.OrderID(n)
	} else {
		svc = svc.OrigClientOrderID(id)
	}
	_, err := svc.Do(ctx)
	if err != nil {
		return fmt.Errorf("binance cancel: %w", err)
	}
	return nil
}

// Position is an alias for exchange.Position (kept for older call sites).
type Position = exchange.Position

// AccountSnapshot is an alias for exchange.BalanceSnapshot.
type AccountSnapshot = exchange.BalanceSnapshot

// Positions returns non-zero positions (optionally filtered to symbols).
func (r *REST) Positions(ctx context.Context, symbols ...exchange.Symbol) ([]exchange.Position, error) {
	if r == nil || r.cli == nil {
		return nil, fmt.Errorf("binance REST: nil client")
	}
	svc := r.cli.NewGetPositionRiskService()
	if len(symbols) == 1 {
		svc = svc.Symbol(strings.ToUpper(string(symbols[0])))
	}
	rows, err := svc.Do(ctx)
	if err != nil {
		return nil, fmt.Errorf("binance positionRisk: %w", err)
	}
	want := map[string]bool{}
	for _, s := range symbols {
		want[strings.ToUpper(string(s))] = true
	}
	out := make([]exchange.Position, 0, len(rows))
	for _, row := range rows {
		amt, err := decimal.NewFromString(row.PositionAmt)
		if err != nil || amt.IsZero() {
			continue
		}
		sym := strings.ToUpper(row.Symbol)
		if len(want) > 0 && !want[sym] {
			continue
		}
		out = append(out, exchange.Position{
			Symbol:           exchange.Symbol(sym),
			PositionAmt:      row.PositionAmt,
			EntryPrice:       row.EntryPrice,
			MarkPrice:        row.MarkPrice,
			UnrealizedProfit: row.UnRealizedProfit,
			Leverage:         row.Leverage,
			Notional:         row.Notional,
		})
	}
	return out, nil
}

// Balances implements exchange.TradingVenue (futures wallet / margin).
func (r *REST) Balances(ctx context.Context) (exchange.BalanceSnapshot, error) {
	return r.Account(ctx)
}

// Account fetches futures account balances / margin.
func (r *REST) Account(ctx context.Context) (exchange.BalanceSnapshot, error) {
	if r == nil || r.cli == nil {
		return exchange.BalanceSnapshot{}, fmt.Errorf("binance REST: nil client")
	}
	acc, err := r.cli.NewGetAccountService().Do(ctx)
	if err != nil {
		return exchange.BalanceSnapshot{}, fmt.Errorf("binance account: %w", err)
	}
	return exchange.BalanceSnapshot{
		TotalWalletBalance: acc.TotalWalletBalance,
		AvailableBalance:   acc.AvailableBalance,
		TotalUnrealizedPnL: acc.TotalUnrealizedProfit,
		TotalMarginBalance: acc.TotalMarginBalance,
	}, nil
}

// QueryOrder fetches an order by exchange id (numeric) or client order id.
func (r *REST) QueryOrder(ctx context.Context, symbol exchange.Symbol, orderID string) (exchange.OrderAck, error) {
	if r == nil || r.cli == nil {
		return exchange.OrderAck{}, fmt.Errorf("binance REST: nil client")
	}
	sym := strings.ToUpper(string(symbol))
	id := strings.TrimSpace(orderID)
	if id == "" {
		return exchange.OrderAck{}, fmt.Errorf("binance query: empty order id")
	}
	svc := r.cli.NewGetOrderService().Symbol(sym)
	if n, err := strconv.ParseInt(id, 10, 64); err == nil {
		svc = svc.OrderID(n)
	} else {
		svc = svc.OrigClientOrderID(id)
	}
	res, err := svc.Do(ctx)
	if err != nil {
		return exchange.OrderAck{}, fmt.Errorf("binance query order: %w", err)
	}
	avg := strings.TrimSpace(res.AvgPrice)
	if avg == "" || avg == "0" || avg == "0.00" {
		avg = avgFromCumQuote(res.CumQuote, res.ExecutedQuantity)
	}
	return exchange.OrderAck{
		ClientID:  res.ClientOrderID,
		OrderID:   strconv.FormatInt(res.OrderID, 10),
		Status:    string(res.Status),
		FilledQty: res.ExecutedQuantity,
		AvgPrice:  avg,
		Symbol:    exchange.Symbol(sym),
		Message:   "query",
	}, nil
}

var _ exchange.TradingVenue = (*REST)(nil)

func (r *REST) ensureLeverage(ctx context.Context, symbol string, lev int) error {
	if lev <= 0 {
		return nil
	}
	r.levMu.Lock()
	prev, ok := r.lev[symbol]
	r.levMu.Unlock()
	if ok && prev == lev {
		return nil
	}
	_, err := r.cli.NewChangeLeverageService().Symbol(symbol).Leverage(lev).Do(ctx)
	if err != nil {
		return fmt.Errorf("binance change leverage %s x%d: %w", symbol, lev, err)
	}
	r.levMu.Lock()
	r.lev[symbol] = lev
	r.levMu.Unlock()
	return nil
}

func toSide(s exchange.Side) (futures.SideType, error) {
	switch s {
	case exchange.SideBuy:
		return futures.SideTypeBuy, nil
	case exchange.SideSell:
		return futures.SideTypeSell, nil
	default:
		return "", fmt.Errorf("binance: invalid side %q", s)
	}
}

// formatQty rounds qty to a safe step for known USDT-M symbols.
// Crypto BTC/ETH use 0.001; US equity TradFi index perps (SPY/QQQ/IWM) use 0.01.
func formatQty(symbol, qty string) (string, error) {
	q, err := decimal.NewFromString(strings.TrimSpace(qty))
	if err != nil || !q.GreaterThan(decimal.Zero) {
		return "", fmt.Errorf("binance: invalid qty %q", qty)
	}
	step := decimal.RequireFromString("0.001")
	switch strings.ToUpper(symbol) {
	case "BTCUSDT", "ETHUSDT":
		step = decimal.RequireFromString("0.001")
	case "SPYUSDT", "QQQUSDT", "IWMUSDT":
		step = decimal.RequireFromString("0.01")
	default:
		if spec, ok := DefaultSpecs()[exchange.Symbol(strings.ToUpper(symbol))]; ok && spec.QtyStepSize != "" {
			if s, err := decimal.NewFromString(spec.QtyStepSize); err == nil && s.GreaterThan(decimal.Zero) {
				step = s
			}
		}
	}
	// Floor to step to avoid exceeding free margin on odd floats.
	q = q.Div(step).Floor().Mul(step)
	if !q.GreaterThan(decimal.Zero) {
		return "", fmt.Errorf("binance: qty %s rounds to zero with step %s", qty, step.String())
	}
	return q.String(), nil
}

func avgFromCumQuote(cumQuote, executedQty string) string {
	cq, err1 := decimal.NewFromString(strings.TrimSpace(cumQuote))
	eq, err2 := decimal.NewFromString(strings.TrimSpace(executedQty))
	if err1 != nil || err2 != nil || !eq.GreaterThan(decimal.Zero) {
		return ""
	}
	return cq.Div(eq).String()
}

func sanitizeClientID(id string) string {
	var b strings.Builder
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '.' || r == '_' || r == '-' || r == ':' || r == '/':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
		if b.Len() >= 36 {
			break
		}
	}
	out := b.String()
	if out == "" {
		return "aitrade"
	}
	return out
}
