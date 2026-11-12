package gate

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"ai-trade/internal/exchange"

	"github.com/shopspring/decimal"
)

const tradfiPrefix = apiPrefix + "/tradfi"

// placeMarketCFD submits a Gate TradFi/CFD market order (POST /tradfi/orders).
// Req.Qty is treated as CFD volume (lots), not coin amount.
// ReduceOnly closes an open CFD position via POST /tradfi/positions/{id}/close.
func (r *REST) placeMarketCFD(ctx context.Context, req exchange.OrderRequest) (exchange.OrderAck, error) {
	if !r.cfdEnabled {
		return exchange.OrderAck{}, fmt.Errorf("gate CFD: disabled (exchange.gate.cfd_enabled=false)")
	}
	native, err := MapSymbol(req.Symbol)
	if err != nil {
		return exchange.OrderAck{}, err
	}
	if req.ReduceOnly {
		return r.closeCFDPosition(ctx, req, native)
	}

	side := cfdSide(req.Side)
	if side == 0 {
		return exchange.OrderAck{}, fmt.Errorf("gate CFD: invalid side %q", req.Side)
	}
	vol := strings.TrimSpace(req.Qty)
	if vol == "" {
		return exchange.OrderAck{}, fmt.Errorf("gate CFD: empty volume")
	}
	if q, err := decimal.NewFromString(vol); err != nil || !q.GreaterThan(decimal.Zero) {
		return exchange.OrderAck{}, fmt.Errorf("gate CFD: invalid volume %q", req.Qty)
	}

	body := map[string]any{
		"symbol":     native,
		"side":       side,
		"volume":     vol,
		"price_type": "market",
		"price":      "0",
	}
	if req.Leverage > 0 {
		body["leverage"] = req.Leverage
	}

	raw, status, err := r.doSigned(ctx, http.MethodPost, tradfiPrefix+"/orders", "", body)
	if err != nil {
		return exchange.OrderAck{}, err
	}
	if err := tradfiHTTPErr("create order", status, raw); err != nil {
		return exchange.OrderAck{}, err
	}

	logID := parseTradfiCreateID(raw)
	ack := exchange.OrderAck{
		OrderID:   logID,
		Status:    "submitted",
		FilledQty: vol,
		Side:      req.Side,
		Symbol:    req.Symbol,
		Message:   "cfd-live",
		ClientID:  strings.TrimSpace(req.ClientID),
	}
	// Resolve queue/log id → order id + fill when possible (best-effort; async).
	if logID != "" {
		if filled, ferr := r.queryCFDByLogID(ctx, req.Symbol, logID); ferr == nil {
			ack = filled
			ack.Message = "cfd-live"
		}
	}
	r.log.Info("gate CFD LIVE fill",
		"symbol", native,
		"side", req.Side,
		"volume", vol,
		"order_id", ack.OrderID,
		"avg", ack.AvgPrice,
		"reduce_only", false,
	)
	return ack, nil
}

func (r *REST) closeCFDPosition(ctx context.Context, req exchange.OrderRequest, native string) (exchange.OrderAck, error) {
	pos, err := r.findCFDPosition(ctx, native)
	if err != nil {
		return exchange.OrderAck{}, err
	}
	if pos.PositionID == 0 {
		return exchange.OrderAck{}, fmt.Errorf("gate CFD: no open position for %s", native)
	}
	vol := strings.TrimSpace(req.Qty)
	body := map[string]any{"close_type": 2} // full close
	if vol != "" {
		if q, err := decimal.NewFromString(vol); err == nil && q.GreaterThan(decimal.Zero) {
			// Partial when requested qty < position volume.
			posVol, _ := decimal.NewFromString(strings.TrimSpace(pos.Volume))
			if posVol.GreaterThan(decimal.Zero) && q.LessThan(posVol) {
				body["close_type"] = 1
				body["close_volume"] = vol
			}
		}
	}
	path := tradfiPrefix + "/positions/" + strconv.FormatInt(pos.PositionID, 10) + "/close"
	raw, status, err := r.doSigned(ctx, http.MethodPost, path, "", body)
	if err != nil {
		return exchange.OrderAck{}, err
	}
	if err := tradfiHTTPErr("close position", status, raw); err != nil {
		return exchange.OrderAck{}, err
	}
	closedVol := pos.Volume
	if v, ok := body["close_volume"].(string); ok && v != "" {
		closedVol = v
	}
	ack := exchange.OrderAck{
		OrderID:   strconv.FormatInt(pos.PositionID, 10),
		Status:    "closed",
		FilledQty: closedVol,
		AvgPrice:  "",
		Side:      req.Side,
		Symbol:    req.Symbol,
		Message:   "cfd-close",
	}
	r.log.Info("gate CFD LIVE close",
		"symbol", native,
		"position_id", pos.PositionID,
		"volume", closedVol,
	)
	return ack, nil
}

