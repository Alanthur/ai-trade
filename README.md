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

# 指定配置 / 报价文件
go run ./cmd/ingest -config configs/default.yaml -quotes data/latest_quotes.json
go run ./cmd/viewer -config configs/default.yaml -quotes data/latest_quotes.json
```

`ingest` 将最新 mark / kline / tick 写入 `data/latest_quotes.json`；`viewer` 默认轮询该文件刷新终端。断线时 Binance 适配器会指数退避重连（1s→30s），日志走 `slog`。

## 配置键（`configs/default.yaml`）

| 键 | 默认 | 说明 |
|----|------|------|
| `market.id` | `binance_usdm_mainnet_public` | 主网公开只读行情；可改 testnet 对应 id |
| `symbols` | `BTCUSDT`, `ETHUSDT` | 一期永续交易对 |
| `paper.initial_equity_usdt` | `500` | 模拟盘初始资金 |
| `paper.max_leverage` | `100` | 杠杆上限（风控仍强制总回撤） |
| `risk.max_drawdown_pct` | `20` | 相对峰值最大回撤；触及后只平不开 |
| `timezone.day_cut` | `local` | 日切使用本机本地时区 |

密钥：一期公有行情 + 纯模拟盘不需要；日后 Testnet 真下单再补。

## 目录结构

```
cmd/ingest|paper|viewer|review   # 进程入口
internal/exchange                # Venue 接口（MarketDataFeed / OrderRouter / Clock·SessionCalendar / InstrumentSpec）
internal/exchange/binance        # USDT-M 公开 WS（mark / kline / aggTrade + 重连）
internal/exchange/usstock        # 美股占位（仅 README）
internal/market                  # 内存 Cache + JSON FileStore
internal/paper|strategy|risk|summary|review
configs/                         # YAML
data/                            # 本地落盘（gitignore），含 latest_quotes.json
```

## 一期进度

- [x] Venue 无关接口缝；Binance `MarketDataFeed` 主网公开 WS
- [x] BTC/ETH mark price + 1m kline（可选 5m / aggTrade）
- [x] 断线退避重连 + slog
- [x] 本地最新报价缓存（内存 + JSON）；`ingest` / `viewer` 可跑
- [ ] 模拟盘撮合、策略、风控、日终复盘（后续）

**明确不做（一期）**：实盘下单、美股行情/券商、Testnet 真下单。

## 美股预留（Phase 2+）

`internal/exchange/usstock/` 仅占位。资产类别钩子：`crypto_perp` vs `us_equity`；会话日历、整数股等见接口注释。候选券商/行情（Alpaca、IB、Polygon）二期再引入依赖。

## 许可与远程

代码保留在本机路径 `E:\myproject\ai-trade`；不默认推送远程。
