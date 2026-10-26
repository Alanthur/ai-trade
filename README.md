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

# 查看配置 / 版本（脚手架）
go run ./cmd/viewer
go run ./cmd/ingest

# 指定配置
go run ./cmd/viewer -config configs/default.yaml
```

当前 `viewer` / `ingest` 仅打印配置与版本；**尚未订阅实时 WS**（下一步任务）。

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
internal/exchange/binance        # 一期适配（当前为 stub + TODO）
internal/exchange/usstock        # 美股占位（仅 README）
internal/market|paper|strategy|risk|summary|review
configs/                         # YAML
data/                            # 本地落盘（gitignore）
```

## 一期范围

- 定义 venue 无关接口缝；仅 Binance stub 实现 `MarketDataFeed`
- 默认配置对齐已定参数（500 USDT / 100x / 回撤 20% / 本地日切）
- 可编译的 `cmd/*` 骨架

**明确不做（一期）**：实盘下单、完整模拟撮合、策略满血、美股行情/券商。

## 美股预留（Phase 2+）

`internal/exchange/usstock/` 仅占位。资产类别钩子：`crypto_perp` vs `us_equity`；会话日历、整数股等见接口注释。候选券商/行情（Alpaca、IB、Polygon）二期再引入依赖。

## 许可与远程

代码保留在本机路径 `E:\myproject\ai-trade`；不默认推送远程。