func (r *REST) cancelCFD(ctx context.Context, orderID string) error {
	if !r.cfdEnabled {
		return fmt.Errorf("gate CFD: disabled")
	}
	id := strings.TrimSpace(orderID)
	if id == "" {
		return fmt.Errorf("gate CFD cancel: empty order id")
	}
	path := tradfiPrefix + "/orders/" + url.PathEscape(id)
	raw, status, err := r.doSigned(ctx, http.MethodDelete, path, "", nil)
	if err != nil {
		return err
	}
	return tradfiHTTPErr("cancel", status, raw)
}

func (r *REST) queryCFDOrder(ctx context.Context, symbol exchange.Symbol, orderID string) (exchange.OrderAck, error) {
	if !r.cfdEnabled {
		return exchange.OrderAck{}, fmt.Errorf("gate CFD: disabled")
	}
	id := strings.TrimSpace(orderID)
	if id == "" {
		return exchange.OrderAck{}, fmt.Errorf("gate CFD query: empty order id")
	}
	// Prefer log-id lookup (create returns queue/log id).
	if ack, err := r.queryCFDByLogID(ctx, symbol, id); err == nil {
		return ack, nil
	}
	// Fall back: scan active then history for matching order_id.
	if ack, ok, err := r.findCFDOrderInList(ctx, symbol, id, tradfiPrefix+"/orders"); err != nil {
		return exchange.OrderAck{}, err
	} else if ok {
		return ack, nil
	}
	if ack, ok, err := r.findCFDOrderInList(ctx, symbol, id, tradfiPrefix+"/orders/history"); err != nil {
		return exchange.OrderAck{}, err
	} else if ok {
		return ack, nil
	}
	return exchange.OrderAck{}, fmt.Errorf("gate CFD: order %s not found", id)
}

func (r *REST) queryCFDByLogID(ctx context.Context, symbol exchange.Symbol, logID string) (exchange.OrderAck, error) {
	path := tradfiPrefix + "/orders/log/" + url.PathEscape(logID)
	raw, status, err := r.doSigned(ctx, http.MethodGet, path, "", nil)
	if err != nil {
		return exchange.OrderAck{}, err
	}
	if err := tradfiHTTPErr("query log", status, raw); err != nil {
		return exchange.OrderAck{}, err
	}
	var env struct {
		Data cfdOrderLog `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return exchange.OrderAck{}, fmt.Errorf("gate CFD query log decode: %w", err)
	}
	row := env.Data
	oid := strconv.FormatInt(row.OrderID, 10)
	if row.OrderID == 0 && row.LogID != 0 {
		oid = strconv.FormatInt(row.LogID, 10)
	}
	filled := strings.TrimSpace(row.Volume)
	return exchange.OrderAck{
		OrderID:   oid,
		Status:    cfdOrderState(row.State),
		FilledQty: filled,
		AvgPrice:  strings.TrimSpace(row.Price),
		Symbol:    symbol,
		Message:   "cfd-query",
		Side:      cfdSideToExchange(row.Side),
	}, nil
}

func (r *REST) findCFDOrderInList(ctx context.Context, symbol exchange.Symbol, orderID, path string) (exchange.OrderAck, bool, error) {
	raw, status, err := r.doSigned(ctx, http.MethodGet, path, "", nil)
	if err != nil {
		return exchange.OrderAck{}, false, err
	}
	if err := tradfiHTTPErr("list orders", status, raw); err != nil {
		return exchange.OrderAck{}, false, err
	}
	var env struct {
		Data struct {
			List []cfdOrderRow `json:"list"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return exchange.OrderAck{}, false, fmt.Errorf("gate CFD orders decode: %w", err)
	}
	want := strings.TrimSpace(orderID)
	for _, row := range env.Data.List {
		if strconv.FormatInt(row.OrderID, 10) != want {
			continue
		}
		filled := strings.TrimSpace(row.FillVolume)
		if filled == "" {
			filled = strings.TrimSpace(row.Volume)
		}
		avg := strings.TrimSpace(row.Price)
		return exchange.OrderAck{
			OrderID:   want,
			Status:    cfdOrderState(row.State),
			FilledQty: filled,
			AvgPrice:  avg,
			Symbol:    symbol,
			Message:   "cfd-query",
			Side:      cfdSideToExchange(row.Side),
		}, true, nil
	}
	return exchange.OrderAck{}, false, nil
}

