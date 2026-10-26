# ai-trade

多资产交易系统（Go）。**一期**仅实现 Binance USDT-M 永续（BTCUSDT / ETHUSDT）的行情采集、模拟盘与复盘闭环骨架；不上实盘，不接美股。

## 要求

- Go 1.22+（本机已验证可用即可）
- 一期行情：Binance **主网公开只读 WebSocket**（无需交易 API Key）

## 快速开始

```powershell
cd E:\myproject\ai-trade
go mod tidy
go build ./...

# 行情采集（主网公开 WS：mark + 1m kline + aggTrade）
# Ctrl+C 结束；或限时冒烟：
go run ./cmd/ingest -duration 20s

# 查看最新 BTC/ETH mark（读取 ingest 写入的 data/latest_quotes.json）
go run ./cmd/viewer

# 不经过文件、直接订阅 WS 看价
go run ./cmd/viewer -live
go run ./cmd/viewer -live -once

# 模拟盘冒烟：主网 mark 定价，开平一笔极小仓（不真下单）
go run ./cmd/paper -smoke -symbol BTCUSDT -qty 0.001 -leverage 5

# 用 ingest 缓存定价（无网或离线）
go run ./cmd/paper -from-cache -smoke -symbol ETHUSDT -qty 0.01

# 手动开仓 / 平仓
go run ./cmd/paper -symbol BTCUSDT -side buy -qty 0.001 -leverage 5
go run ./cmd/paper -symbol BTCUSDT -close

# 日终复盘：按本机本地时区切日，读 data/paper/*.jsonl，写出 data/reviews/
go run ./cmd/review
go run ./cmd/review -date 2026-10-26

# 冒烟：若当日无成交则合成样本成交，再生成报告
go run ./cmd/review -smoke

# 指定配置 / 报价文件
go run ./cmd/ingest -config configs/default.yaml -quotes data/latest_quotes.json
go run ./cmd/viewer -config configs/default.yaml -quotes data/latest_quotes.json
```

`ingest` 将最新 mark / kline / tick 写入 `data/latest_quotes.json`；`viewer` 默认轮询该文件刷新终端。断线时 Binance 适配器会指数退避重连（1s→30s），日志走 `slog`。

`paper` 用主网 mark（或缓存）做**纯模拟**成交：手续费默认 0.04% taker、滑点 4 bps；成交与权益快照落在 `data/paper/`（`fills.jsonl` / `equity.jsonl` / `latest_equity.json`）。回撤 ≥20% 时禁止新开仓；杠杆上限默认 100x。

`review` 按 `timezone.day_cut`（默认 **local**）汇总当日成交与权益，写出 `data/reviews/review-YYYY-MM-DD.md` 与 `.json`。报告含胜率口径说明、开仓快照，以及策略参数 / 运行对比占位节（供日后自适应策略迭代）。

### 日终指标口径（诚实定义）

| 指标 | 定义 |
|------|------|
| 成交笔数 | 当日全部 fill（开/加/减/平） |
| **胜率** | **盈利的已平/减仓笔数 ÷ 已平/减仓笔数**（`realized_pnl > 0`） |
| 已实现 PnL | 当日 reduce/close 的 `realized_pnl` 之和（已含该笔平仓手续费） |
| 手续费 / 滑点 | 当日全部 fill 的 fee / slippage 合计 |
| 日内最大回撤 | 当日权益曲线相对当日峰值的最大回撤 % |

**不把「准确率 ≥ 90%」作为一期验收或已达成声明**；方向命中率属长期观察项，本阶段报告不计算。

## 配置键（`configs/default.yaml`）

| 键 | 默认 | 说明 |
|----|------|------|
| `market.id` | `binance_usdm_mainnet_public` | 主网公开只读行情；可改 testnet 对应 id |
| `symbols` | `BTCUSDT`, `ETHUSDT` | 一期永续交易对 |
| `paper.initial_equity_usdt` | `500` | 模拟盘初始资金 |
| `paper.max_leverage` | `100` | 杠杆上限（风控仍强制总回撤） |
| `paper.taker_fee_rate` | `0.0004` | 市价 taker 费率 |
| `paper.slippage_bps` | `4` | 单向滑点（基点） |
| `risk.max_drawdown_pct` | `20` | 相对峰值最大回撤；触及后只平不开 |
| `risk.warn_drawdown_pct` | `12` | 回撤预警阈值（不硬拦） |
| `timezone.day_cut` | `local` | 日切使用本机本地时区 |

密钥：一期公有行情 + 纯模拟盘不需要；日后 Testnet 真下单再补。

## 目录结构

```
cmd/ingest|paper|viewer|review   # 进程入口
internal/exchange                # Venue 接口（MarketDataFeed / OrderRouter / Clock·SessionCalendar / InstrumentSpec）
internal/exchange/binance        # USDT-M 公开 WS（mark / kline / aggTrade + 重连）
internal/exchange/usstock        # 美股占位（仅 README）
internal/market                  # 内存 Cache + JSON FileStore
internal/paper                   # 模拟账户、市价撮合、费用/滑点、OrderRouter、JSONL 读取
internal/risk                    # 回撤 / 杠杆硬约束
internal/strategy                # 策略接口 + manual 占位
internal/summary                 # 日终指标（本地时区日切）
internal/review                  # 复盘报告 Markdown + JSON
configs/                         # YAML
data/                            # 本地落盘（gitignore），含 latest_quotes.json、paper/、reviews/
```

## 一期进度

- [x] Venue 无关接口缝；Binance `MarketDataFeed` 主网公开 WS
- [x] BTC/ETH mark price + 1m kline（可选 5m / aggTrade）
- [x] 断线退避重连 + slog
- [x] 本地最新报价缓存（内存 + JSON）；`ingest` / `viewer` 可跑
- [x] 模拟盘：账户/仓位、市价开平、费用+滑点、已实现/未实现 PnL
- [x] 风控：回撤 ≥20% 禁开仓；杠杆上限
- [x] `OrderRouter` 纸交易实现；策略接口 + manual 占位
- [x] `cmd/paper` 实盘 mark 冒烟开平
- [x] 日终总结 / 复盘报告 CLI（本地时区；策略参数占位；完整 kline 回放后续）

**明确不做（一期）**：实盘下单、美股行情/券商、Testnet 真下单、新闻驱动策略、AI 训练。

## 美股预留（Phase 2+）

`internal/exchange/usstock/` 仅占位。资产类别钩子：`crypto_perp` vs `us_equity`；会话日历、整数股等见接口注释。候选券商/行情（Alpaca、IB、Polygon）二期再引入依赖。

## 许可与远程

代码保留在本机路径 `E:\myproject\ai-trade`；不默认推送远程。
