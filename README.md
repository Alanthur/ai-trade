# ai-trade

多资产交易系统（Go）。**一期**仅实现 Binance USDT-M 永续（BTCUSDT / ETHUSDT）的行情、模拟盘与复盘闭环；不上实盘，不接美股。

## 唯一主入口（常驻进程）

```powershell
cd E:\myproject\ai-trade
go mod tidy
go build ./...

# 启动 daemon：主网公开 WS 盯盘 + MA 交叉自动模拟下单 + 本地时区每天 01:00 生成「昨天」复盘
go run ./cmd/aitrade

# 不必等到凌晨 1 点：立刻生成昨天复盘，然后继续常驻
go run ./cmd/aitrade -review-now

# 调度冒烟：走一遍「昨天复盘」路径后退出（不等 01:00）
go run ./cmd/aitrade -smoke-schedule

# 端到端冒烟：等活行情 mark → 强制一条策略→纸交易路径 → 写昨天复盘 → 退出
go run ./cmd/aitrade -smoke
```

进程内完成：

1. **行情**：Binance 主网公开只读 WebSocket（BTCUSDT / ETHUSDT mark + 1m kline）
2. **模拟盘**：可替换策略（默认 `ma_crossover`）自动开/平仓，经 `paper.OrderRouter` + 回撤风控
3. **复盘**：本地时区每天 **01:00** 生成**上一自然日**报告到 `data/reviews/`

`cmd/ingest`、`cmd/paper`、`cmd/viewer`、`cmd/review` 仍可用作调试薄工具，**日常请只用 `cmd/aitrade`**。

## 要求

- Go 1.22+
- 一期行情：Binance **主网公开只读 WebSocket**（无需交易 API Key）

## 配置键（`configs/default.yaml`）

| 键 | 默认 | 说明 |
|----|------|------|
| `market.id` | `binance_usdm_mainnet_public` | 主网公开只读行情 |
| `symbols` | `BTCUSDT`, `ETHUSDT` | 一期永续交易对 |
| `paper.initial_equity_usdt` | `500` | 模拟盘初始资金 |
| `paper.max_leverage` | `100` | 杠杆上限（风控仍强制总回撤） |
| `paper.taker_fee_rate` | `0.0004` | 市价 taker 费率 |
| `paper.slippage_bps` | `4` | 单向滑点（基点） |
| `risk.max_drawdown_pct` | `20` | 相对峰值最大回撤；触及后只平不开 |
| `risk.warn_drawdown_pct` | `12` | 回撤预警阈值 |
| `timezone.day_cut` | `local` | 日切使用本机本地时区 |
| `daemon.auto_trade` | `true` | 策略信号自动路由到纸交易 |
| `daemon.review_at` | `01:00` | 本地墙钟生成「昨天」复盘 |
| `daemon.quotes_path` | `data/latest_quotes.json` | 最新报价落盘 |
| `daemon.paper_dir` | `data/paper` | 成交/权益 JSONL |
| `daemon.reviews_dir` | `data/reviews` | 日终复盘产物 |
| `strategy.name` | `ma_crossover` | `ma_crossover` 或 `manual` |
| `strategy.qty` / `leverage` | `0.001` / `5` | 默认下单量与杠杆 |
| `strategy.fast_period` / `slow_period` | `5` / `20` | 1m 收盘 SMA 周期 |

密钥：一期公有行情 + 纯模拟盘不需要。

## 辅助命令（调试用）

```powershell
go run ./cmd/ingest -duration 20s          # 仅行情采集
go run ./cmd/viewer                        # 读缓存报价
go run ./cmd/viewer -live -once            # 直连 WS 看价
go run ./cmd/paper -smoke -symbol BTCUSDT  # 单次手动纸交易冒烟
go run ./cmd/review                        # 单独生成复盘（默认今天）
go run ./cmd/review -smoke
```

### 日终指标口径

| 指标 | 定义 |
|------|------|
| 成交笔数 | 当日全部 fill（开/加/减/平） |
| **胜率** | 盈利的已平/减仓笔数 ÷ 已平/减仓笔数 |
| 已实现 PnL | 当日 reduce/close 的 `realized_pnl` 之和 |
| 手续费 / 滑点 | 当日全部 fill 的 fee / slippage 合计 |
| 日内最大回撤 | 当日权益曲线相对当日峰值的最大回撤 % |

**不把「准确率 ≥ 90%」作为一期验收门槛。**

## 目录结构

```
cmd/aitrade                  # ★ 唯一常驻入口
cmd/ingest|paper|viewer|review   # 调试薄工具
internal/daemon              # 进程编排：行情 + 策略 + 纸交易 + 01:00 调度
internal/exchange            # Venue 接口；binance 实现；usstock 占位
internal/market              # Cache + JSON FileStore
internal/paper               # 模拟账户 / 撮合 / OrderRouter
internal/risk                # 回撤 / 杠杆硬约束
internal/strategy            # Strategy 接口 + ma_crossover
internal/summary / review    # 日切指标与复盘报告
configs/                     # YAML
data/                        # 本地落盘（gitignore）
```

## 一期进度

- [x] Venue 无关接口；Binance 主网公开 WS
- [x] BTC/ETH mark + 1m kline；断线退避重连
- [x] 模拟盘 + 回撤 ≤20% 硬风控
- [x] 可替换策略（默认均线交叉）自动纸交易
- [x] **单一 daemon 入口** `cmd/aitrade`：盯盘 + 自动模拟下单 + 本地 01:00 昨天复盘
- [x] `-review-now` / `-smoke-schedule` / `-smoke` 无需等到 1am

**明确不做（一期）**：实盘下单、美股、Testnet 真下单、新闻驱动策略、AI 训练。

## 许可与远程

代码保留在本机路径 `E:\myproject\ai-trade`；不默认推送远程。