func (r *REST) positionsCFD(ctx context.Context, wantNative map[string]bool) ([]exchange.Position, error) {
	if !r.cfdEnabled {
		return nil, nil
	}
	raw, status, err := r.doSigned(ctx, http.MethodGet, tradfiPrefix+"/positions", "", nil)
	if err != nil {
		return nil, err
	}
	if err := tradfiHTTPErr("positions", status, raw); err != nil {
		return nil, err
	}
	var env struct {
		Data struct {
			List []cfdPosition `json:"list"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("gate CFD positions decode: %w", err)
	}
	out := make([]exchange.Position, 0, len(env.Data.List))
	for _, row := range env.Data.List {
		native := strings.ToUpper(strings.TrimSpace(row.Symbol))
		if native == "" {
			continue
		}
		if len(wantNative) > 0 && !wantNative[native] {
			continue
		}
		vol := strings.TrimSpace(row.Volume)
		q, err := decimal.NewFromString(vol)
		if err != nil || !q.GreaterThan(decimal.Zero) {
			continue
		}
		amt := vol
		if strings.EqualFold(row.PositionDir, "Short") {
			amt = q.Neg().String()
		}
		out = append(out, exchange.Position{
			Symbol:           exchange.Symbol(CanonicalSymbol(native)),
			PositionAmt:      amt,
			EntryPrice:       strings.TrimSpace(row.PriceOpen),
			MarkPrice:        strings.TrimSpace(row.CounterpartyPrice),
			UnrealizedProfit: strings.TrimSpace(row.UnrealizedPnL),
			Leverage:         "",
			Notional:         strings.TrimSpace(row.Margin),
		})
	}
	return out, nil
}

func (r *REST) balancesCFD(ctx context.Context) (exchange.BalanceSnapshot, error) {
	if !r.cfdEnabled {
		return exchange.BalanceSnapshot{}, fmt.Errorf("gate CFD: disabled")
	}
	raw, status, err := r.doSigned(ctx, http.MethodGet, tradfiPrefix+"/users/assets", "", nil)
	if err != nil {
		return exchange.BalanceSnapshot{}, err
	}
	if err := tradfiHTTPErr("assets", status, raw); err != nil {
		return exchange.BalanceSnapshot{}, err
	}
	var env struct {
		Data cfdAssets `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return exchange.BalanceSnapshot{}, fmt.Errorf("gate CFD assets decode: %w", err)
	}
	a := env.Data
	return exchange.BalanceSnapshot{
		TotalWalletBalance: strings.TrimSpace(a.Balance),
		AvailableBalance:   strings.TrimSpace(a.MarginFree),
		TotalUnrealizedPnL: strings.TrimSpace(a.UnrealizedPnL),
		TotalMarginBalance: strings.TrimSpace(a.Equity),
	}, nil
}

func (r *REST) findCFDPosition(ctx context.Context, native string) (cfdPosition, error) {
	raw, status, err := r.doSigned(ctx, http.MethodGet, tradfiPrefix+"/positions", "", nil)
	if err != nil {
		return cfdPosition{}, err
	}
	if err := tradfiHTTPErr("positions", status, raw); err != nil {
		return cfdPosition{}, err
	}
	var env struct {
		Data struct {
			List []cfdPosition `json:"list"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return cfdPosition{}, fmt.Errorf("gate CFD positions decode: %w", err)
	}
	want := strings.ToUpper(native)
	for _, row := range env.Data.List {
		if strings.ToUpper(strings.TrimSpace(row.Symbol)) == want {
			return row, nil
		}
	}
	return cfdPosition{}, nil
}

type cfdOrderLog struct {
	OrderID   int64  `json:"order_id"`
	LogID     int64  `json:"log_id"`
	Symbol    string `json:"symbol"`
	PriceType string `json:"price_type"`
	State     int    `json:"state"`
	Side      int    `json:"side"`
	Volume    string `json:"volume"`
	Price     string `json:"price"`
}

type cfdOrderRow struct {
	OrderID    int64  `json:"order_id"`
	Symbol     string `json:"symbol"`
	State      int    `json:"state"`
	Side       int    `json:"side"`
	Volume     string `json:"volume"`
	FillVolume string `json:"fill_volume"`
	Price      string `json:"price"`
}

type cfdPosition struct {
	PositionID         int64  `json:"position_id"`
	Symbol             string `json:"symbol"`
	Margin             string `json:"margin"`
	UnrealizedPnL      string `json:"unrealized_pnl"`
	Volume             string `json:"volume"`
	PriceOpen          string `json:"price_open"`
	PositionDir        string `json:"position_dir"`
	CounterpartyPrice  string `json:"counterparty_price"`
}

type cfdAssets struct {
	Equity        string `json:"equity"`
	Balance       string `json:"balance"`
	Margin        string `json:"margin"`
	MarginFree    string `json:"margin_free"`
	UnrealizedPnL string `json:"unrealized_pnl"`
}

func cfdSide(side exchange.Side) int {
	switch side {
	case exchange.SideBuy:
		return 2
	case exchange.SideSell:
		return 1
	default:
		return 0
	}
}

func cfdSideToExchange(side int) exchange.Side {
	switch side {
	case 2:
		return exchange.SideBuy
	case 1:
		return exchange.SideSell
	default:
		return ""
	}
}

func cfdOrderState(state int) string {
	switch state {
	case 1:
		return "new"
	case 2:
		return "canceled"
	case 3:
		return "partially_filled"
	case 4:
		return "filled"
	case 5:
		return "rejected"
	default:
		return strconv.Itoa(state)
	}
}

func parseTradfiCreateID(raw []byte) string {
	var env struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return ""
	}
	return strings.TrimSpace(env.Data.ID)
}

func tradfiHTTPErr(op string, status int, raw []byte) error {
	var env struct {
		Label   string `json:"label"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(raw, &env)
	if status >= 400 {
		msg := strings.TrimSpace(env.Message)
		if msg == "" {
			msg = truncate(string(raw), 240)
		}
		label := strings.TrimSpace(env.Label)
		if label != "" {
			return fmt.Errorf("gate CFD %s: HTTP %d %s: %s", op, status, label, msg)
		}
		return fmt.Errorf("gate CFD %s: HTTP %d: %s", op, status, msg)
	}
	if label := strings.TrimSpace(env.Label); label != "" && !strings.EqualFold(label, "SUCCESS") {
		msg := strings.TrimSpace(env.Message)
		if msg == "" {
			msg = label
		}
		return fmt.Errorf("gate CFD %s: %s: %s", op, label, msg)
	}
	return nil
}

// mergeBalanceSnapshots adds two decimal-string snapshots (empty treated as 0).
func mergeBalanceSnapshots(a, b exchange.BalanceSnapshot) exchange.BalanceSnapshot {
	add := func(x, y string) string {
		xd, err1 := decimal.NewFromString(strings.TrimSpace(x))
		yd, err2 := decimal.NewFromString(strings.TrimSpace(y))
		if err1 != nil {
			xd = decimal.Zero
		}
		if err2 != nil {
			yd = decimal.Zero
		}
		return xd.Add(yd).String()
	}
	return exchange.BalanceSnapshot{
		TotalWalletBalance: add(a.TotalWalletBalance, b.TotalWalletBalance),
		AvailableBalance:   add(a.AvailableBalance, b.AvailableBalance),
		TotalUnrealizedPnL: add(a.TotalUnrealizedPnL, b.TotalUnrealizedPnL),
		TotalMarginBalance: add(a.TotalMarginBalance, b.TotalMarginBalance),
	}
}
