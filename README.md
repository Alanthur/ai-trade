# ai-trade

多资产交易系统（Go）。**一期**仅实现 Binance USDT-M 永续（BTCUSDT / ETHUSDT）的行情、模拟盘与复盘闭环；不上实盘，不接美股。

前期以**高频纸交易**为主：并行多套短周期策略吃同一路活行情，日终复盘对比。这里的 HFT = **WS tick / aggTrade / 1m 短持仓纸交易**，**不是**交易所托管级超低延迟 HFT。

## 唯一主入口（常驻进程）

```powershell
cd E:\myproject\ai-trade
go mod tidy
go build ./...

# 启动 daemon：主网公开 WS + 多策略自动模拟下单 + 本地时区每天 01:00 生成「昨天」复盘
go run ./cmd/aitrade

# 不必等到凌晨 1 点：立刻生成昨天复盘，然后继续常驻
go run ./cmd/aitrade -review-now

# 调度冒烟：走一遍「昨天复盘」路径后退出（不等 01:00）
go run ./cmd/aitrade -smoke-schedule

# 端到端冒烟：等活行情 mark → 每个启用策略各走一条纸交易路径 → 写昨天复盘 → 退出
go run ./cmd/aitrade -smoke
```

进程内完成：

1. **行情**：Binance 主网公开只读 WebSocket（mark + 1m kline + aggTrade）
2. **模拟盘**：可替换短周期策略并行跑；每策略独立纸账户（`data/paper/<strategy_id>/`），成交带 `strategy_id`
3. **风控**：全局资金池回撤 ≤20% + 杠杆上限（跨策略合计）
4. **复盘**：本地时区每天 **01:00** 生成**上一自然日**报告（含按策略拆分指标）到 `data/reviews/`

`cmd/ingest`、`cmd/paper`、`cmd/viewer`、`cmd/review` 仍可用作调试薄工具，**日常请只用 `cmd/aitrade`**。

## 要求

- Go 1.22+
- 一期行情：Binance **主网公开只读 WebSocket**（无需交易 API Key）

## 内置策略（短持仓纸交易）

| 名称 | 信号源 | 行为概要 | 主要旋钮 |
|------|--------|----------|----------|
| `ma_crossover` | 收盘 1m | 快/慢 SMA 金叉多、死叉空 | `fast_period`, `slow_period`, `qty`, `leverage` |
| `tick_momentum` | aggTrade | 近 N 笔 tick 涨跌超阈值跟方向 | `tick_window`, `momentum_bps`, `qty`, `leverage` |
| `mean_reversion` | mark | 相对短窗 SMA 偏离过大则反向 fade | `mark_window`, `reversion_bps`, `qty`, `leverage` |
| `range_breakout` | 收盘 1m | 突破近 N 根高低点（可加 bps 缓冲） | `range_bars`, `breakout_bps`, `qty`, `leverage` |
| `manual` | — | 无自动信号（调试用） | — |

## 配置键（`configs/default.yaml`）

| 键 | 默认 | 说明 |
|----|------|------|
| `market.id` | `binance_usdm_mainnet_public` | 主网公开只读行情 |
| `symbols` | `BTCUSDT`, `ETHUSDT` | 一期永续交易对 |
| `paper.initial_equity_usdt` | `500` | **每个**策略纸账户初始资金 |
| `paper.max_leverage` | `100` | 杠杆上限（风控仍强制总回撤） |
| `paper.taker_fee_rate` | `0.0004` | 市价 taker 费率 |
| `paper.slippage_bps` | `4` | 单向滑点（基点） |
| `risk.max_drawdown_pct` | `20` | 全策略合计相对峰值最大回撤；触及后只平不开 |
| `risk.warn_drawdown_pct` | `12` | 回撤预警阈值 |
| `timezone.day_cut` | `local` | 日切使用本机本地时区 |
| `daemon.auto_trade` | `true` | 策略信号自动路由到纸交易 |
| `daemon.review_at` | `01:00` | 本地墙钟生成「昨天」复盘 |
| `daemon.paper_dir` | `data/paper` | 根目录；多策略为子目录 |
| `strategies` | 四策略 pack | 非空则并行多账户；优先于单策略 |
| `strategy` | `ma_crossover` | 单策略模式（仅当 `strategies` 为空时生效） |

### 启用方式

**多策略（推荐）** — `strategies: [...]`，每个 `name` 独立纸账户：

```yaml
strategies:
  - name: ma_crossover
    qty: "0.001"
    leverage: 5
    fast_period: 5
    slow_period: 20
  - name: tick_momentum
    qty: "0.001"
    leverage: 5
    tick_window: 20
    momentum_bps: 8
```

**单策略** — 省略 `strategies` 或设为空列表，只用：

```yaml
strategies: []
strategy:
  name: mean_reversion
  qty: "0.001"
  leverage: 5
  mark_window: 30
  reversion_bps: 12
```

密钥：一期公有行情 + 纯模拟盘不需要。

## 辅助命令（调试用）

```powershell
go run ./cmd/ingest -duration 20s          # 仅行情采集（含 aggTrade）
go run ./cmd/viewer                        # 读缓存报价
go run ./cmd/viewer -live -once            # 直连 WS 看价
go run ./cmd/paper -smoke -symbol BTCUSDT  # 单次手动纸交易冒烟
go run ./cmd/review                        # 单独生成复盘（默认今天；扫描多策略子目录）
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
| **按策略** | `by_strategy`：成交 / 胜率 / 已实现 PnL / 手续费，便于同日对比 |

**不把「准确率 ≥ 90%」作为一期验收门槛。**

## 目录结构

```
cmd/aitrade                  # ★ 唯一常驻入口
cmd/ingest|paper|viewer|review   # 调试薄工具
internal/daemon              # 进程编排：行情 + 多策略 + 纸交易 + 01:00 调度
internal/exchange            # Venue 接口；binance 实现；usstock 占位
internal/market              # Cache + JSON FileStore
internal/paper               # 模拟账户 / 撮合 / OrderRouter（fills 含 strategy_id）
internal/risk                # 回撤 / 杠杆；PoolGuard 跨策略合计
internal/strategy            # Strategy 接口 + 短周期策略包
internal/summary / review    # 日切指标与复盘（含 by_strategy）
configs/                     # YAML
data/paper/<strategy_id>/    # 每策略成交/权益 JSONL
data/reviews/                # 日终复盘
```

## 一期进度

- [x] Venue 无关接口；Binance 主网公开 WS
- [x] BTC/ETH mark + 1m kline + aggTrade；断线退避重连
- [x] 模拟盘 + 回撤 ≤20% 硬风控（多策略全局池）
- [x] 可替换短周期策略包并行纸交易
- [x] **单一 daemon 入口** `cmd/aitrade`
- [x] 日终复盘按策略拆分指标
- [x] `-review-now` / `-smoke-schedule` / `-smoke`（多策略）

**明确不做（一期）**：实盘下单、美股、Testnet 真下单、新闻驱动策略、AI 训练、真·微秒级托管 HFT 基建。

## 许可与远程

代码保留在本机路径 `E:\myproject\ai-trade`；不默认推送远程。
