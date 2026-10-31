# usstock（美股会话领先信号 · Phase-1）

一期**仍只做加密合约纸交易**。本包装的是美股 **RTH 会话检测** + **免费公开指数/ETF 代理行情**，作为 `us_session_track` 策略的领先信号（lead），**不下美股单、不接券商**。

## 已实现

| 能力 | 说明 |
|------|------|
| 会话 | `America/New_York` 常规交易时段 ≈ **09:30–16:00 ET**（IANA 时区，尊重夏令时）；周末关闭；节假日 Phase-1 未剔除 |
| 行情 | 默认 **Yahoo Finance** `v8/finance/chart`（SPY/QQQ 等），**无需 API Key** |
| 信号 | 近 N 分钟收益 vs 阈值；可选首标的 EMA 快慢线确认；多标的平均 |
| 消费方 | `strategy.us_session_track` → 美股偏多则纸多 BTC/ETH，偏空则纸空；盘外 idle |

配置见 `configs/default.yaml` 的 `us_equity:` 与 `strategies: us_session_track`。

## 可选 Finnhub

若设置 `us_equity.provider: finnhub`，需在环境变量（默认 `FINNHUB_API_KEY`）提供免费 key。Phase-1 daemon 在无 key 时会回退 Yahoo；有 key 时仍走 Yahoo（Finnhub 适配器预留，避免引入强依赖）。

## Phase 2+（未做）

| 用途 | 候选 |
|------|------|
| 券商 / 纸交易 | Alpaca（优先）、Interactive Brokers（次选） |
| 正式行情 | Polygon 或 Alpaca Market Data |

领域接口见 `internal/exchange`：`MarketDataFeed`、`OrderRouter`、`Clock` / `SessionCalendar`、`InstrumentSpec`；资产类别钩子 `AssetClass = us_equity`。
